package gopcxmlda

import (
	"context"
	"encoding/xml"
	"errors"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// These tests replay the fixtures in testdata/responses (see the README there) through
// the real request/response path of every public method, so response parsing is
// covered for both server dialects without a live server.

// fixtureServer returns a Server whose endpoint answers every request with the given
// fixture file and HTTP status.
func fixtureServer(t *testing.T, status int, fixture string) *Server {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "responses", fixture))
	if err != nil {
		t.Fatal(err)
	}
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", DefaultContentType)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
	t.Cleanup(ts.Close)
	return s
}

func mustTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// assertResultID compares a ResultID/error QName by its local part. Servers qualify it
// differently - unprefixed (gSOAP) or with a per-element prefix such as "ns2:" (Axis) -
// and the local part is what identifies the error.
func assertResultID(t *testing.T, what, got, wantLocal string) {
	t.Helper()
	if got != wantLocal && !strings.HasSuffix(got, ":"+wantLocal) {
		t.Errorf("%s: expected ResultID %s, got %q", what, wantLocal, got)
	}
}

func assertValue(t *testing.T, what string, got TValue, wantType string, want interface{}) {
	t.Helper()
	if got.Type != wantType {
		t.Errorf("%s: expected Type %q, got %q", what, wantType, got.Type)
	}
	if !reflect.DeepEqual(got.Value, want) {
		t.Errorf("%s: expected Value %#v, got %#v", what, want, got.Value)
	}
}

func TestResponseGetStatus(t *testing.T) {
	cases := []struct {
		fixture, locale, version, info, vendor, startTime string
		replyTime                                         string
	}{
		{"gsoap/getstatus.xml", "en-us", "V1.00", "The server is running normally.",
			"Example OPC XML-DA Server", "2026-09-04T13:05:53.164+00:00", "2026-09-25T17:51:00.376+00:00"},
		{"axis/getstatus.xml", "en", "1.3.17", "Server is open for communication",
			"Example OPC XML-DA Gateway", "2026-08-04T06:35:57.157Z", "2026-09-25T15:38:10.084Z"},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			s := fixtureServer(t, http.StatusOK, tc.fixture)
			crh := ""
			status, err := s.GetStatus(context.Background(), &crh, "")
			if err != nil {
				t.Fatal(err)
			}
			result := status.Response.Result
			if result.ServerState != "running" || result.RevisedLocaleID != tc.locale || result.ClientRequestHandle != "crh1" {
				t.Errorf("unexpected result: %+v", result)
			}
			if !result.ReplyTime.Equal(mustTime(t, tc.replyTime)) {
				t.Errorf("expected ReplyTime %s, got %s", tc.replyTime, result.ReplyTime)
			}
			st := status.Response.Status
			if st.ProductVersion != tc.version || st.StatusInfo != tc.info || st.VendorInfo != tc.vendor ||
				st.StartTime != tc.startTime || st.SupportedInterfaceVersions != "XML_DA_Version_1_0" {
				t.Errorf("unexpected status: %+v", st)
			}
		})
	}
}

// TestResponseReadGSOAP covers scalar and array values, quality, timestamps and a
// per-item error. The response-level <Errors> element (the error text for the item's
// ResultID) is surfaced as an *OpcResponseError - and the parsed items must still be
// returned alongside it.
func TestResponseReadGSOAP(t *testing.T) {
	s := fixtureServer(t, http.StatusOK, "gsoap/read.xml")
	items := []TItem{{ItemName: "Plant/Power"}, {ItemName: "Plant/Report"}, {ItemName: "Plant/Status"}, {ItemName: "Does/Not/Exist"}}
	crh, cih := "", []string(nil)
	read, err := s.Read(context.Background(), items, &crh, &cih, "", nil)

	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError for the item-level error, got: %v", err)
	}
	assertResultID(t, "response error", opcErr.Id, "E_UNKNOWNITEMNAME")
	if len(opcErr.Text) != 1 || !strings.Contains(opcErr.Text[0], "no longer available") {
		t.Errorf("unexpected error text: %q", opcErr.Text)
	}

	got := read.Response.ItemList.Items
	if len(got) != 4 {
		t.Fatalf("expected 4 items to be returned alongside the error, got %d", len(got))
	}
	assertValue(t, "int item", got[0].Value, "int", 74)
	if got[0].Value.Namespace != "xsd" {
		t.Errorf("expected Namespace xsd, got %q", got[0].Value.Namespace)
	}
	if got[0].Quality != (TQuality{VendorField: "0", LimitField: "none", QualityField: "good"}) {
		t.Errorf("unexpected quality: %+v", got[0].Quality)
	}
	if !got[0].Timestamp.Equal(mustTime(t, "2026-09-25T15:38:06.025+00:00")) {
		t.Errorf("unexpected timestamp: %s", got[0].Timestamp)
	}
	if got[0].ClientItemHandle != "h0" || got[0].ItemName != "Plant/Power" || got[0].Error != "" {
		t.Errorf("unexpected item attributes: %+v", got[0])
	}
	assertValue(t, "double array", got[1].Value, "ArrayOfDouble",
		[]interface{}{10.0, 3.8999999999999999, -275.0, 65.534999999999997})
	assertValue(t, "unsignedShort array", got[2].Value, "ArrayOfUnsignedShort",
		[]interface{}{uint16(0), uint16(2), uint16(65535)})
	assertResultID(t, "unknown item", got[3].Error, "E_UNKNOWNITEMNAME")
	if got[3].Value.Value != nil {
		t.Errorf("expected no value for a failed item, got %#v", got[3].Value.Value)
	}
}

// TestResponseReadAxis covers the Axis dialect: self-closing items, no xsi:type on
// anything but <Value>, and ResultIDs qualified with a different, locally declared
// prefix on every item.
func TestResponseReadAxis(t *testing.T) {
	s := fixtureServer(t, http.StatusOK, "axis/read.xml")
	items := []TItem{{ItemName: "Plant/Power"}, {ItemName: "Plant/Missing"}, {ItemName: "Plant/AlsoMissing"}}
	crh, cih := "", []string(nil)
	read, err := s.Read(context.Background(), items, &crh, &cih, "", nil)

	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	assertResultID(t, "response error", opcErr.Id, "E_INVALIDITEMPATH")

	got := read.Response.ItemList.Items
	if len(got) != 3 {
		t.Fatalf("expected 3 items, got %d", len(got))
	}
	assertValue(t, "double item", got[0].Value, "double", 1234.5)
	if got[0].Quality.QualityField != "good" {
		t.Errorf("unexpected quality: %+v", got[0].Quality)
	}
	assertResultID(t, "item 1", got[1].Error, "E_INVALIDITEMPATH")
	assertResultID(t, "item 2", got[2].Error, "E_INVALIDITEMPATH")
}

func TestResponseBrowseGSOAP(t *testing.T) {
	s := fixtureServer(t, http.StatusOK, "gsoap/browse.xml")
	crh := ""
	browse, err := s.Browse(context.Background(), "Plant", &crh, "", TBrowseOptions{ReturnAllProperties: true})
	if err != nil {
		t.Fatal(err)
	}
	r := browse.Response
	if r.MoreElements != "true" || r.ContinuationPoint != "191577240" {
		t.Errorf("unexpected paging attributes: MoreElements=%q ContinuationPoint=%q", r.MoreElements, r.ContinuationPoint)
	}
	if len(r.Elements) != 2 {
		t.Fatalf("expected 2 elements, got %d", len(r.Elements))
	}
	item, folder := r.Elements[0], r.Elements[1]
	if item.HasChildren || !item.IsItem || item.Name != "SerialNo" || item.ItemName != "Plant/SerialNo" {
		t.Errorf("unexpected item element: %+v", item)
	}
	if !folder.HasChildren || folder.IsItem || folder.Name != "Log" || len(folder.Properties) != 0 {
		t.Errorf("unexpected folder element: %+v", folder)
	}

	// The properties requested via ReturnAllProperties/ReturnPropertyValues.
	if len(item.Properties) != 2 {
		t.Fatalf("expected 2 properties on the item element, got %+v", item.Properties)
	}
	dataType, value := item.Properties[0], item.Properties[1]
	if dataType.Name != "ns1:dataType" || dataType.Description != "Item canonical data type" ||
		dataType.ItemName != "SerialNo" || dataType.ItemPath != "Plant/" {
		t.Errorf("unexpected dataType property: %+v", dataType)
	}
	assertValue(t, "dataType", dataType.Value, "QName", "xsd:unsignedInt")
	assertValue(t, "value", value.Value, "unsignedInt", uint64(123456))
}

// TestResponseBrowseAxisFault covers a SOAP fault delivered with HTTP 500: both the
// fault and the unexpected status must be detectable in the returned error.
func TestResponseBrowseAxisFault(t *testing.T) {
	s := fixtureServer(t, http.StatusInternalServerError, "axis/browse_fault.xml")
	crh := ""
	_, err := s.Browse(context.Background(), "Plant", &crh, "", TBrowseOptions{})

	var fault *SoapFaultError
	if !errors.As(err, &fault) {
		t.Fatalf("expected a *SoapFaultError, got: %v", err)
	}
	if fault.FaultCode != "soapenv:Server.userException" || fault.FaultString != "java.lang.IllegalArgumentException" {
		t.Errorf("unexpected fault: %+v", fault)
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("expected the HTTP status to be part of the error, got: %v", err)
	}
}

func TestResponseGetPropertiesGSOAP(t *testing.T) {
	s := fixtureServer(t, http.StatusOK, "gsoap/getproperties.xml")
	crh := ""
	props, err := s.GetProperties(context.Background(), []TItem{{ItemName: "Plant/Report"}},
		TPropertyOptions{ReturnAllProperties: true, ReturnPropertyValues: true}, &crh, "")
	if err != nil {
		t.Fatal(err)
	}
	lists := props.Response.PropertyList
	if len(lists) != 1 || lists[0].ItemName != "Plant/Report" {
		t.Fatalf("unexpected property lists: %+v", lists)
	}
	byName := map[string]TProperties{}
	for _, p := range lists[0].Properties {
		byName[p.Name] = p
	}
	if len(byName) != 6 {
		t.Fatalf("expected 6 properties, got %d: %+v", len(byName), lists[0].Properties)
	}
	assertValue(t, "accessRights", byName["ns1:accessRights"].Value, "string", "readable")
	assertValue(t, "dataType", byName["ns1:dataType"].Value, "QName", "ArrayOfDouble")
	assertValue(t, "quality", byName["ns1:quality"].Value, "OPCQuality",
		TQuality{VendorField: "0", LimitField: "none", QualityField: "good"})
	assertValue(t, "scanRate", byName["ns1:scanRate"].Value, "float", float32(0))
	assertValue(t, "timestamp", byName["ns1:timestamp"].Value, "dateTime", mustTime(t, "2026-09-25T15:30:00.000+00:00"))
	assertValue(t, "value", byName["ns1:value"].Value, "ArrayOfDouble", []interface{}{10.0, 2.5})
	if byName["ns1:scanRate"].Description == "" || byName["ns1:value"].ItemPath != "Plant/" {
		t.Errorf("unexpected property attributes: %+v", byName["ns1:value"])
	}
}

func TestResponseGetPropertiesAxisUnknownItem(t *testing.T) {
	s := fixtureServer(t, http.StatusOK, "axis/getproperties.xml")
	crh := ""
	props, err := s.GetProperties(context.Background(), []TItem{{ItemName: "Plant/Missing"}}, TPropertyOptions{}, &crh, "")
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	lists := props.Response.PropertyList
	if len(lists) != 1 || len(lists[0].Properties) != 0 {
		t.Fatalf("expected one empty property list, got %+v", lists)
	}
	assertResultID(t, "property list", lists[0].ResultId, "E_UNKNOWNITEMPATH")
}

// TestResponseSubscribeKeepsHandleDespiteItemError pins down that a subscription
// which the server did create is returned - handle included - even when one item
// failed and the call therefore returns an error. The caller needs the handle to cancel
// the subscription again.
func TestResponseSubscribeKeepsHandleDespiteItemError(t *testing.T) {
	s := fixtureServer(t, http.StatusOK, "gsoap/subscribe.xml")
	items := []TItem{{ItemName: "Plant/Power"}, {ItemName: "Does/Not/Exist"}}
	crh, cih := "", []string(nil)
	sub, err := s.Subscribe(context.Background(), items, &crh, &cih, "", true, 2000, nil)

	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError for the failed item, got: %v", err)
	}
	r := sub.Response
	if r.ServerSubHandle != "191915368" {
		t.Fatalf("expected the ServerSubHandle to be returned alongside the error, got %q", r.ServerSubHandle)
	}
	if len(r.ItemList.Items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(r.ItemList.Items))
	}
	first := r.ItemList.Items[0]
	if first.RevisedSamplingRate != 2500 || first.ItemValue.ClientItemHandle != "s0" {
		t.Errorf("unexpected first item: %+v", first)
	}
	assertValue(t, "first item", first.ItemValue.Value, "int", 74)
	assertResultID(t, "second item", r.ItemList.Items[1].ItemValue.Error, "E_UNKNOWNITEMNAME")
}

func TestResponseSubscribeAxisWithoutHandle(t *testing.T) {
	s := fixtureServer(t, http.StatusOK, "axis/subscribe_nohandle.xml")
	items := []TItem{{ItemName: "Plant/Missing"}}
	crh, cih := "", []string(nil)
	sub, err := s.Subscribe(context.Background(), items, &crh, &cih, "", true, 2000, nil)
	// The response has no <Errors>: the item's ResultID alone is the error.
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError for the rejected item, got: %v", err)
	}
	assertResultID(t, "response error", opcErr.Id, "E_INVALIDITEMPATH")
	r := sub.Response
	if r.ServerSubHandle != "" {
		t.Errorf("expected no ServerSubHandle, got %q", r.ServerSubHandle)
	}
	if r.ItemList.RevisedSamplingRate != 1000 || len(r.ItemList.Items) != 1 {
		t.Fatalf("unexpected item list: %+v", r.ItemList)
	}
	assertResultID(t, "item", r.ItemList.Items[0].ItemValue.Error, "E_INVALIDITEMPATH")
}

func TestResponseSubscriptionPolledRefresh(t *testing.T) {
	refresh := func(t *testing.T, fixture string) (TSubscriptionPolledRefresh, error) {
		s := fixtureServer(t, http.StatusOK, fixture)
		crh := ""
		return s.SubscriptionPolledRefresh(context.Background(), "191915368", 1000, "", &crh, nil,
			TServerTime{UseClientTime: true})
	}

	t.Run("with changes", func(t *testing.T) {
		r, err := refresh(t, "gsoap/polledrefresh.xml")
		if err != nil {
			t.Fatal(err)
		}
		list := r.Response.ItemList
		if list.SubscriptionHandle != "191915368" || len(list.Items) != 1 {
			t.Fatalf("unexpected item list: %+v", list)
		}
		assertValue(t, "item", list.Items[0].Value, "int", 75)
		if r.Response.DataBufferOverflow {
			t.Error("expected DataBufferOverflow=false")
		}
	})

	t.Run("without changes", func(t *testing.T) {
		r, err := refresh(t, "gsoap/polledrefresh_empty.xml")
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Response.ItemList.Items) != 0 || len(r.Response.InvalidServerSubHandles) != 0 {
			t.Fatalf("expected an empty refresh, got %+v", r.Response)
		}
	})

	t.Run("invalid handle", func(t *testing.T) {
		_, err := refresh(t, "gsoap/polledrefresh_invalid.xml")
		var invalid *InvalidServerSubHandlesError
		if !errors.As(err, &invalid) {
			t.Fatalf("expected an *InvalidServerSubHandlesError, got: %v", err)
		}
		if !reflect.DeepEqual(invalid.Handles, []string{"invalid-handle"}) {
			t.Errorf("unexpected handles: %q", invalid.Handles)
		}
	})
}

func TestResponseSubscriptionCancel(t *testing.T) {
	s := fixtureServer(t, http.StatusOK, "gsoap/cancel.xml")
	crh := ""
	ok, err := s.SubscriptionCancel(context.Background(), "191915368", "", &crh)
	if err != nil || !ok {
		t.Fatalf("expected a successful cancel, got ok=%v err=%v", ok, err)
	}
}

func TestResponseWrite(t *testing.T) {
	s := fixtureServer(t, http.StatusOK, "gsoap/write.xml")
	items := []TItem{{ItemName: "Plant/Setpoint", Value: TValue{Value: []int{0, 0, 0}}}}
	crh, cih := "", []string(nil)
	w, err := s.Write(context.Background(), items, &crh, &cih, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := w.Response.ItemList.Items
	if len(got) != 1 {
		t.Fatalf("expected 1 item, got %d", len(got))
	}
	assertValue(t, "written item", got[0].Value, "ArrayOfInt", []interface{}{0, 0, 0})
}

// TestNilValuesKeepTheRestOfTheResponse checks end to end that a null value (xsi:nil)
// is returned as such and doesn't discard the response it occurs in.
func TestNilValuesKeepTheRestOfTheResponse(t *testing.T) {
	const xsi = ` xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema"`
	ctx := context.Background()

	t.Run("Read of a write-only item", func(t *testing.T) {
		s := bodyServer(t, `<ReadResponse`+xsi+`><RItemList>`+
			`<Items ItemName="Plant/Power"><Value xsi:type="xsd:int">74</Value></Items>`+
			`<Items ItemName="Plant/Command" ResultID="E_WRITEONLY"><Value xsi:nil="true"/></Items>`+
			`</RItemList></ReadResponse>`)
		crh, cih := "", []string(nil)
		r, err := s.Read(ctx, []TItem{{ItemName: "Plant/Power"}, {ItemName: "Plant/Command"}}, &crh, &cih, "", nil)
		var opcErr *OpcResponseError
		if !errors.As(err, &opcErr) {
			t.Fatalf("expected an *OpcResponseError for the write-only item, got: %v", err)
		}
		items := r.Response.ItemList.Items
		if len(items) != 2 {
			t.Fatalf("expected 2 items, got %+v", items)
		}
		assertValue(t, "readable item", items[0].Value, "int", 74)
		assertValue(t, "write-only item", items[1].Value, "", nil)
		assertResultID(t, "write-only item", items[1].Error, "E_WRITEONLY")
	})

	t.Run("Subscribe to an item without a value yet", func(t *testing.T) {
		s := bodyServer(t, `<SubscribeResponse`+xsi+` ServerSubHandle="sub1"><RItemList>`+
			`<Items><ItemValue ItemName="Plant/Power"><Value xsi:nil="true"/></ItemValue></Items>`+
			`</RItemList></SubscribeResponse>`)
		crh, cih := "", []string(nil)
		r, err := s.Subscribe(ctx, []TItem{{ItemName: "Plant/Power"}}, &crh, &cih, "", true, 1000, nil)
		if err != nil {
			t.Fatal(err)
		}
		if r.Response.ServerSubHandle != "sub1" {
			t.Errorf("expected ServerSubHandle sub1, got %q", r.Response.ServerSubHandle)
		}
		items := r.Response.ItemList.Items
		if len(items) != 1 || items[0].ItemValue.ItemName != "Plant/Power" {
			t.Fatalf("unexpected items: %+v", items)
		}
		assertValue(t, "subscribed item", items[0].ItemValue.Value, "", nil)
	})

	t.Run("GetProperties with a null property", func(t *testing.T) {
		s := bodyServer(t, `<GetPropertiesResponse`+xsi+`><PropertyLists ItemName="Plant/Power">`+
			`<Properties Name="value"><Value xsi:type="xsd:double" xsi:nil="true"/></Properties>`+
			`<Properties Name="engineeringUnits"><Value xsi:type="xsd:string">kW</Value></Properties>`+
			`</PropertyLists></GetPropertiesResponse>`)
		crh := ""
		r, err := s.GetProperties(ctx, []TItem{{ItemName: "Plant/Power"}},
			TPropertyOptions{ReturnAllProperties: true, ReturnPropertyValues: true}, &crh, "")
		if err != nil {
			t.Fatal(err)
		}
		if lists := r.Response.PropertyList; len(lists) != 1 || len(lists[0].Properties) != 2 {
			t.Fatalf("expected 1 list with 2 properties, got %+v", lists)
		}
		properties := r.Response.PropertyList[0].Properties
		assertValue(t, "null property", properties[0].Value, "double", nil)
		assertValue(t, "other property", properties[1].Value, "string", "kW")
	})
}

// TestReadFillsQualityDefaults checks the schema defaults of the Quality attributes on
// items: they apply to a <Quality> element that is sent, not to a missing one.
func TestReadFillsQualityDefaults(t *testing.T) {
	s := bodyServer(t, `<ReadResponse><RItemList>`+
		`<Items ItemName="Plant/Empty"><Quality/></Items>`+
		`<Items ItemName="Plant/Limit"><Quality LimitField="low"/></Items>`+
		`<Items ItemName="Plant/Bad"><Quality QualityField="bad"/></Items>`+
		`<Items ItemName="Plant/None"/>`+
		`</RItemList></ReadResponse>`)
	crh, cih := "", []string(nil)
	items := []TItem{{ItemName: "Plant/Empty"}, {ItemName: "Plant/Limit"}, {ItemName: "Plant/Bad"}, {ItemName: "Plant/None"}}
	r, err := s.Read(context.Background(), items, &crh, &cih, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []TQuality{
		{QualityField: "good", LimitField: "none", VendorField: "0"},
		{QualityField: "good", LimitField: "low", VendorField: "0"},
		{QualityField: "bad", LimitField: "none", VendorField: "0"},
		{},
	}
	got := r.Response.ItemList.Items
	if len(got) != len(want) {
		t.Fatalf("expected %d items, got %+v", len(want), got)
	}
	for i, item := range got {
		if item.Quality != want[i] {
			t.Errorf("%s: expected %+v, got %+v", item.ItemName, want[i], item.Quality)
		}
	}
}

// TestGetStatusKeepsEveryLocaleAndInterfaceVersion covers the elements of ServerStatus
// that may occur several times: the lists hold all of them, the string fields the last.
func TestGetStatusKeepsEveryLocaleAndInterfaceVersion(t *testing.T) {
	get := func(t *testing.T, status string) TStatus {
		s := bodyServer(t, `<GetStatusResponse>`+status+`</GetStatusResponse>`)
		crh := ""
		r, err := s.GetStatus(context.Background(), &crh, "")
		if err != nil {
			t.Fatal(err)
		}
		return r.Response.Status
	}

	got := get(t, `<Status StartTime="2026-09-04T13:05:53Z" ProductVersion="2.0">`+
		`<StatusInfo>fine</StatusInfo><VendorInfo>Example Vendor</VendorInfo>`+
		`<SupportedLocaleIDs>en</SupportedLocaleIDs><SupportedLocaleIDs>en-US</SupportedLocaleIDs><SupportedLocaleIDs>de</SupportedLocaleIDs>`+
		`<SupportedInterfaceVersions>XML_DA_Version_1_0</SupportedInterfaceVersions>`+
		`<SupportedInterfaceVersions>Example_Version_2</SupportedInterfaceVersions></Status>`)
	want := TStatus{
		ProductVersion: "2.0", StartTime: "2026-09-04T13:05:53Z", StatusInfo: "fine", VendorInfo: "Example Vendor",
		SupportedLocaleIDs: "de", SupportedInterfaceVersions: "Example_Version_2",
		SupportedLocaleIDList:         []string{"en", "en-US", "de"},
		SupportedInterfaceVersionList: []string{"XML_DA_Version_1_0", "Example_Version_2"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %#v, got %#v", want, got)
	}

	if got, want := get(t, `<Status ProductVersion="2.0"/>`), (TStatus{ProductVersion: "2.0"}); !reflect.DeepEqual(got, want) {
		t.Errorf("without entries: expected %#v, got %#v", want, got)
	}
}

// TestGetStatusFixturesDecodeEveryField pins down the whole TStatus of both dialects.
func TestGetStatusFixturesDecodeEveryField(t *testing.T) {
	cases := map[string]TStatus{
		"gsoap/getstatus.xml": {
			ProductVersion: "V1.00", StartTime: "2026-09-04T13:05:53.164+00:00",
			StatusInfo: "The server is running normally.", VendorInfo: "Example OPC XML-DA Server",
			SupportedLocaleIDs: "en-us", SupportedInterfaceVersions: "XML_DA_Version_1_0",
			SupportedLocaleIDList:         []string{"en-us"},
			SupportedInterfaceVersionList: []string{"XML_DA_Version_1_0"},
		},
		"axis/getstatus.xml": {
			ProductVersion: "1.3.17", StartTime: "2026-08-04T06:35:57.157Z",
			StatusInfo: "Server is open for communication", VendorInfo: "Example OPC XML-DA Gateway",
			SupportedLocaleIDs: "en", SupportedInterfaceVersions: "XML_DA_Version_1_0",
			SupportedLocaleIDList:         []string{"en"},
			SupportedInterfaceVersionList: []string{"XML_DA_Version_1_0"},
		},
	}
	for fixture, want := range cases {
		t.Run(fixture, func(t *testing.T) {
			s := fixtureServer(t, http.StatusOK, fixture)
			crh := ""
			r, err := s.GetStatus(context.Background(), &crh, "")
			if err != nil {
				t.Fatal(err)
			}
			if got := r.Response.Status; !reflect.DeepEqual(got, want) {
				t.Errorf("expected %#v, got %#v", want, got)
			}
		})
	}
}

// TestDiagnosticInfoIsKept checks that the DiagnosticInfo of an item is returned by every
// method that returns items, in the element order of the schema and in any other.
func TestDiagnosticInfoIsKept(t *testing.T) {
	const xsi = ` xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema"`
	const info, value, quality = `<DiagnosticInfo>example diagnostic</DiagnosticInfo>`,
		`<Value xsi:type="xsd:int">7</Value>`, `<Quality QualityField="good"/>`
	// The first item has the schema's order, the second another one, the third none.
	contents := []string{info + value + quality, quality + value + info, value}

	check := func(t *testing.T, items []TItem, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 3 {
			t.Fatalf("expected 3 items, got %+v", items)
		}
		for i, want := range []string{"example diagnostic", "example diagnostic", ""} {
			if items[i].DiagnosticInfo != want {
				t.Errorf("item %d: expected DiagnosticInfo %q, got %q", i, want, items[i].DiagnosticInfo)
			}
			assertValue(t, "item value", items[i].Value, "int", 7)
		}
	}
	list := func(open, end string) string {
		var b strings.Builder
		for _, content := range contents {
			b.WriteString(open + content + end)
		}
		return b.String()
	}
	response := func(name, items string) *Server {
		return bodyServer(t, `<`+name+xsi+`><RItemList>`+items+`</RItemList></`+name+`>`)
	}
	ctx := context.Background()
	request := []TItem{{ItemName: "Plant/A", Value: TValue{Value: 7}}}
	options := map[string]interface{}{"ReturnDiagnosticInfo": true}

	t.Run("Read", func(t *testing.T) {
		s := response("ReadResponse", list(`<Items>`, `</Items>`))
		crh, cih := "", []string(nil)
		r, err := s.Read(ctx, request, &crh, &cih, "", options)
		check(t, r.Response.ItemList.Items, err)
	})
	t.Run("Write", func(t *testing.T) {
		s := response("WriteResponse", list(`<Items>`, `</Items>`))
		crh, cih := "", []string(nil)
		r, err := s.Write(ctx, request, &crh, &cih, "", options)
		check(t, r.Response.ItemList.Items, err)
	})
	t.Run("Subscribe", func(t *testing.T) {
		s := response("SubscribeResponse", list(`<Items><ItemValue>`, `</ItemValue></Items>`))
		crh, cih := "", []string(nil)
		r, err := s.Subscribe(ctx, request, &crh, &cih, "", true, 1000, options)
		var items []TItem
		for _, item := range r.Response.ItemList.Items {
			items = append(items, item.ItemValue)
		}
		check(t, items, err)
	})
	t.Run("SubscriptionPolledRefresh", func(t *testing.T) {
		s := response("SubscriptionPolledRefreshResponse", list(`<Items>`, `</Items>`))
		crh := ""
		r, err := s.SubscriptionPolledRefresh(ctx, "sub1", 0, "", &crh, options, TServerTime{})
		check(t, r.Response.ItemList.Items, err)
	})
}

// TestReadRejectsResponseWithEmptyNumber checks that an empty number discards the whole
// response instead of delivering a 0 next to the other items.
func TestReadRejectsResponseWithEmptyNumber(t *testing.T) {
	s := bodyServer(t, `<ReadResponse xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" `+
		`xmlns:xsd="http://www.w3.org/2001/XMLSchema"><RItemList>`+
		`<Items ItemName="Plant/Power"><Value xsi:type="xsd:int">74</Value></Items>`+
		`<Items ItemName="Plant/Level"><Value xsi:type="xsd:double"/></Items>`+
		`</RItemList></ReadResponse>`)
	crh, cih := "", []string(nil)
	r, err := s.Read(context.Background(), []TItem{{ItemName: "Plant/Power"}, {ItemName: "Plant/Level"}}, &crh, &cih, "", nil)
	if err == nil || !strings.Contains(err.Error(), "double") {
		t.Fatalf("expected an error naming the type, got: %v", err)
	}
	if !reflect.DeepEqual(r, TRead{}) {
		t.Errorf("expected a zero response, got %+v", r)
	}
}

// callsWithItems lists the calls whose responses hold items. body puts two items, given by
// their attributes and content, into a response of the call; do makes the call and returns
// the response, the items in it and the error.
var callsWithItems = map[string]struct {
	body func(attrs, content, otherAttrs, otherContent string) string
	do   func(s *Server, items []TItem) (interface{}, []TItem, error)
}{
	"Read": {
		func(a, c, oa, oc string) string {
			return `<ReadResponse ` + valueNamespaces + `><RItemList><Items ` + a + `>` + c + `</Items><Items ` + oa + `>` + oc +
				`</Items></RItemList></ReadResponse>`
		},
		func(s *Server, items []TItem) (interface{}, []TItem, error) {
			crh, cih := "", []string(nil)
			r, err := s.Read(context.Background(), items, &crh, &cih, "", nil)
			return r, r.Response.ItemList.Items, err
		},
	},
	"Write": {
		func(a, c, oa, oc string) string {
			return `<WriteResponse ` + valueNamespaces + `><RItemList><Items ` + a + `>` + c + `</Items><Items ` + oa + `>` + oc +
				`</Items></RItemList></WriteResponse>`
		},
		func(s *Server, items []TItem) (interface{}, []TItem, error) {
			crh, cih := "", []string(nil)
			r, err := s.Write(context.Background(), items, &crh, &cih, "", map[string]interface{}{"ReturnValuesOnReply": true})
			return r, r.Response.ItemList.Items, err
		},
	},
	"Subscribe": {
		func(a, c, oa, oc string) string {
			return `<SubscribeResponse ` + valueNamespaces + ` ServerSubHandle="sub-7"><RItemList><Items><ItemValue ` + a + `>` + c +
				`</ItemValue></Items><Items><ItemValue ` + oa + `>` + oc + `</ItemValue></Items></RItemList></SubscribeResponse>`
		},
		func(s *Server, items []TItem) (interface{}, []TItem, error) {
			crh, cih := "", []string(nil)
			r, err := s.Subscribe(context.Background(), items, &crh, &cih, "", true, 0, nil)
			var got []TItem
			for _, item := range r.Response.ItemList.Items {
				got = append(got, item.ItemValue)
			}
			return r, got, err
		},
	},
	"SubscriptionPolledRefresh": {
		func(a, c, oa, oc string) string {
			return `<SubscriptionPolledRefreshResponse ` + valueNamespaces + `><RItemList SubscriptionHandle="sub-7"><Items ` + a + `>` + c +
				`</Items><Items ` + oa + `>` + oc + `</Items></RItemList></SubscriptionPolledRefreshResponse>`
		},
		func(s *Server, _ []TItem) (interface{}, []TItem, error) {
			crh := ""
			r, err := s.SubscriptionPolledRefresh(context.Background(), "sub-7", 0, "", &crh, nil, TServerTime{})
			return r, r.Response.ItemList.Items, err
		},
	},
}

// failedAndGoodItem is the request belonging to the responses of callsWithItems.
var failedAndGoodItem = []TItem{
	{ItemName: "Plant/B", Value: TValue{Value: 1.5}}, {ItemName: "Plant/Power", Value: TValue{Value: 74}},
}

// TestEmptyNumberOfFailedItemIsNil checks that an empty number or boolean on an item with
// an error code is no value and keeps the response, with everything else in it.
func TestEmptyNumberOfFailedItemIsNil(t *testing.T) {
	// checkAs takes the ResultID as it is written into the response and as TItem.Error has to
	// hold it.
	checkAs := func(t *testing.T, call, resultID, wantID, typ, content string) {
		t.Helper()
		c := callsWithItems[call]
		s := bodyServer(t, c.body(`ItemName="Plant/B" ResultID="`+resultID+`"`,
			`<Value xsi:type="xsd:`+typ+`">`+content+`</Value><Quality QualityField="bad"/>`,
			`ItemName="Plant/Power"`, `<Value xsi:type="xsd:int">74</Value>`))
		response, items, err := c.do(s, failedAndGoodItem)
		var opcErr *OpcResponseError
		if !errors.As(err, &opcErr) {
			t.Fatalf("expected an *OpcResponseError, got: %v", err)
		}
		if opcErr.Id != wantID || len(opcErr.Items) != 1 || opcErr.Items[0].ItemName != "Plant/B" {
			t.Errorf("expected the error to report Plant/B with %q, got %+v", wantID, opcErr)
		}
		want := []TItem{
			// The same Type and Namespace as with xsi:nil="true", see TestValueDecodesNil.
			{ItemName: "Plant/B", Error: wantID, Value: TValue{Type: typ, Namespace: "xsd"},
				Quality: TQuality{QualityField: "bad", LimitField: "none", VendorField: "0"}},
			{ItemName: "Plant/Power", Value: TValue{Type: "int", Namespace: "xsd", Value: 74}},
		}
		if !reflect.DeepEqual(items, want) {
			t.Errorf("expected %+v, got %+v", want, items)
		}
		if subscribe, ok := response.(TSubscribe); ok && subscribe.Response.ServerSubHandle != "sub-7" {
			t.Errorf("expected the ServerSubHandle to be kept, got %q", subscribe.Response.ServerSubHandle)
		}
	}
	check := func(t *testing.T, call, resultID, typ, content string) {
		t.Helper()
		checkAs(t, call, resultID, html.UnescapeString(resultID), typ, content)
	}
	for call := range callsWithItems {
		t.Run(call, func(t *testing.T) { check(t, call, "E_FAIL", "double", "") })
	}
	for typ := range numericAndBooleanTypes {
		t.Run(typ, func(t *testing.T) { check(t, "Read", "E_FAIL", typ, "") })
	}
	t.Run("whitespace content", func(t *testing.T) { check(t, "Read", "E_FAIL", "int", " \r\n\t ") })
	t.Run("comment", func(t *testing.T) { check(t, "Read", "E_FAIL", "int", "<!-- none -->") })
	t.Run("empty second Value", func(t *testing.T) {
		// Of two <Value> elements the last one counts, so the content of the first is gone.
		check(t, "Read", "E_FAIL", "int", `5</Value><Value xsi:type="xsd:int">`)
	})
	for _, resultID := range []string{"ns1:E_BADTYPE", "&#10; ns1:E_FAIL ", "VENDOR_CODE", "s_lower"} {
		t.Run("ResultID "+resultID, func(t *testing.T) { check(t, "Read", resultID, "double", "") })
	}
	t.Run("ResultID after another attribute named so", func(t *testing.T) {
		// Whatever TItem.Error holds decides, so that the call can't succeed with a nil value.
		checkAs(t, "Read", `S_CLAMP" ns1:ResultID="E_FAIL`, "E_FAIL", "double", "")
	})
}

// TestEmptyUntypedOrTimeValueOfFailedItemIsNil is TestEmptyNumberOfFailedItemIsNil for a
// <Value> without a type and for an empty dateTime, date or time. A type whose empty form
// is decoded anyway keeps its result.
func TestEmptyUntypedOrTimeValueOfFailedItemIsNil(t *testing.T) {
	xsd := func(typ string, value interface{}) TValue { return TValue{Type: typ, Namespace: "xsd", Value: value} }
	cases := map[string]struct {
		value string
		want  TValue
	}{
		"untyped":             {`<Value/>`, TValue{}},
		"untyped, end tag":    {`<Value></Value>`, TValue{}},
		"untyped whitespace":  {"<Value> \r\n\t </Value>", TValue{}},
		"untyped comment":     {`<Value><!-- none --></Value>`, TValue{}},
		"dateTime":            {`<Value xsi:type="xsd:dateTime"/>`, xsd("dateTime", nil)},
		"date":                {`<Value xsi:type="xsd:date"/>`, xsd("date", nil)},
		"time":                {`<Value xsi:type="xsd:time"/>`, xsd("time", nil)},
		"dateTime whitespace": {"<Value xsi:type=\"xsd:dateTime\"> \n </Value>", xsd("dateTime", nil)},
		"date whitespace":     {"<Value xsi:type=\"xsd:date\"> \n </Value>", xsd("date", nil)},
		// Of two <Value> elements the last one counts, so nothing of the first may be left.
		"untyped second Value": {`<Value xsi:type="xsd:int">5</Value><Value/>`, TValue{}},
		"untyped after array":  {`<Value xsi:type="ns1:ArrayOfInt"><int>5</int></Value><Value/>`, TValue{}},
		"dateTime second Value": {`<Value xsi:type="ns1:ArrayOfInt"><int>5</int></Value><Value xsi:type="xsd:dateTime"/>`,
			xsd("dateTime", nil)},

		"string":       {`<Value xsi:type="xsd:string"/>`, xsd("string", "")},
		"duration":     {`<Value xsi:type="xsd:duration"/>`, xsd("duration", "")},
		"QName":        {`<Value xsi:type="xsd:QName"/>`, xsd("QName", "")},
		"base64Binary": {`<Value xsi:type="xsd:base64Binary"/>`, xsd("base64Binary", []byte{})},
		"OPCQuality": {`<Value xsi:type="ns1:OPCQuality"/>`, TValue{Type: "OPCQuality", Namespace: "ns1",
			Value: TQuality{QualityField: "good", LimitField: "none", VendorField: "0"}}},
	}
	for name, tc := range cases {
		for call, c := range callsWithItems {
			t.Run(name+"/"+call, func(t *testing.T) {
				s := bodyServer(t, c.body(`ItemName="Plant/B" ResultID="E_WRITEONLY"`, tc.value,
					`ItemName="Plant/Power"`, `<Value xsi:type="xsd:int">74</Value>`))
				response, items, err := c.do(s, failedAndGoodItem)
				var opcErr *OpcResponseError
				if !errors.As(err, &opcErr) || opcErr.Id != "E_WRITEONLY" {
					t.Fatalf("expected an *OpcResponseError for E_WRITEONLY, got: %v", err)
				}
				want := []TItem{
					{ItemName: "Plant/B", Error: "E_WRITEONLY", Value: tc.want},
					{ItemName: "Plant/Power", Value: xsd("int", 74)},
				}
				if !reflect.DeepEqual(items, want) {
					t.Errorf("expected %+v, got %+v", want, items)
				}
				if subscribe, ok := response.(TSubscribe); ok && subscribe.Response.ServerSubHandle != "sub-7" {
					t.Errorf("expected the ServerSubHandle to be kept, got %q", subscribe.Response.ServerSubHandle)
				}
			})
		}
		t.Run(name+"/GetProperties", func(t *testing.T) {
			s := bodyServer(t, `<GetPropertiesResponse `+valueNamespaces+`><PropertyLists ItemName="Plant/B">`+
				`<Properties Name="value" ResultID="E_WRITEONLY">`+tc.value+`</Properties></PropertyLists></GetPropertiesResponse>`)
			crh := ""
			r, err := s.GetProperties(context.Background(), []TItem{{ItemName: "Plant/B"}}, TPropertyOptions{}, &crh, "")
			var opcErr *OpcResponseError
			if !errors.As(err, &opcErr) || opcErr.Id != "E_WRITEONLY" {
				t.Fatalf("expected an *OpcResponseError for E_WRITEONLY, got: %v", err)
			}
			want := []TProperties{{Name: "value", ResultId: "E_WRITEONLY", Value: tc.want}}
			if got := r.Response.PropertyList[0].Properties; !reflect.DeepEqual(got, want) {
				t.Errorf("expected %+v, got %+v", want, got)
			}
		})
	}
}

// TestFailedItemStaysFailFastOtherwise pins down that TestEmptyNumberOfFailedItemIsNil and
// TestEmptyUntypedOrTimeValueOfFailedItemIsNil describe the only exceptions: everything else that can't be decoded, on a failed item or
// not, still discards the response.
func TestFailedItemStaysFailFastOtherwise(t *testing.T) {
	const emptyDouble = `<Value xsi:type="xsd:double"/>`
	// What the error says for an empty element of an array. Without it, such a case would also
	// pass if the element were taken for no value: encoding/xml then reports that the <Value>
	// was not read to its end, which is an error too, but not the one meant.
	arrayCauses := map[string]string{
		"empty array element":     "empty ArrayOfDouble element",
		"empty anyType element":   "empty int value",
		"empty anyType dateTime":  `"" is not a valid xsd:dateTime`,
		"untyped anyType element": "missing xsi:type attribute on <anyType> element",
	}
	for name, tc := range map[string]struct{ attrs, value string }{
		"no ResultID":                   {``, emptyDouble},
		"empty second Value":            {``, `<Value xsi:type="xsd:double">1</Value>` + emptyDouble},
		"empty ResultID":                {`ResultID=""`, emptyDouble},
		"success code":                  {`ResultID="S_CLAMP"`, emptyDouble},
		"padded success code":           {`ResultID=" ns1:S_CLAMP&#10;"`, emptyDouble},
		"garbage number":                {`ResultID="E_FAIL"`, `<Value xsi:type="xsd:double">abc</Value>`},
		"garbage boolean":               {`ResultID="E_FAIL"`, `<Value xsi:type="xsd:boolean">abc</Value>`},
		"child element":                 {`ResultID="E_FAIL"`, `<Value xsi:type="xsd:int"><int>5</int></Value>`},
		"empty array element":           {`ResultID="E_FAIL"`, `<Value xsi:type="ns1:ArrayOfDouble"><double/></Value>`},
		"empty anyType element":         {`ResultID="E_FAIL"`, `<Value xsi:type="ns1:ArrayOfAnyType"><anyType xsi:type="xsd:int"/></Value>`},
		"untyped, no ResultID":          {``, `<Value/>`},
		"untyped, empty ResultID":       {`ResultID=""`, `<Value/>`},
		"untyped, success code":         {`ResultID="S_CLAMP"`, `<Value/>`},
		"untyped with text":             {`ResultID="E_FAIL"`, `<Value>5</Value>`},
		"untyped with child":            {`ResultID="E_FAIL"`, `<Value><int>5</int></Value>`},
		"dateTime, no ResultID":         {``, `<Value xsi:type="xsd:dateTime"/>`},
		"dateTime, empty ResultID":      {`ResultID=""`, `<Value xsi:type="xsd:dateTime"/>`},
		"dateTime, success code":        {`ResultID="S_CLAMP"`, `<Value xsi:type="xsd:dateTime"/>`},
		"date, no ResultID":             {``, `<Value xsi:type="xsd:date"/>`},
		"date, success code":            {`ResultID="S_CLAMP"`, `<Value xsi:type="xsd:date"/>`},
		"time, no ResultID":             {``, `<Value xsi:type="xsd:time"/>`},
		"time, success code":            {`ResultID="S_CLAMP"`, `<Value xsi:type="xsd:time"/>`},
		"garbage dateTime":              {`ResultID="E_FAIL"`, `<Value xsi:type="xsd:dateTime">abc</Value>`},
		"garbage date":                  {`ResultID="E_FAIL"`, `<Value xsi:type="xsd:date">abc</Value>`},
		"garbage time":                  {`ResultID="E_FAIL"`, `<Value xsi:type="xsd:time">abc</Value>`},
		"dateTime with child":           {`ResultID="E_FAIL"`, `<Value xsi:type="xsd:dateTime"><dateTime/></Value>`},
		"empty ArrayOfDateTime element": {`ResultID="E_FAIL"`, `<Value xsi:type="ns1:ArrayOfDateTime"><dateTime/></Value>`},
		"empty anyType dateTime":        {`ResultID="E_FAIL"`, `<Value xsi:type="ns1:ArrayOfAnyType"><anyType xsi:type="xsd:dateTime"/></Value>`},
		"untyped anyType element":       {`ResultID="E_FAIL"`, `<Value xsi:type="ns1:ArrayOfAnyType"><anyType/></Value>`},
		"type named nil":                {`ResultID="E_FAIL"`, `<Value xsi:type="xsi:nil"/>`},
		"other item without a code":     {`ResultID="E_FAIL"/><Items ItemName="Plant/C"`, emptyDouble},
	} {
		for call, c := range callsWithItems {
			if call == "Subscribe" && name == "other item without a code" {
				continue // its items are nested one level deeper
			}
			t.Run(name+"/"+call, func(t *testing.T) {
				s := bodyServer(t, c.body(`ItemName="Plant/B" `+tc.attrs, tc.value,
					`ItemName="Plant/Power"`, `<Value xsi:type="xsd:int">74</Value>`))
				response, _, err := c.do(s, failedAndGoodItem)
				var opcErr *OpcResponseError
				if err == nil || errors.As(err, &opcErr) {
					t.Fatalf("expected a decoding error, got: %v", err)
				}
				if cause := arrayCauses[name]; !strings.Contains(err.Error(), cause) {
					t.Errorf("expected the error to say %q, got: %v", cause, err)
				}
				if !reflect.ValueOf(response).IsZero() {
					t.Errorf("expected a zero response, got %+v", response)
				}
			})
		}
	}
}

// TestEmptyNumberOfFailedPropertyIsNil is TestEmptyNumberOfFailedItemIsNil for the
// properties in the responses of Browse and GetProperties, which have a ResultID each.
func TestEmptyNumberOfFailedPropertyIsNil(t *testing.T) {
	calls := map[string]func(t *testing.T, properties string) (interface{}, []TProperties, error){
		"Browse": func(t *testing.T, properties string) (interface{}, []TProperties, error) {
			s := bodyServer(t, `<BrowseResponse `+valueNamespaces+`><Elements ItemName="Plant/B">`+properties+`</Elements></BrowseResponse>`)
			crh := ""
			r, err := s.Browse(context.Background(), "", &crh, "", TBrowseOptions{})
			if len(r.Response.Elements) == 0 {
				return r, nil, err
			}
			return r, r.Response.Elements[0].Properties, err
		},
		"GetProperties": func(t *testing.T, properties string) (interface{}, []TProperties, error) {
			s := bodyServer(t, `<GetPropertiesResponse `+valueNamespaces+`><PropertyLists ItemName="Plant/B">`+properties+`</PropertyLists></GetPropertiesResponse>`)
			crh := ""
			r, err := s.GetProperties(context.Background(), []TItem{{ItemName: "Plant/B"}}, TPropertyOptions{}, &crh, "")
			if len(r.Response.PropertyList) == 0 {
				return r, nil, err
			}
			return r, r.Response.PropertyList[0].Properties, err
		},
	}
	const other = `<Properties Name="scanRate" Description="Scan rate"><Value xsi:type="xsd:float">100</Value></Properties>`
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			_, properties, err := call(t, `<Properties Name="value" ResultID="E_WRITEONLY"><Value xsi:type="xsd:double"/></Properties>`+other)
			var opcErr *OpcResponseError
			if !errors.As(err, &opcErr) || opcErr.Id != "E_WRITEONLY" {
				t.Fatalf("expected an *OpcResponseError for E_WRITEONLY, got: %v", err)
			}
			want := []TProperties{
				{Name: "value", ResultId: "E_WRITEONLY", Value: TValue{Type: "double", Namespace: "xsd"}},
				{Name: "scanRate", Description: "Scan rate", Value: TValue{Type: "float", Namespace: "xsd", Value: float32(100)}},
			}
			if !reflect.DeepEqual(properties, want) {
				t.Errorf("expected %+v, got %+v", want, properties)
			}
		})
		for what, property := range map[string]string{
			"no ResultID":            `<Properties Name="value"><Value xsi:type="xsd:double"/></Properties>`,
			"success code":           `<Properties Name="value" ResultID="S_CLAMP"><Value xsi:type="xsd:double"/></Properties>`,
			"garbage number":         `<Properties Name="value" ResultID="E_FAIL"><Value xsi:type="xsd:double">abc</Value></Properties>`,
			"untyped, no ResultID":   `<Properties Name="value"><Value/></Properties>`,
			"untyped, success code":  `<Properties Name="value" ResultID="S_CLAMP"><Value/></Properties>`,
			"dateTime, no ResultID":  `<Properties Name="value"><Value xsi:type="xsd:dateTime"/></Properties>`,
			"dateTime, success code": `<Properties Name="value" ResultID="S_CLAMP"><Value xsi:type="xsd:dateTime"/></Properties>`,
		} {
			t.Run(name+"/"+what, func(t *testing.T) {
				response, _, err := call(t, property+other)
				var opcErr *OpcResponseError
				if err == nil || errors.As(err, &opcErr) {
					t.Fatalf("expected a decoding error, got: %v", err)
				}
				if !reflect.ValueOf(response).IsZero() {
					t.Errorf("expected a zero response, got %+v", response)
				}
			})
		}
	}
}

// TestResponsesDecodeEveryField compares the whole response of every operation with a
// document that has a different value in every element and attribute the specification's
// WSDL (p. 84 to 94) defines and the response types have a field for. A field that isn't
// read, or read from the wrong place, looks like something the server didn't send.
func TestResponsesDecodeEveryField(t *testing.T) {
	const xsi = ` xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema"` +
		` xmlns:da="http://opcfoundation.org/webservices/XMLDA/1.0/"`
	const reply = ` RcvTime="2026-09-25T12:00:00.25Z" ReplyTime="2026-09-25T12:00:01.5Z" ClientRequestHandle="crh7"` +
		` RevisedLocaleID="de-AT" ServerState="test"`
	base := TBaseResult{ServerState: "test", RevisedLocaleID: "de-AT", ClientRequestHandle: "crh7",
		ReceiveTime: time.Date(2026, 9, 25, 12, 0, 0, 250_000_000, time.UTC),
		ReplyTime:   time.Date(2026, 9, 25, 12, 0, 1, 500_000_000, time.UTC)}

	const itemAttrs = ` ValueTypeQualifier="xsd:duration" ItemPath="Plant/A" ItemName="Runtime" ClientItemHandle="h0"` +
		` Timestamp="2026-09-25T11:59:59Z" ResultID="da:S_CLAMP"`
	const itemContent = `<DiagnosticInfo>example diagnostic</DiagnosticInfo><Value xsi:type="xsd:string">PT5M</Value>` +
		`<Quality QualityField="uncertain" LimitField="high" VendorField="17"/>`
	item := TItem{ItemPath: "Plant/A", ItemName: "Runtime", ClientItemHandle: "h0", ValueTypeQualifier: "xsd:duration",
		Timestamp: time.Date(2026, 9, 25, 11, 59, 59, 0, time.UTC), Error: "da:S_CLAMP", DiagnosticInfo: "example diagnostic",
		Value:   TValue{Type: "string", Namespace: "xsd", Value: "PT5M"},
		Quality: TQuality{QualityField: "uncertain", LimitField: "high", VendorField: "17"}}

	const errorsElements = `<Errors xsi:type="da:OPCError" ID="da:S_CLAMP"><Text>Clamped</Text></Errors>` +
		`<Errors ID="da:S_OTHER"><Text>Other</Text></Errors>`
	errs := OpcErrors{Id: "da:S_CLAMP", Type: "da:OPCError", Text: []string{"Clamped", "Other"},
		Entries: []OpcError{{ID: "da:S_CLAMP", Text: "Clamped"}, {ID: "da:S_OTHER", Text: "Other"}}}

	const propertyElement = `<Properties Name="da:euType" Description="EU type" ItemPath="Plant/P" ItemName="Runtime.eu"` +
		` ResultID="da:S_CLAMP" xsi:type="da:ItemProperty"><Value xsi:type="xsd:int">3</Value></Properties>`
	property := TProperties{Name: "da:euType", Description: "EU type", ItemPath: "Plant/P", ItemName: "Runtime.eu",
		ResultId: "da:S_CLAMP", Type: "da:ItemProperty", Value: TValue{Type: "int", Namespace: "xsd", Value: 3}}

	ctx := context.Background()
	request := []TItem{{ItemName: "Runtime", Value: TValue{Value: 1}}}
	for name, tc := range map[string]struct {
		body string
		call func(s *Server, crh *string, cih *[]string) (interface{}, error)
		want interface{}
	}{
		"GetStatus": {`<GetStatusResponse` + xsi + `><GetStatusResult` + reply + `/>` +
			`<Status StartTime="2026-09-01T00:00:00Z" ProductVersion="2.1"><StatusInfo>fine</StatusInfo>` +
			`<VendorInfo>Example Vendor</VendorInfo><SupportedLocaleIDs>de-AT</SupportedLocaleIDs>` +
			`<SupportedInterfaceVersions>XML_DA_Version_1_0</SupportedInterfaceVersions></Status>` +
			errorsElements + `</GetStatusResponse>`,
			func(s *Server, crh *string, _ *[]string) (interface{}, error) {
				r, err := s.GetStatus(ctx, crh, "")
				return r.Response, err
			},
			TGetStatusResponse{Result: base, Errors: errs, Status: TStatus{StartTime: "2026-09-01T00:00:00Z",
				ProductVersion: "2.1", StatusInfo: "fine", VendorInfo: "Example Vendor", SupportedLocaleIDs: "de-AT",
				SupportedInterfaceVersions: "XML_DA_Version_1_0", SupportedLocaleIDList: []string{"de-AT"},
				SupportedInterfaceVersionList: []string{"XML_DA_Version_1_0"}}}},
		"Read": {`<ReadResponse` + xsi + `><ReadResult` + reply + `/><RItemList><Items` + itemAttrs + `>` + itemContent +
			`</Items></RItemList>` + errorsElements + `</ReadResponse>`,
			func(s *Server, crh *string, cih *[]string) (interface{}, error) {
				r, err := s.Read(ctx, request, crh, cih, "", nil)
				return r.Response, err
			},
			TReadResponseR{Result: base, ItemList: TItemList{Items: []TItem{item}}, Errors: errs}},
		"Write": {`<WriteResponse` + xsi + `><WriteResult` + reply + `/><RItemList><Items` + itemAttrs + `>` + itemContent +
			`</Items></RItemList>` + errorsElements + `</WriteResponse>`,
			func(s *Server, crh *string, cih *[]string) (interface{}, error) {
				r, err := s.Write(ctx, request, crh, cih, "", nil)
				return r.Response, err
			},
			TWriteResponse{Result: base, ItemList: TItemList{Items: []TItem{item}}, Errors: errs}},
		"Browse": {`<BrowseResponse` + xsi + ` ContinuationPoint="cp7" MoreElements="1"><BrowseResult` + reply + `/>` +
			`<Elements Name="Runtime" ItemPath="Plant/A" ItemName="Line.Runtime" IsItem="true" HasChildren="false">` +
			propertyElement + `</Elements><Elements Name="Pumps" IsItem="false" HasChildren="true"/>` +
			errorsElements + `</BrowseResponse>`,
			func(s *Server, crh *string, _ *[]string) (interface{}, error) {
				r, err := s.Browse(ctx, "", crh, "", TBrowseOptions{})
				return r.Response, err
			},
			TBrowseResponse{MoreElements: "1", ContinuationPoint: "cp7", Result: base, Errors: errs, Elements: []TBrowseElement{
				{Name: "Runtime", ItemPath: "Plant/A", ItemName: "Line.Runtime", IsItem: true, Properties: []TProperties{property}},
				{Name: "Pumps", HasChildren: true}}}},
		"Subscribe": {`<SubscribeResponse` + xsi + ` ServerSubHandle="sub1"><SubscribeResult` + reply + `/>` +
			`<RItemList RevisedSamplingRate="1000"><Items RevisedSamplingRate="2500"><ItemValue` + itemAttrs + `>` + itemContent +
			`</ItemValue></Items></RItemList>` + errorsElements + `</SubscribeResponse>`,
			func(s *Server, crh *string, cih *[]string) (interface{}, error) {
				r, err := s.Subscribe(ctx, request, crh, cih, "", true, 0, nil)
				return r.Response, err
			},
			TSubscribeResponse{ServerSubHandle: "sub1", Result: base, Errors: errs, ItemList: TItemListS{RevisedSamplingRate: 1000,
				Items: []TSubscribeItemValue{{RevisedSamplingRate: 2500, ItemValue: item}}}}},
		"SubscriptionPolledRefresh": {`<SubscriptionPolledRefreshResponse` + xsi + ` DataBufferOverflow="true">` +
			`<SubscriptionPolledRefreshResult` + reply + `/><RItemList SubscriptionHandle="sub1"><Items` + itemAttrs + `>` +
			itemContent + `</Items></RItemList>` + errorsElements + `</SubscriptionPolledRefreshResponse>`,
			func(s *Server, crh *string, _ *[]string) (interface{}, error) {
				r, err := s.SubscriptionPolledRefresh(ctx, "sub1", 0, "", crh, nil, TServerTime{})
				return r.Response, err
			},
			TResponseSPR{DataBufferOverflow: true, Result: base, Errors: errs,
				ItemList: TItemListSPR{SubscriptionHandle: "sub1", Items: []TItem{item}}}},
		"GetProperties": {`<GetPropertiesResponse` + xsi + `><GetPropertiesResult` + reply + `/>` +
			`<PropertyLists ItemPath="Plant/A" ItemName="Runtime" ResultID="da:S_OTHER" xsi:type="da:PropertyReplyList">` +
			propertyElement + `</PropertyLists>` + errorsElements + `</GetPropertiesResponse>`,
			func(s *Server, crh *string, _ *[]string) (interface{}, error) {
				r, err := s.GetProperties(ctx, request, TPropertyOptions{}, crh, "")
				return r.Response, err
			},
			TGetPropertiesResponse{Result: base, Errors: errs, PropertyList: []TPropertyList{{ItemPath: "Plant/A", ItemName: "Runtime",
				ResultId: "da:S_OTHER", Type: "da:PropertyReplyList", Properties: []TProperties{property}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			crh, cih := "", []string(nil)
			got, err := tc.call(bodyServer(t, tc.body), &crh, &cih)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("expected\n%+v, got\n%+v", tc.want, got)
			}
		})
	}

	// SubscriptionCancel only returns whether it succeeded, but its response type is exported.
	t.Run("SubscriptionCancel", func(t *testing.T) {
		var got TSubscriptionCancel
		doc := soapEnvelope(`<SubscriptionCancelResponse ClientRequestHandle="crh7"/>`)
		if err := xml.Unmarshal([]byte(doc), &got); err != nil {
			t.Fatal(err)
		}
		if want := (TSubscriptionCancel{Response: TResponseSC{ClientRequestHandle: "crh7"}}); !reflect.DeepEqual(got, want) {
			t.Errorf("expected %+v, got %+v", want, got)
		}
	})
}

// TestInvalidHandleAndFailedItemAreBothReported checks a refresh whose response has an
// invalid subscription handle as well as a failed item: the README tells callers to look
// for both errors with errors.As, and the response is returned along with them.
func TestInvalidHandleAndFailedItemAreBothReported(t *testing.T) {
	s := bodyServer(t, `<SubscriptionPolledRefreshResponse>`+
		`<InvalidServerSubHandles>sub1</InvalidServerSubHandles><InvalidServerSubHandles>sub2</InvalidServerSubHandles>`+
		`<RItemList><Items ItemName="Power" ResultID="E_FAIL"/></RItemList></SubscriptionPolledRefreshResponse>`)
	crh := ""
	r, err := s.SubscriptionPolledRefresh(context.Background(), "sub1", 0, "", &crh, nil, TServerTime{})
	handles := []string{"sub1", "sub2"}
	var invalid *InvalidServerSubHandlesError
	if !errors.As(err, &invalid) || !reflect.DeepEqual(invalid.Handles, handles) {
		t.Errorf("expected an *InvalidServerSubHandlesError for %q, got: %v", handles, err)
	}
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) || opcErr.Id != "E_FAIL" {
		t.Errorf("expected an *OpcResponseError for E_FAIL, got: %v", err)
	}
	if got := r.Response; !reflect.DeepEqual(got.InvalidServerSubHandles, handles) || len(got.ItemList.Items) != 1 {
		t.Errorf("expected the response along with the error, got %+v", got)
	}
}

// TestInvalidResponseTimesDiscardTheResponse checks that a ReplyTime or RcvTime that is no
// xsd:dateTime (WSDL, p. 84) fails the call, like any other value that can't be decoded, for
// every operation that returns a ReplyBase: the ReplyTime is what a caller of
// SubscriptionPolledRefresh computes the next HoldTime from.
func TestInvalidResponseTimesDiscardTheResponse(t *testing.T) {
	for _, operation := range responseCalls {
		if operation.name == "SubscriptionCancel" {
			continue // its response has no ReplyBase
		}
		for _, attr := range []string{"ReplyTime", "RcvTime"} {
			t.Run(operation.name+"/"+attr, func(t *testing.T) {
				s := bodyServer(t, `<`+operation.name+`Response><`+operation.name+`Result ServerState="running" `+
					attr+`="yesterday"/></`+operation.name+`Response>`)
				crh, cih := "crh1", []string{"h0"}
				result, err := operation.call(context.Background(), s, &crh, &cih)
				if err == nil || !strings.Contains(err.Error(), `"yesterday" is not a valid xsd:dateTime`) {
					t.Errorf("expected an error quoting the time, got: %v", err)
				}
				if !reflect.ValueOf(result).IsZero() {
					t.Errorf("expected a zero result, got %+v", result)
				}
			})
		}
	}
}
