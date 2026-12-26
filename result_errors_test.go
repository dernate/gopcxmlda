package gopcxmlda

import (
	"context"
	"encoding/xml"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func readWithFixture(t *testing.T, fixture string, itemCount int) (TRead, error) {
	t.Helper()
	s := fixtureServer(t, http.StatusOK, fixture)
	items := make([]TItem, itemCount)
	for i := range items {
		items[i] = TItem{ItemName: "x"}
	}
	crh, cih := "", []string(nil)
	return s.Read(context.Background(), items, &crh, &cih, "", nil)
}

// TestErrorsEntriesStayPairedWithTheirText is the regression test for several
// <Errors> elements collapsing into one: previously the last ID was paired with the
// texts of all elements.
func TestErrorsEntriesStayPairedWithTheirText(t *testing.T) {
	read, err := readWithFixture(t, "gsoap/read_errors.xml", 4)
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}

	wantEntries := []OpcError{
		{ID: "E_UNKNOWNITEMNAME", Text: "The item name is no longer available in the server address space"},
		{ID: "S_CLAMP", Text: "The value was accepted but clamped"},
		{ID: "E_WRITEONLY", Text: "The item is not readable"},
	}
	if !reflect.DeepEqual(read.Response.Errors.Entries, wantEntries) {
		t.Errorf("expected entries %+v, got %+v", wantEntries, read.Response.Errors.Entries)
	}
	if !reflect.DeepEqual(opcErr.Errors, wantEntries) {
		t.Errorf("expected the error to carry the entries, got %+v", opcErr.Errors)
	}
	// Backwards compatible fields: the first error code, and all texts in order.
	if opcErr.Id != "E_UNKNOWNITEMNAME" || len(opcErr.Text) != 3 || opcErr.Text[2] != "The item is not readable" {
		t.Errorf("unexpected Id/Text: %q %q", opcErr.Id, opcErr.Text)
	}
	if text, ok := read.Response.Errors.TextFor("ns9:E_WRITEONLY"); !ok || text != "The item is not readable" {
		t.Errorf("TextFor: got %q, %v", text, ok)
	}
	if _, ok := read.Response.Errors.TextFor("E_FAIL"); ok {
		t.Error("TextFor: expected no text for a ResultID that doesn't occur")
	}
}

// TestOpcResponseErrorNamesTheAffectedItems checks that the error says which items
// carry which ResultID and why, including success codes.
func TestOpcResponseErrorNamesTheAffectedItems(t *testing.T) {
	_, err := readWithFixture(t, "gsoap/read_errors.xml", 4)
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	want := []ItemResult{
		{ItemName: "Does/Not/Exist", ClientItemHandle: "h1", ResultID: "E_UNKNOWNITEMNAME",
			Text: "The item name is no longer available in the server address space"},
		{ItemName: "Plant/Setpoint", ClientItemHandle: "h2", ResultID: "S_CLAMP", Text: "The value was accepted but clamped"},
		{ItemName: "Secret", ItemPath: "Plant/", ClientItemHandle: "h3", ResultID: "E_WRITEONLY", Text: "The item is not readable"},
	}
	if !reflect.DeepEqual(opcErr.Items, want) {
		t.Fatalf("expected items %+v, got %+v", want, opcErr.Items)
	}
	if opcErr.Items[0].Failed() != true || opcErr.Items[1].Failed() != false || opcErr.Items[2].Failed() != true {
		t.Errorf("unexpected Failed() results for %+v", opcErr.Items)
	}

	msg := err.Error()
	for _, part := range []string{
		"Id: E_UNKNOWNITEMNAME, Text: [", // the form of earlier versions stays the prefix
		"errors: E_UNKNOWNITEMNAME (The item name is no longer available",
		"S_CLAMP (The value was accepted but clamped)",
		"items: Does/Not/Exist: E_UNKNOWNITEMNAME (The item name",
		"Plant/Secret: E_WRITEONLY (The item is not readable)",
	} {
		if !strings.Contains(msg, part) {
			t.Errorf("expected %q in error message: %s", part, msg)
		}
	}
}

// TestItemTextsMatchDespiteDifferentPrefixes covers the Axis dialect, which qualifies
// the same ResultID with a different prefix on every element.
func TestItemTextsMatchDespiteDifferentPrefixes(t *testing.T) {
	_, err := readWithFixture(t, "axis/read.xml", 3)
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	if len(opcErr.Items) != 2 {
		t.Fatalf("expected 2 failed items, got %+v", opcErr.Items)
	}
	for _, item := range opcErr.Items {
		if item.Text != "Invalid node" || !SameResultID(item.ResultID, "E_INVALIDITEMPATH") {
			t.Errorf("expected text %q for %s, got %+v", "Invalid node", item.ItemName, item)
		}
	}
}

func TestItemResultsOfOtherOperations(t *testing.T) {
	t.Run("Subscribe", func(t *testing.T) {
		s := fixtureServer(t, http.StatusOK, "gsoap/subscribe.xml")
		crh, cih := "", []string(nil)
		sub, err := s.Subscribe(context.Background(), []TItem{{ItemName: "a"}, {ItemName: "b"}}, &crh, &cih, "", true, 1000, nil)
		var opcErr *OpcResponseError
		if !errors.As(err, &opcErr) || len(opcErr.Items) != 1 || opcErr.Items[0].ClientItemHandle != "s1" {
			t.Fatalf("expected the failed subscribe item in the error, got %v", err)
		}
		if !reflect.DeepEqual(sub.ItemResults(), opcErr.Items) {
			t.Errorf("expected ItemResults() to match the error's items, got %+v", sub.ItemResults())
		}
	})
	t.Run("GetProperties", func(t *testing.T) {
		s := fixtureServer(t, http.StatusOK, "axis/getproperties.xml")
		crh := ""
		_, err := s.GetProperties(context.Background(), []TItem{{ItemName: "Plant/Missing"}}, TPropertyOptions{}, &crh, "")
		var opcErr *OpcResponseError
		if !errors.As(err, &opcErr) || len(opcErr.Items) != 1 {
			t.Fatalf("expected one failed property list in the error, got %v", err)
		}
		if item := opcErr.Items[0]; item.ItemName != "Plant/Missing" || item.Text != "Unknown node" {
			t.Errorf("unexpected item: %+v", item)
		}
	})
}

// TestItemResultsWithoutErrorsElement covers a server that marks failed items only by
// their ResultID and sends no <Errors> (e.g. ReturnErrorText off): the call returns an
// error naming the failed items, and the response along with it.
func TestItemResultsWithoutErrorsElement(t *testing.T) {
	s := bodyServer(t, `<ReadResponse><RItemList>`+
		`<Items ItemName="ok"><Value xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="xsd:int">1</Value></Items>`+
		`<Items ItemName="missing" ClientItemHandle="h1" ResultID="ns1:E_INVALIDITEMPATH"/>`+
		`</RItemList></ReadResponse>`)
	crh, cih := "", []string(nil)
	read, err := s.Read(context.Background(), []TItem{{ItemName: "ok"}, {ItemName: "missing"}}, &crh, &cih, "", nil)
	want := []ItemResult{{ItemName: "missing", ClientItemHandle: "h1", ResultID: "ns1:E_INVALIDITEMPATH"}}
	if got := read.ItemResults(); !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
	if len(read.Response.Errors.Entries) != 0 {
		t.Fatalf("expected no response-level errors, got %+v", read.Response.Errors.Entries)
	}
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	if wantErr := (&OpcResponseError{Id: "ns1:E_INVALIDITEMPATH", Items: want}); !reflect.DeepEqual(opcErr, wantErr) {
		t.Errorf("expected %+v, got %+v", wantErr, opcErr)
	}
	if items := read.Response.ItemList.Items; len(items) != 2 || items[0].Value.Value != 1 {
		t.Errorf("expected the healthy item to be returned as well, got %+v", items)
	}
}

func TestResultIDHelpers(t *testing.T) {
	if !SameResultID("E_FAIL", "ns3:E_FAIL") || !SameResultID("ns1:E_FAIL", "ns2:E_FAIL") || SameResultID("E_FAIL", "E_BUSY") {
		t.Error("unexpected SameResultID results")
	}
	for id, failed := range map[string]bool{"E_FAIL": true, "ns1:E_FAIL": true, "S_CLAMP": false, "ns2:S_UNSUPPORTEDRATE": false} {
		if got := (ItemResult{ResultID: id}).Failed(); got != failed {
			t.Errorf("Failed() for %s: expected %v, got %v", id, failed, got)
		}
	}
}

// TestPropertyLevelResultsAreAttributed covers a ResultID on a single property (here:
// optional properties the item doesn't have) - the error must name item and property.
func TestPropertyLevelResultsAreAttributed(t *testing.T) {
	s := fixtureServer(t, http.StatusOK, "axis/getproperties_pid.xml")
	crh := ""
	props, err := s.GetProperties(context.Background(), []TItem{{ItemName: "Plant/Voltage"}},
		TPropertyOptions{ReturnAllProperties: true}, &crh, "")
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	want := []ItemResult{
		{ItemName: "Plant/Voltage", Property: "lowEU", ResultID: "ns2:E_INVALIDPID", Text: "Invalid property for item"},
		{ItemName: "Plant/Voltage", Property: "highEU", ResultID: "ns3:E_INVALIDPID", Text: "Invalid property for item"},
	}
	if !reflect.DeepEqual(opcErr.Items, want) {
		t.Fatalf("expected %+v, got %+v", want, opcErr.Items)
	}
	if !strings.Contains(err.Error(), "Plant/Voltage property lowEU: ns2:E_INVALIDPID (Invalid property for item)") {
		t.Errorf("expected item and property in the message, got: %v", err)
	}
	// The properties that could be returned are still there.
	list := props.Response.PropertyList[0]
	if len(list.Properties) != 5 || list.Properties[1].Value.Value != float32(10.25) || list.Properties[3].ResultId == "" {
		t.Errorf("unexpected properties: %+v", list.Properties)
	}
}

func TestBrowsePropertyResults(t *testing.T) {
	doc := soapEnvelope(`<BrowseResponse>` +
		`<Elements Name="Voltage" ItemName="Plant/Voltage" IsItem="true">` +
		`<Properties Name="value"><Value xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="xsd:float">1</Value></Properties>` +
		`<Properties Name="lowEU" ResultID="E_INVALIDPID"/>` +
		`</Elements>` +
		`<Errors ID="E_INVALIDPID"><Text>Invalid property for item</Text></Errors>` +
		`</BrowseResponse>`)
	var browse TBrowse
	if err := xml.Unmarshal([]byte(doc), &browse); err != nil {
		t.Fatal(err)
	}
	want := []ItemResult{{ItemName: "Plant/Voltage", Property: "lowEU", ResultID: "E_INVALIDPID", Text: "Invalid property for item"}}
	if got := browse.ItemResults(); !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
}

// bodyServer answers every request with body wrapped in a SOAP envelope.
func bodyServer(t *testing.T, body string) *Server {
	t.Helper()
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", DefaultContentType)
		_, _ = w.Write([]byte(soapEnvelope(body)))
	})
	t.Cleanup(ts.Close)
	return s
}

// TestWriteItemResults covers a Write in which one item is accepted, one is clamped and
// one is rejected: the accepted item must not show up, and the clamped one must not
// count as failed.
func TestWriteItemResults(t *testing.T) {
	s := bodyServer(t, `<WriteResponse><RItemList>`+
		`<Items ItemName="Accepted" ClientItemHandle="w0"/>`+
		`<Items ItemName="Clamped" ClientItemHandle="w1" ResultID="S_CLAMP"/>`+
		`<Items ItemPath="Plant/" ItemName="ReadOnly" ClientItemHandle="w2" ResultID="ns1:E_READONLY"/>`+
		`</RItemList>`+
		`<Errors ID="ns2:E_READONLY"><Text>The item is not writable</Text></Errors>`+
		`<Errors ID="S_CLAMP"><Text>The value was accepted but clamped</Text></Errors>`+
		`</WriteResponse>`)
	items := []TItem{
		{ItemName: "Accepted", Value: TValue{Value: 1}},
		{ItemName: "Clamped", Value: TValue{Value: 2}},
		{ItemPath: "Plant/", ItemName: "ReadOnly", Value: TValue{Value: 3}},
	}
	crh, cih := "", []string(nil)
	write, err := s.Write(context.Background(), items, &crh, &cih, "", nil)
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	want := []ItemResult{
		{ItemName: "Clamped", ClientItemHandle: "w1", ResultID: "S_CLAMP", Text: "The value was accepted but clamped"},
		{ItemName: "ReadOnly", ItemPath: "Plant/", ClientItemHandle: "w2", ResultID: "ns1:E_READONLY", Text: "The item is not writable"},
	}
	if got := write.ItemResults(); !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
	if !reflect.DeepEqual(opcErr.Items, want) {
		t.Errorf("expected the error to carry the same items, got %+v", opcErr.Items)
	}
	if want[0].Failed() || !want[1].Failed() {
		t.Errorf("expected only the rejected item to count as failed: %+v", want)
	}
}

// TestPolledRefreshItemResults covers an item that fails after the subscription was
// established, next to one that still delivers values.
func TestPolledRefreshItemResults(t *testing.T) {
	s := bodyServer(t, `<SubscriptionPolledRefreshResponse><RItemList SubscriptionHandle="sub1">`+
		`<Items ItemName="Plant/Power" ClientItemHandle="s0"><Value xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="xsd:int">74</Value></Items>`+
		`<Items ItemName="Plant/Removed" ClientItemHandle="s1" ResultID="E_UNKNOWNITEMNAME"/>`+
		`</RItemList>`+
		`<Errors ID="E_UNKNOWNITEMNAME"><Text>The item name is no longer available</Text></Errors>`+
		`</SubscriptionPolledRefreshResponse>`)
	crh := ""
	refresh, err := s.SubscriptionPolledRefresh(context.Background(), "sub1", 1000, "", &crh, nil, TServerTime{UseClientTime: true})
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	want := []ItemResult{{ItemName: "Plant/Removed", ClientItemHandle: "s1", ResultID: "E_UNKNOWNITEMNAME", Text: "The item name is no longer available"}}
	if got := refresh.ItemResults(); !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
	if !reflect.DeepEqual(opcErr.Items, want) {
		t.Errorf("expected the error to carry the same items, got %+v", opcErr.Items)
	}
	// The value of the healthy item is still there.
	if items := refresh.Response.ItemList.Items; len(items) != 2 || items[0].Value.Value != 74 {
		t.Errorf("unexpected items: %+v", items)
	}
}

// TestBrowseErrorNamesElementAndProperty checks that the error returned by Browse
// attributes each ResultID to the right one of several elements.
func TestBrowseErrorNamesElementAndProperty(t *testing.T) {
	s := bodyServer(t, `<BrowseResponse>`+
		`<Elements Name="Voltage" ItemName="Plant/Voltage" IsItem="true"><Properties Name="lowEU" ResultID="E_INVALIDPID"/></Elements>`+
		`<Elements Name="Folder" ItemName="Plant/Folder" HasChildren="true"/>`+
		`<Elements Name="Power" ItemPath="Plant/" ItemName="Power" IsItem="true"><Properties Name="value" ResultID="E_WRITEONLY"/></Elements>`+
		`<Errors ID="E_INVALIDPID"><Text>Invalid property for item</Text></Errors>`+
		`<Errors ID="E_WRITEONLY"><Text>The item is not readable</Text></Errors>`+
		`</BrowseResponse>`)
	crh := ""
	browse, err := s.Browse(context.Background(), "Plant", &crh, "", TBrowseOptions{ReturnAllProperties: true})
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	want := []ItemResult{
		{ItemName: "Plant/Voltage", Property: "lowEU", ResultID: "E_INVALIDPID", Text: "Invalid property for item"},
		{ItemName: "Power", ItemPath: "Plant/", Property: "value", ResultID: "E_WRITEONLY", Text: "The item is not readable"},
	}
	if !reflect.DeepEqual(opcErr.Items, want) {
		t.Fatalf("expected %+v, got %+v", want, opcErr.Items)
	}
	if len(browse.Response.Elements) != 3 {
		t.Errorf("expected all 3 elements to be returned, got %+v", browse.Response.Elements)
	}
}

// TestErrorsOfOperationsWithoutItems covers GetStatus and SubscriptionCancel, whose
// responses have no items: an <Errors> element must still be reported, without items.
func TestErrorsOfOperationsWithoutItems(t *testing.T) {
	const errorsElement = `<Errors ID="E_FAIL"><Text>Something went wrong</Text></Errors>`
	check := func(t *testing.T, err error) {
		t.Helper()
		var opcErr *OpcResponseError
		if !errors.As(err, &opcErr) {
			t.Fatalf("expected an *OpcResponseError, got: %v", err)
		}
		if want := []OpcError{{ID: "E_FAIL", Text: "Something went wrong"}}; !reflect.DeepEqual(opcErr.Errors, want) {
			t.Errorf("expected errors %+v, got %+v", want, opcErr.Errors)
		}
		if len(opcErr.Items) != 0 || strings.Contains(err.Error(), "items:") {
			t.Errorf("expected no items, got %+v in: %v", opcErr.Items, err)
		}
	}
	t.Run("GetStatus", func(t *testing.T) {
		s := bodyServer(t, `<GetStatusResponse>`+errorsElement+`</GetStatusResponse>`)
		crh := ""
		_, err := s.GetStatus(context.Background(), &crh, "")
		check(t, err)
	})
	t.Run("SubscriptionCancel", func(t *testing.T) {
		s := bodyServer(t, `<SubscriptionCancelResponse>`+errorsElement+`</SubscriptionCancelResponse>`)
		crh := ""
		ok, err := s.SubscriptionCancel(context.Background(), "sub1", "", &crh)
		if ok {
			t.Error("expected the cancellation not to be reported as successful")
		}
		check(t, err)
	})
}

// TestMalformedErrorsElementIsAnError checks that a broken <Errors> element fails the
// whole call instead of being dropped, which would hide the server's error.
func TestMalformedErrorsElementIsAnError(t *testing.T) {
	s := bodyServer(t, `<ReadResponse><RItemList><Items ItemName="a" ResultID="E_FAIL"/></RItemList>`+
		`<Errors ID="E_FAIL"><Text>unclosed</Errors></ReadResponse>`)
	crh, cih := "", []string(nil)
	read, err := s.Read(context.Background(), []TItem{{ItemName: "a"}}, &crh, &cih, "", nil)
	var syntaxErr *xml.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("expected an *xml.SyntaxError, got: %v", err)
	}
	if !reflect.DeepEqual(read, TRead{}) {
		t.Errorf("expected a zero result, got %+v", read)
	}
}

// TestSuccessCodesAreNoError checks that a response whose only result codes are success
// codes is returned without an error: with those the value is useful, and a subscription
// exists (p. 21, section 2.6; p. 37, section 3.1.9). The codes themselves stay visible.
func TestSuccessCodesAreNoError(t *testing.T) {
	ctx := context.Background()
	check := func(t *testing.T, err error, errs OpcErrors, got, want []ItemResult) {
		t.Helper()
		if err != nil {
			t.Fatalf("expected no error for a success code, got: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("expected item results %+v, got %+v", want, got)
		}
		if wantErrs := []OpcError{{ID: want[0].ResultID, Text: want[0].Text}}; !reflect.DeepEqual(errs.Entries, wantErrs) {
			t.Errorf("expected the <Errors> entries %+v, got %+v", wantErrs, errs.Entries)
		}
	}
	t.Run("Write S_CLAMP", func(t *testing.T) {
		s := bodyServer(t, `<WriteResponse><RItemList><Items ItemName="Setpoint" ResultID="S_CLAMP"/></RItemList>`+
			`<Errors ID="S_CLAMP"><Text>Clamped</Text></Errors></WriteResponse>`)
		crh, cih := "", []string(nil)
		w, err := s.Write(ctx, []TItem{{ItemName: "Setpoint", Value: TValue{Value: 1}}}, &crh, &cih, "", nil)
		check(t, err, w.Response.Errors, w.ItemResults(),
			[]ItemResult{{ItemName: "Setpoint", ResultID: "S_CLAMP", Text: "Clamped"}})
	})
	t.Run("Subscribe prefixed S_UNSUPPORTEDRATE", func(t *testing.T) {
		s := bodyServer(t, `<SubscribeResponse ServerSubHandle="sub1"><RItemList><Items RevisedSamplingRate="500">`+
			`<ItemValue ItemName="Power" ResultID="ns1:S_UNSUPPORTEDRATE"/></Items></RItemList>`+
			`<Errors ID="ns1:S_UNSUPPORTEDRATE"><Text>Rate revised</Text></Errors></SubscribeResponse>`)
		crh, cih := "", []string(nil)
		sub, err := s.Subscribe(ctx, []TItem{{ItemName: "Power"}}, &crh, &cih, "", true, 1000, nil)
		check(t, err, sub.Response.Errors, sub.ItemResults(),
			[]ItemResult{{ItemName: "Power", ResultID: "ns1:S_UNSUPPORTEDRATE", Text: "Rate revised"}})
		if sub.Response.ServerSubHandle != "sub1" {
			t.Errorf("expected ServerSubHandle sub1, got %q", sub.Response.ServerSubHandle)
		}
	})
	t.Run("SubscriptionPolledRefresh S_DATAQUEUEOVERFLOW", func(t *testing.T) {
		s := bodyServer(t, `<SubscriptionPolledRefreshResponse DataBufferOverflow="true"><RItemList>`+
			`<Items ItemName="Power" ResultID="S_DATAQUEUEOVERFLOW"/></RItemList>`+
			`<Errors ID="S_DATAQUEUEOVERFLOW"><Text>Changes lost</Text></Errors></SubscriptionPolledRefreshResponse>`)
		crh := ""
		r, err := s.SubscriptionPolledRefresh(ctx, "sub1", 0, "", &crh, nil, TServerTime{UseClientTime: true})
		check(t, err, r.Response.Errors, r.ItemResults(),
			[]ItemResult{{ItemName: "Power", ResultID: "S_DATAQUEUEOVERFLOW", Text: "Changes lost"}})
	})
	t.Run("Read vendor success code", func(t *testing.T) {
		s := bodyServer(t, `<ReadResponse xmlns:v="http://vendor.example.invalid/codes"><RItemList>`+
			`<Items ItemName="Power" ResultID="v:S_SIMULATED"/></RItemList>`+
			`<Errors ID="v:S_SIMULATED"><Text>Simulated</Text></Errors></ReadResponse>`)
		crh, cih := "", []string(nil)
		r, err := s.Read(ctx, []TItem{{ItemName: "Power"}}, &crh, &cih, "", nil)
		check(t, err, r.Response.Errors, r.ItemResults(),
			[]ItemResult{{ItemName: "Power", ResultID: "v:S_SIMULATED", Text: "Simulated"}})
	})
}

// TestErrorIdNamesTheErrorCode checks that a success code sent before the error code
// neither hides the error nor becomes its Id, and that the error still carries both.
func TestErrorIdNamesTheErrorCode(t *testing.T) {
	s := bodyServer(t, `<WriteResponse><RItemList>`+
		`<Items ItemName="Clamped" ResultID="S_CLAMP"/><Items ItemName="ReadOnly" ResultID="E_READONLY"/></RItemList>`+
		`<Errors ID="S_CLAMP"><Text>Clamped</Text></Errors>`+
		`<Errors ID="E_READONLY"><Text>Not writable</Text></Errors></WriteResponse>`)
	items := []TItem{{ItemName: "Clamped", Value: TValue{Value: 1}}, {ItemName: "ReadOnly", Value: TValue{Value: 2}}}
	crh, cih := "", []string(nil)
	w, err := s.Write(context.Background(), items, &crh, &cih, "", nil)
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	want := &OpcResponseError{
		Id:     "E_READONLY",
		Text:   []string{"Clamped", "Not writable"},
		Errors: []OpcError{{ID: "S_CLAMP", Text: "Clamped"}, {ID: "E_READONLY", Text: "Not writable"}},
		Items: []ItemResult{
			{ItemName: "Clamped", ResultID: "S_CLAMP", Text: "Clamped"},
			{ItemName: "ReadOnly", ResultID: "E_READONLY", Text: "Not writable"},
		},
	}
	if !reflect.DeepEqual(opcErr, want) {
		t.Errorf("expected %+v, got %+v", want, opcErr)
	}
	if w.Response.Errors.Id != "S_CLAMP" {
		t.Errorf("expected the response to keep the first <Errors> ID, got %q", w.Response.Errors.Id)
	}
}

// TestResultIDAloneDecidesAboutTheError checks for every operation with items that the
// ResultIDs decide whether the call fails, with <Errors> only adding texts: a server
// leaves <Errors> out if ReturnErrorText is false (p. 38, section 3.1.9).
func TestResultIDAloneDecidesAboutTheError(t *testing.T) {
	ctx := context.Background()
	items := []TItem{{ItemName: "A", Value: TValue{Value: 1}}}
	// Each call returns the item results of the response, along with the error.
	read := func(s *Server) ([]ItemResult, error) {
		crh, cih := "", []string(nil)
		r, err := s.Read(ctx, items, &crh, &cih, "", nil)
		return r.ItemResults(), err
	}
	write := func(s *Server) ([]ItemResult, error) {
		crh, cih := "", []string(nil)
		r, err := s.Write(ctx, items, &crh, &cih, "", map[string]interface{}{"ReturnErrorText": false})
		return r.ItemResults(), err
	}
	subscribe := func(s *Server) ([]ItemResult, error) {
		crh, cih := "", []string(nil)
		r, err := s.Subscribe(ctx, items, &crh, &cih, "", true, 1000, nil)
		return r.ItemResults(), err
	}
	refresh := func(s *Server) ([]ItemResult, error) {
		crh := ""
		r, err := s.SubscriptionPolledRefresh(ctx, "sub1", 0, "", &crh, nil, TServerTime{UseClientTime: true})
		return r.ItemResults(), err
	}
	browse := func(s *Server) ([]ItemResult, error) {
		crh := ""
		r, err := s.Browse(ctx, "", &crh, "", TBrowseOptions{ReturnAllProperties: true})
		return r.ItemResults(), err
	}
	getProperties := func(s *Server) ([]ItemResult, error) {
		crh := ""
		r, err := s.GetProperties(ctx, items, TPropertyOptions{ReturnAllProperties: true}, &crh, "")
		return r.ItemResults(), err
	}
	const clampText = `<Errors ID="S_CLAMP"><Text>Clamped</Text></Errors>`

	cases := []struct {
		name, body string
		call       func(*Server) ([]ItemResult, error)
		wantId     string // of the *OpcResponseError; empty if the call must succeed
		wantItems  []ItemResult
	}{
		{"Read", `<ReadResponse><RItemList><Items ItemName="A" ResultID="E_WRITEONLY"/></RItemList></ReadResponse>`,
			read, "E_WRITEONLY", []ItemResult{{ItemName: "A", ResultID: "E_WRITEONLY"}}},
		{"Write", `<WriteResponse><RItemList><Items ItemName="A" ResultID="E_READONLY"/></RItemList></WriteResponse>`,
			write, "E_READONLY", []ItemResult{{ItemName: "A", ResultID: "E_READONLY"}}},
		{"Subscribe", `<SubscribeResponse ServerSubHandle="sub1"><RItemList><Items><ItemValue ItemName="A" ResultID="v:E_CUSTOM"/></Items></RItemList></SubscribeResponse>`,
			subscribe, "v:E_CUSTOM", []ItemResult{{ItemName: "A", ResultID: "v:E_CUSTOM"}}},
		{"SubscriptionPolledRefresh", `<SubscriptionPolledRefreshResponse><RItemList><Items ItemName="A" ResultID="E_UNKNOWNITEMNAME"/></RItemList></SubscriptionPolledRefreshResponse>`,
			refresh, "E_UNKNOWNITEMNAME", []ItemResult{{ItemName: "A", ResultID: "E_UNKNOWNITEMNAME"}}},
		{"Browse property", `<BrowseResponse><Elements ItemName="A"><Properties Name="lowEU" ResultID="E_INVALIDPID"/></Elements></BrowseResponse>`,
			browse, "E_INVALIDPID", []ItemResult{{ItemName: "A", Property: "lowEU", ResultID: "E_INVALIDPID"}}},
		{"GetProperties list", `<GetPropertiesResponse><PropertyLists ItemName="A" ResultID="E_UNKNOWNITEMNAME"/></GetPropertiesResponse>`,
			getProperties, "E_UNKNOWNITEMNAME", []ItemResult{{ItemName: "A", ResultID: "E_UNKNOWNITEMNAME"}}},
		{"GetProperties property", `<GetPropertiesResponse><PropertyLists ItemName="A"><Properties Name="lowEU" ResultID="E_INVALIDPID"/></PropertyLists></GetPropertiesResponse>`,
			getProperties, "E_INVALIDPID", []ItemResult{{ItemName: "A", Property: "lowEU", ResultID: "E_INVALIDPID"}}},

		{"success code only", `<WriteResponse><RItemList><Items ItemName="A" ResultID="S_CLAMP"/></RItemList></WriteResponse>`,
			write, "", []ItemResult{{ItemName: "A", ResultID: "S_CLAMP"}}},
		{"error code after a success code", `<WriteResponse><RItemList><Items ItemName="A" ResultID="S_CLAMP"/><Items ItemName="B" ResultID="E_READONLY"/></RItemList></WriteResponse>`,
			write, "E_READONLY", []ItemResult{{ItemName: "A", ResultID: "S_CLAMP"}, {ItemName: "B", ResultID: "E_READONLY"}}},
		{"text for the success code only", `<WriteResponse><RItemList><Items ItemName="A" ResultID="S_CLAMP"/><Items ItemName="B" ResultID="E_READONLY"/></RItemList>` + clampText + `</WriteResponse>`,
			write, "E_READONLY", []ItemResult{{ItemName: "A", ResultID: "S_CLAMP", Text: "Clamped"}, {ItemName: "B", ResultID: "E_READONLY"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			results, err := tc.call(bodyServer(t, tc.body))
			if !reflect.DeepEqual(results, tc.wantItems) {
				t.Errorf("expected the response's item results %+v, got %+v", tc.wantItems, results)
			}
			if tc.wantId == "" {
				if err != nil {
					t.Fatalf("expected no error, got: %v", err)
				}
				return
			}
			var opcErr *OpcResponseError
			if !errors.As(err, &opcErr) {
				t.Fatalf("expected an *OpcResponseError, got: %v", err)
			}
			if opcErr.Id != tc.wantId || !reflect.DeepEqual(opcErr.Items, tc.wantItems) {
				t.Errorf("expected Id %s and items %+v, got %s and %+v", tc.wantId, tc.wantItems, opcErr.Id, opcErr.Items)
			}
		})
	}
}

// TestErrorsEntryWithoutIDDoesNotHideALaterCode checks that an <Errors> element with an
// empty ID is skipped, not taken as the end of the search for an error code.
func TestErrorsEntryWithoutIDDoesNotHideALaterCode(t *testing.T) {
	s := bodyServer(t, `<GetStatusResponse><Errors ID=""/><Errors ID="E_FAIL"/></GetStatusResponse>`)
	crh := ""
	_, err := s.GetStatus(context.Background(), &crh, "")
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	if opcErr.Id != "E_FAIL" {
		t.Errorf("expected Id E_FAIL, got %q", opcErr.Id)
	}
}

// TestErrorIdPrefersTheErrorsElement checks which code names the error if an <Errors>
// element and an item disagree: the one of the <Errors> element.
func TestErrorIdPrefersTheErrorsElement(t *testing.T) {
	s := bodyServer(t, `<ReadResponse><RItemList><Items ItemName="Power" ResultID="E_WRITEONLY"/></RItemList>`+
		`<Errors ID="E_FAIL"/></ReadResponse>`)
	crh, cih := "", []string(nil)
	_, err := s.Read(context.Background(), []TItem{{ItemName: "Power"}}, &crh, &cih, "", nil)
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	if opcErr.Id != "E_FAIL" {
		t.Errorf("expected Id E_FAIL, got %q", opcErr.Id)
	}
}

// TestResultIDIgnoresSurroundingWhitespace checks that whitespace around a ResultID, which
// is an xsd:QName (WSDL, p. 86), doesn't turn a success code into an error code or keep two
// IDs from matching. The strings the caller sees stay as sent.
func TestResultIDIgnoresSurroundingWhitespace(t *testing.T) {
	write := func(t *testing.T, resultID string) (TWrite, error) {
		t.Helper()
		s := bodyServer(t, `<WriteResponse><RItemList><Items ItemName="Setpoint" ResultID="`+resultID+`"/></RItemList></WriteResponse>`)
		crh, cih := "", []string(nil)
		return s.Write(context.Background(), []TItem{{ItemName: "Setpoint", Value: TValue{Value: 1}}}, &crh, &cih, "", nil)
	}
	t.Run("success code", func(t *testing.T) {
		response, err := write(t, " S_CLAMP ")
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}
		results := response.ItemResults()
		if len(results) != 1 || results[0].ResultID != " S_CLAMP " || results[0].Failed() {
			t.Errorf("expected one result, as sent and not failed, got %+v", results)
		}
	})
	t.Run("error code", func(t *testing.T) {
		response, err := write(t, "&#x9; ns1:E_READONLY&#xD;&#xA;")
		var opcErr *OpcResponseError
		if !errors.As(err, &opcErr) {
			t.Fatalf("expected an *OpcResponseError, got: %v", err)
		}
		results := response.ItemResults()
		if len(results) != 1 || !results[0].Failed() || !SameResultID(results[0].ResultID, "E_READONLY") {
			t.Errorf("expected one failed E_READONLY result, got %+v", results)
		}
	})
	t.Run("SameResultID", func(t *testing.T) {
		for _, pair := range [][2]string{
			{" S_CLAMP ", "S_CLAMP"}, {"S_CLAMP", "\t\r\nS_CLAMP\n"}, {" ns1:S_CLAMP", "ns2:S_CLAMP "},
		} {
			if !SameResultID(pair[0], pair[1]) {
				t.Errorf("expected %q and %q to be the same", pair[0], pair[1])
			}
		}
	})
	t.Run("Failed", func(t *testing.T) {
		if (ItemResult{ResultID: " S_CLAMP"}).Failed() {
			t.Error("expected a padded success code not to count as failed")
		}
		if !(ItemResult{ResultID: " E_FAIL "}).Failed() {
			t.Error("expected a padded error code to count as failed")
		}
	})
}

// TestErrorsElementFailsEveryOperation checks that an <Errors> element with an error code is
// enough for an *OpcResponseError, whichever operation it answers, and that the error holds
// all of it. Only the first element has an xsi:type here.
func TestErrorsElementFailsEveryOperation(t *testing.T) {
	want := &OpcResponseError{Id: "ns1:E_FAIL", Type: "ns1:OPCError", Text: []string{"Failed", "Busy"},
		Errors: []OpcError{{ID: "ns1:E_FAIL", Text: "Failed"}, {ID: "E_BUSY", Text: "Busy"}}}
	for _, operation := range responseCalls {
		t.Run(operation.name, func(t *testing.T) {
			s := bodyServer(t, `<`+operation.name+`Response xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">`+
				`<Errors ID="ns1:E_FAIL" xsi:type="ns1:OPCError"><Text>Failed</Text></Errors>`+
				`<Errors ID="E_BUSY"><Text>Busy</Text></Errors></`+operation.name+`Response>`)
			crh, cih := "crh1", []string{"h0"}
			_, err := operation.call(context.Background(), s, &crh, &cih)
			var opcErr *OpcResponseError
			if !errors.As(err, &opcErr) {
				t.Fatalf("expected an *OpcResponseError, got: %v", err)
			}
			if !reflect.DeepEqual(opcErr, want) {
				t.Errorf("expected %+v, got %+v", want, opcErr)
			}
		})
	}
}

// TestFailedPropertyListIsAttributedToItsItem checks the result of a whole property list,
// whose item is identified by path and name together.
func TestFailedPropertyListIsAttributedToItsItem(t *testing.T) {
	s := bodyServer(t, `<GetPropertiesResponse><PropertyLists ItemPath="Line1/" ItemName="Power" ResultID="E_UNKNOWNITEMNAME"/>`+
		`<PropertyLists ItemPath="Line2/" ItemName="Power"><Properties Name="lowEU" ResultID="E_INVALIDPID"/></PropertyLists>`+
		`</GetPropertiesResponse>`)
	crh := ""
	r, err := s.GetProperties(context.Background(), []TItem{{ItemPath: "Line1/", ItemName: "Power"}, {ItemPath: "Line2/", ItemName: "Power"}},
		TPropertyOptions{}, &crh, "")
	want := []ItemResult{
		{ItemPath: "Line1/", ItemName: "Power", ResultID: "E_UNKNOWNITEMNAME"},
		{ItemPath: "Line2/", ItemName: "Power", Property: "lowEU", ResultID: "E_INVALIDPID"},
	}
	if got := r.ItemResults(); err == nil || !reflect.DeepEqual(got, want) {
		t.Errorf("expected %+v along with an error, got %+v, %v", want, got, err)
	}
}

// TestSeveralTextsOfOneErrorAreJoined pins the text of an <Errors> element with more than
// one <Text>. The schema allows only one (WSDL, p. 87), so nothing documents this.
func TestSeveralTextsOfOneErrorAreJoined(t *testing.T) {
	s := bodyServer(t, `<GetStatusResponse><Errors ID="E_FAIL"><Text>first</Text><Text>second</Text></Errors></GetStatusResponse>`)
	crh := ""
	r, _ := s.GetStatus(context.Background(), &crh, "")
	want := OpcErrors{Id: "E_FAIL", Text: []string{"first", "second"}, Entries: []OpcError{{ID: "E_FAIL", Text: "first\nsecond"}}}
	if got := r.Response.Errors; !reflect.DeepEqual(got, want) {
		t.Errorf("expected %+v, got %+v", want, got)
	}
}

// TestOpcResponseErrorMessage checks the form that the doc comment of Error describes: the
// one of earlier versions, then the single errors if there is more than one, then the
// affected items. The separators are a pin.
func TestOpcResponseErrorMessage(t *testing.T) {
	fail, busy := OpcError{ID: "E_FAIL", Text: "Failed"}, OpcError{ID: "E_BUSY", Text: "Busy"}
	power := ItemResult{ItemPath: "Line1/", ItemName: "Power", ResultID: "E_FAIL", Text: "Failed"}
	mode := ItemResult{ItemName: "Mode", Property: "lowEU", ResultID: "E_BUSY"}
	for name, tc := range map[string]struct {
		err  OpcResponseError
		want string
	}{
		"one error": {OpcResponseError{Id: "E_FAIL", Text: []string{"Failed"}, Type: "t", Errors: []OpcError{fail}},
			"Id: E_FAIL, Text: [Failed], Type: t"},
		"two errors": {OpcResponseError{Id: "E_FAIL", Text: []string{"Failed", "Busy"}, Errors: []OpcError{fail, busy}},
			"Id: E_FAIL, Text: [Failed Busy], Type: ; errors: E_FAIL (Failed), E_BUSY (Busy)"},
		"one item": {OpcResponseError{Id: "E_FAIL", Items: []ItemResult{power}},
			"Id: E_FAIL, Text: [], Type: ; items: Line1/Power: E_FAIL (Failed)"},
		"two items": {OpcResponseError{Id: "E_FAIL", Items: []ItemResult{power, mode}},
			"Id: E_FAIL, Text: [], Type: ; items: Line1/Power: E_FAIL (Failed), Mode property lowEU: E_BUSY"},
	} {
		if got := tc.err.Error(); got != tc.want {
			t.Errorf("%s: expected\n%q, got\n%q", name, tc.want, got)
		}
	}
}
