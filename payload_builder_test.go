package gopcxmlda

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testServer() *Server {
	u, _ := url.Parse("http://example.invalid/opcxmlda")
	return &Server{Url: u, LocaleID: "en-US"}
}

// writeRequestBody calls the public Write with items and returns the request body the
// server received.
func writeRequestBody(t *testing.T, items []TItem) string {
	t.Helper()
	var body []byte
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(soapEnvelope(`<WriteResponse/>`)))
	})
	defer ts.Close()
	crh, cih := "", []string(nil)
	if _, err := s.Write(context.Background(), items, &crh, &cih, "ns1", nil); err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestBuildGetStatusPayloadEscapesAttributes(t *testing.T) {
	crh := `handle"with<special&chars`
	payload, err := buildGetStatusPayload(testServer(), "ns1", &crh)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(payload, crh) {
		t.Fatalf("expected ClientRequestHandle to be XML-escaped, got: %s", payload)
	}
	if !strings.Contains(payload, `ClientRequestHandle="handle&#34;with&lt;special&amp;chars"`) {
		t.Fatalf("expected escaped ClientRequestHandle attribute, got: %s", payload)
	}
	if !strings.Contains(payload, "<ns1:GetStatus") || !strings.Contains(payload, "</ns1:GetStatus>") {
		t.Fatalf("expected ns1:GetStatus element, got: %s", payload)
	}
}

func TestBuildReadPayloadEscapesItemNameAndOmitsEmptyPath(t *testing.T) {
	crh := "crh1"
	handles := []string{"h0"}
	items := []TItem{{ItemName: `My/Item&<Name>`}}
	payload, err := buildReadPayload(testServer(), &crh, &handles, "ns1", items, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, `ItemName="My/Item&amp;&lt;Name&gt;"`) {
		t.Fatalf("expected escaped ItemName, got: %s", payload)
	}
	if strings.Contains(payload, "ItemPath=") {
		t.Fatalf("expected ItemPath attribute to be omitted when empty, got: %s", payload)
	}
	// ClientRequestHandle/LocaleID must end up in Options, not on <ns1:Read> itself:
	// per the specification's WSDL, <Read> carries no attributes of its own at all.
	if !strings.Contains(payload, `ClientRequestHandle="crh1"`) || !strings.Contains(payload, `LocaleID="en-US"`) {
		t.Fatalf("expected ClientRequestHandle/LocaleID in Options, got: %s", payload)
	}
	readElement := payload[strings.Index(payload, "<ns1:Read"):strings.Index(payload, "<ns1:Options")]
	if strings.Contains(readElement, "ClientRequestHandle") || strings.Contains(readElement, "LocaleID") {
		t.Fatalf("expected no attributes directly on <ns1:Read>, got: %s", readElement)
	}
}

func TestBuildReadPayloadRendersOptions(t *testing.T) {
	crh := "crh1"
	handles := []string{"h0"}
	items := []TItem{{ItemName: "Item1"}}
	options := map[string]interface{}{"ReturnItemTime": true}
	payload, err := buildReadPayload(testServer(), &crh, &handles, "ns1", items, options)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, `ReturnItemTime="true"`) {
		t.Fatalf("expected rendered Options element, got: %s", payload)
	}
	if !strings.Contains(payload, `ClientRequestHandle="crh1"`) || !strings.Contains(payload, `LocaleID="en-US"`) {
		t.Fatalf("expected ClientRequestHandle/LocaleID merged into Options, got: %s", payload)
	}
}

func TestBuildWritePayloadArrayValue(t *testing.T) {
	crh := "crh1"
	handles := []string{"h0"}
	items := []TItem{{ItemName: "Item1", Value: TValue{Value: []int{1, 2, 3}}}}
	payload, err := buildWritePayload(testServer(), "ns1", items, &crh, &handles, map[string]interface{}{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, `xsi:type="ns1:ArrayOfInt"`) {
		t.Fatalf("expected ArrayOfInt type, got: %s", payload)
	}
	if !strings.Contains(payload, "<ns1:int>1</ns1:int><ns1:int>2</ns1:int><ns1:int>3</ns1:int>") {
		t.Fatalf("expected three nested int elements, got: %s", payload)
	}
	// ClientRequestHandle/LocaleID must end up in Options, not on <ns1:Write> itself.
	if !strings.Contains(payload, `ClientRequestHandle="crh1"`) || !strings.Contains(payload, `LocaleID="en-US"`) {
		t.Fatalf("expected ClientRequestHandle/LocaleID in Options, got: %s", payload)
	}
}

func TestBuildWritePayloadDoesNotMutateCallerOptions(t *testing.T) {
	crh := "crh1"
	handles := []string{"h0"}
	items := []TItem{{ItemName: "Item1", Value: TValue{Value: 1}}}
	options := map[string]interface{}{"ReturnErrorText": true}
	if _, err := buildWritePayload(testServer(), "ns1", items, &crh, &handles, options); err != nil {
		t.Fatal(err)
	}
	if _, ok := options["ClientRequestHandle"]; ok {
		t.Fatalf("expected caller options map to remain unmodified, got: %v", options)
	}
	if len(options) != 1 {
		t.Fatalf("expected caller options map to keep its original size, got: %v", options)
	}
}

// TestBuildWritePayloadNilValueReturnsErrorNotPanic pins down that an item with an
// unset (nil) Value.Value produces a clear error instead of panicking inside
// reflect/getOpcXmlDaType.
func TestBuildWritePayloadNilValueReturnsErrorNotPanic(t *testing.T) {
	crh := "crh1"
	handles := []string{"h0"}
	items := []TItem{{ItemName: "Item1"}} // Value.Value left nil
	if _, err := buildWritePayload(testServer(), "ns1", items, &crh, &handles, map[string]interface{}{}); err == nil {
		t.Fatal("expected an error for an item with an unset Value.Value")
	}
}

// TestWriteSendsItemPath pins down that Write addresses an item by its ItemPath as well:
// without it, the ItemName alone could name a different item. An empty ItemPath is
// omitted, as in Read.
func TestWriteSendsItemPath(t *testing.T) {
	body := writeRequestBody(t, []TItem{
		{ItemName: "Setpoint", ItemPath: "Plant<1>/", Value: TValue{Value: 1}},
		{ItemName: "Plant/Mode", Value: TValue{Value: 2}},
	})
	if !strings.Contains(body, `<ns1:Items ItemName="Setpoint" ItemPath="Plant&lt;1&gt;/" `) {
		t.Errorf("expected the first item's ItemPath to be sent, got: %s", body)
	}
	if strings.Count(body, "ItemPath=") != 1 {
		t.Errorf("expected the second item's empty ItemPath to be omitted, got: %s", body)
	}
}

// TestWriteDoesNotModifyItems pins down that Write leaves the caller's items alone. A
// type written back into them would be taken for an explicitly set one by the next Write
// and no longer describe a value changed in between.
func TestWriteDoesNotModifyItems(t *testing.T) {
	items := []TItem{
		{ItemName: "Inferred", Value: TValue{Value: 1}},
		{ItemName: "Explicit", Value: TValue{Type: "short", Value: 1}},
	}
	before := append([]TItem(nil), items...)
	body := writeRequestBody(t, items)
	if !strings.Contains(body, `<ns1:Value xsi:type="xsd:int">1<`) || !strings.Contains(body, `<ns1:Value xsi:type="xsd:short">1<`) {
		t.Errorf("expected an inferred int and an explicit short, got: %s", body)
	}
	if !reflect.DeepEqual(items, before) {
		t.Errorf("expected the items to stay unmodified, got %+v", items)
	}

	items[0].Value.Value = 2.5
	items[1].Value.Value = 2
	body = writeRequestBody(t, items)
	if !strings.Contains(body, `<ns1:Value xsi:type="xsd:double">2.5<`) {
		t.Errorf("expected the reused item to be sent as double, got: %s", body)
	}
	if !strings.Contains(body, `<ns1:Value xsi:type="xsd:short">2<`) {
		t.Errorf("expected the explicit type to be kept, got: %s", body)
	}
}

// TestBuildReadPayloadMismatchedHandlesReturnsErrorNotPanic pins down that a
// ClientItemHandles slice shorter than items produces a clear error instead of an
// index-out-of-range panic.
func TestBuildReadPayloadMismatchedHandlesReturnsErrorNotPanic(t *testing.T) {
	crh := "crh1"
	handles := []string{"h0"}                                  // only 1 handle
	items := []TItem{{ItemName: "Item1"}, {ItemName: "Item2"}} // 2 items
	if _, err := buildReadPayload(testServer(), &crh, &handles, "ns1", items, nil); err == nil {
		t.Fatal("expected an error for mismatched ClientItemHandles/items lengths")
	}
}

// TestBuildSubscribePayloadPreservesDeadBandFraction pins down that a fractional
// DeadBand is rendered with its fractional digits intact, rather than being
// truncated to a whole number (the previous "%.0f" formatting turned 2.5 into "2").
func TestBuildSubscribePayloadPreservesDeadBandFraction(t *testing.T) {
	crh := "crh1"
	handles := []string{"h0"}
	items := []TItem{{ItemName: "Item1", DeadBand: 2.5}}
	payload, err := buildSubscribePayload("ns1", items, &crh, &handles, false, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, `Deadband="2.5"`) {
		t.Fatalf("expected Deadband=\"2.5\" to survive formatting, got: %s", payload)
	}
}

// TestBuildSubscribePayloadRendersClientRequestHandleInOptions pins down that
// ClientRequestHandle ends up in Options, not on <ns1:Subscribe> itself: per the
// specification's WSDL, <Subscribe>'s own attributes are only ReturnValuesOnReply and
// SubscriptionPingRate.
func TestBuildSubscribePayloadRendersClientRequestHandleInOptions(t *testing.T) {
	crh := "crh1"
	handles := []string{"h0"}
	items := []TItem{{ItemName: "Item1"}}
	payload, err := buildSubscribePayload("ns1", items, &crh, &handles, false, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, `<ns1:Options ClientRequestHandle="crh1">`) {
		t.Fatalf("expected ClientRequestHandle in Options, got: %s", payload)
	}
	subscribeElement := payload[strings.Index(payload, "<ns1:Subscribe"):strings.Index(payload, "<ns1:Options")]
	if strings.Contains(subscribeElement, "ClientRequestHandle") {
		t.Fatalf("expected no ClientRequestHandle attribute directly on <ns1:Subscribe>, got: %s", subscribeElement)
	}
}

// TestValueUnmarshalXMLIsAttributeOrderIndependent pins down that xsi:type is found
// by name rather than assumed to be the first attribute, so a perfectly valid
// document with another attribute preceding it still decodes correctly.
func TestValueUnmarshalXMLIsAttributeOrderIndependent(t *testing.T) {
	doc := `<Root xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:ns1="urn:x">` +
		`<Value id="1" xsi:type="ns1:int">42</Value></Root>`
	var w struct {
		V TValue `xml:"Value"`
	}
	if err := xml.Unmarshal([]byte(doc), &w); err != nil {
		t.Fatalf("expected decoding to succeed despite a preceding attribute, got: %v", err)
	}
	if w.V.Value != 42 || w.V.Type != "int" {
		t.Fatalf("expected Value=42 Type=int, got Value=%v Type=%s", w.V.Value, w.V.Type)
	}
}

func TestBuildSubscriptionCancelPayloadUsesNamespacePrefix(t *testing.T) {
	crh := "crh1"
	payload, err := buildSubscriptionCancelPayload("sub123", "ns1", &crh)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, "<ns1:SubscriptionCancel ") || !strings.Contains(payload, "</ns1:SubscriptionCancel>") {
		t.Fatalf("expected ns1:SubscriptionCancel element, got: %s", payload)
	}
}

// TestBuildWritePayloadTypeQNames pins down that scalar values are typed with the
// XML Schema prefix (xsd:int) and only arrays with the OPC XML-DA namespace
// (ns1:ArrayOfInt): the OPC XML-DA schema defines no scalar types of its own.
func TestBuildWritePayloadTypeQNames(t *testing.T) {
	cases := []struct {
		value interface{}
		want  string
	}{
		{42, `xsi:type="xsd:int"`},
		{"text", `xsi:type="xsd:string"`},
		{true, `xsi:type="xsd:boolean"`},
		{2.5, `xsi:type="xsd:double"`},
		{time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC), `xsi:type="xsd:dateTime"`},
		{[]byte{1}, `xsi:type="xsd:base64Binary"`},
		{[]int{1}, `xsi:type="ns1:ArrayOfInt"`},
		{[]string{"a"}, `xsi:type="ns1:ArrayOfString"`},
	}
	for _, tc := range cases {
		crh, handles := "crh1", []string{"h0"}
		payload, err := buildWritePayload(testServer(), "ns1", []TItem{{ItemName: "Item1", Value: TValue{Value: tc.value}}},
			&crh, &handles, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(payload, tc.want) {
			t.Errorf("%T: expected %s, got: %s", tc.value, tc.want, payload)
		}
	}
}

// TestBuildWritePayloadLexicalForms pins down the XML Schema lexical form of values
// whose Go formatting differs from it.
func TestBuildWritePayloadLexicalForms(t *testing.T) {
	cases := []struct {
		value interface{}
		want  string
	}{
		{time.Date(2026, 9, 25, 15, 38, 6, 500000000, time.UTC), `>2026-09-25T15:38:06.5Z<`},
		{math.Inf(1), `>INF<`},
		{math.Inf(-1), `>-INF<`},
		{float32(math.Inf(1)), `>INF<`},
		{math.NaN(), `>NaN<`},
		{[]byte{1, 2, 3}, `>AQID<`},
		{[]float64{math.Inf(1), 1.5}, `<ns1:double>INF</ns1:double><ns1:double>1.5</ns1:double>`},
		{[]time.Time{time.Date(2026, 9, 25, 15, 38, 6, 0, time.UTC)}, `<ns1:dateTime>2026-09-25T15:38:06Z</ns1:dateTime>`},
	}
	for _, tc := range cases {
		crh, handles := "crh1", []string{"h0"}
		payload, err := buildWritePayload(testServer(), "ns1", []TItem{{ItemName: "Item1", Value: TValue{Value: tc.value}}},
			&crh, &handles, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(payload, tc.want) {
			t.Errorf("%#v: expected %s in: %s", tc.value, tc.want, payload)
		}
	}
}

// TestWriteDecimalIsFixedPoint pins down that a decimal is written without an exponent:
// unlike float and double, xsd:decimal has none.
func TestWriteDecimalIsFixedPoint(t *testing.T) {
	cases := []struct {
		value interface{}
		want  string
	}{
		{1e6, "1000000"},
		{1234567.25, "1234567.25"},
		{-1234567.25, "-1234567.25"},
		{0.00001, "0.00001"},
		{1e21, "1000000000000000000000"},
		{0.1, "0.1"},
		{12.0, "12"},
		{float32(0.1), "0.1"},
		{float32(16777216), "16777216"},
	}
	for _, tc := range cases {
		element, decoded := writeAndDecode(t, TValue{Type: "decimal", Value: tc.value})
		if want := `<ns1:Value xsi:type="xsd:decimal">` + tc.want + `</ns1:Value>`; element != want {
			t.Errorf("%T(%v): expected %s, got %s", tc.value, tc.value, want, element)
		}
		if f, ok := tc.value.(float64); ok && decoded.Value != f {
			t.Errorf("expected %v after the round trip, got %#v", f, decoded.Value)
		}
	}

	element, decoded := writeAndDecode(t, TValue{Type: "ArrayOfDecimal", Value: []float64{1e6, 0.00001}})
	if want := `<ns1:decimal>1000000</ns1:decimal><ns1:decimal>0.00001</ns1:decimal>`; !strings.Contains(element, want) {
		t.Errorf("expected %s, got %s", want, element)
	}
	if !reflect.DeepEqual(decoded.Value, []interface{}{1e6, 0.00001}) {
		t.Errorf("expected the same array after the round trip, got %#v", decoded.Value)
	}

	if element, _ := writeAndDecode(t, TValue{Type: "double", Value: 1e6}); !strings.Contains(element, `>1e+06<`) {
		t.Errorf("expected a double to keep its exponent, got %s", element)
	}
}

// TestWriteDecimalFromOtherGoTypes pins down that Go values other than float32 and float64
// are sent as decimal in their own text form if that is a decimal literal, and that nothing
// else is sent as one (p. 23, section 2.7.1). A named float type or a *big.Float is not
// converted to fixed-point notation: it is an error as soon as its text has an exponent.
func TestWriteDecimalFromOtherGoTypes(t *testing.T) {
	type level float64
	type ratio float32
	for _, tc := range []struct {
		value interface{}
		want  string
	}{
		{level(12.5), "12.5"},
		{big.NewInt(-123), "-123"},
		{-7, "-7"},
		{"12.50", "12.50"},
		{"+3", "+3"},
	} {
		element, _ := writeAndDecode(t, TValue{Type: "decimal", Value: tc.value})
		if want := `<ns1:Value xsi:type="xsd:decimal">` + tc.want + `</ns1:Value>`; element != want {
			t.Errorf("%T(%v): expected %s, got %s", tc.value, tc.value, want, element)
		}
	}

	for _, value := range []TValue{
		{Type: "decimal", Value: level(1e6)},
		{Type: "decimal", Value: level(math.Inf(1))},
		{Type: "decimal", Value: ratio(math.NaN())},
		{Type: "decimal", Value: big.NewFloat(1e6)},
		{Type: "decimal", Value: new(big.Float).SetInf(false)},
		{Type: "decimal", Value: big.NewRat(1, 4)},
		{Type: "decimal", Value: "1e6"},
		{Type: "decimal", Value: "12,5"},
		{Type: "decimal", Value: ""},
		{Type: "decimal", Value: true},
		{Type: "ArrayOfDecimal", Value: []string{"1", "1e6"}},
		{Type: "ArrayOfDecimal", Value: []interface{}{1.5, "INF"}},
	} {
		requests := 0
		s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			requests++
			_, _ = w.Write([]byte(soapEnvelope(`<WriteResponse/>`)))
		})
		crh, cih := "", []string(nil)
		_, err := s.Write(context.Background(), []TItem{{ItemName: "Item1", Value: value}}, &crh, &cih, "ns1", nil)
		ts.Close()
		if err == nil || !strings.Contains(err.Error(), "decimal") {
			t.Errorf("%T(%v): expected an error naming decimal, got %v", value.Value, value.Value, err)
		}
		if requests != 0 {
			t.Errorf("%T(%v): expected nothing to be sent", value.Value, value.Value)
		}
	}
}

// TestWriteDecimalLexicalForms pins down that every form of an XML Schema decimal
// (p. 23, section 2.7.1) is sent as given: digits may be missing before or after the
// point, and surrounding whitespace is collapsed by the receiver.
func TestWriteDecimalLexicalForms(t *testing.T) {
	for _, text := range []string{".5", "5.", "+.5", "-5.", " 12.50 ", "\t12.50\n", "\r\n .5 \t"} {
		for _, value := range []TValue{
			{Type: "decimal", Value: text},
			{Type: "ArrayOfDecimal", Value: []string{text}},
			{Type: "ArrayOfDecimal", Value: []interface{}{text}},
		} {
			var sent struct {
				Value struct {
					Text     string   `xml:",chardata"`
					Elements []string `xml:"decimal"`
				} `xml:"Body>Write>ItemList>Items>Value"`
			}
			s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				if err := xml.NewDecoder(r.Body).Decode(&sent); err != nil {
					t.Errorf("decoding the request: %v", err)
				}
				_, _ = w.Write([]byte(soapEnvelope(`<WriteResponse/>`)))
			})
			crh, cih := "", []string(nil)
			_, err := s.Write(context.Background(), []TItem{{ItemName: "Item1", Value: value}}, &crh, &cih, "ns1", nil)
			ts.Close()
			if err != nil {
				t.Errorf("%s %q: %v", value.Type, text, err)
				continue
			}
			got := sent.Value.Text
			if value.Type == "ArrayOfDecimal" {
				got = strings.Join(sent.Value.Elements, "|")
			}
			if got != text {
				t.Errorf("%s: expected %q to be sent, got %q", value.Type, text, got)
			}
		}
	}
}

// TestWriteWholeFloatAsInteger pins down that a whole float forced to an integer type is
// written without an exponent, which the XML Schema integer types don't have (p. 23,
// section 2.7.1). For other floats see TestWriteNumbersThatDoNotFitTheirType.
func TestWriteWholeFloatAsInteger(t *testing.T) {
	for _, typ := range []string{"int", "long", "unsignedInt", "unsignedLong"} {
		element := writtenValue(t, TValue{Type: typ, Value: 1e6})
		if want := `<ns1:Value xsi:type="xsd:` + typ + `">1000000</ns1:Value>`; element != want {
			t.Errorf("expected %s, got %s", want, element)
		}
	}
	// 1e6 is out of range for the 8- and 16-bit types.
	for _, typ := range []string{"byte", "short", "unsignedByte", "unsignedShort"} {
		element := writtenValue(t, TValue{Type: typ, Value: 1e2})
		if want := `<ns1:Value xsi:type="xsd:` + typ + `">100</ns1:Value>`; element != want {
			t.Errorf("expected %s, got %s", want, element)
		}
	}
	for _, tc := range []struct {
		value TValue
		want  string
	}{
		{TValue{Type: "int", Value: 1e6}, `>1000000<`},
		{TValue{Type: "int", Value: float32(-2e6)}, `>-2000000<`},
		{TValue{Type: "long", Value: 1e18}, `>1000000000000000000<`},
		{TValue{Type: "ArrayOfInt", Value: []float64{1e6, -3}}, `<ns1:int>1000000</ns1:int><ns1:int>-3</ns1:int>`},
		{TValue{Type: "ArrayOfUnsignedLong", Value: []interface{}{float32(1e7)}}, `<ns1:unsignedLong>10000000</ns1:unsignedLong>`},
	} {
		if element := writtenValue(t, tc.value); !strings.Contains(element, tc.want) {
			t.Errorf("%T(%v) as %s: expected %s, got %s", tc.value.Value, tc.value.Value, tc.value.Type, tc.want, element)
		}
	}
}

// formattedStruct and errorStruct have a text form of their own, but no String method.
type formattedStruct struct{ level int }

func (f formattedStruct) Format(state fmt.State, _ rune) { fmt.Fprintf(state, "level %d", f.level) }

type errorStruct struct{ number int }

func (e errorStruct) Error() string { return fmt.Sprintf("alarm %d", e.number) }

// TestWriteForcedTypeAcceptsOtherGoTypes pins down that Write only rejects values which
// can't be rendered as the declared type at all. It doesn't check that the Go type matches
// the type: callers rely on that to force one.
func TestWriteForcedTypeAcceptsOtherGoTypes(t *testing.T) {
	type mode int
	cases := []struct {
		value TValue
		want  string
	}{
		{TValue{Type: "double", Value: 5}, `xsi:type="xsd:double">5<`},
		{TValue{Type: "int", Value: "42"}, `xsi:type="xsd:int">42<`},
		{TValue{Type: "int", Value: mode(3)}, `xsi:type="xsd:int">3<`},
		{TValue{Type: "duration", Value: "P1DT2H"}, `xsi:type="xsd:duration">P1DT2H<`},
		{TValue{Type: "base64Binary", Value: []byte{1, 2, 3}}, `xsi:type="xsd:base64Binary">AQID<`},
		{TValue{Type: "ArrayOfInt", Value: [2]int{1, 2}}, `xsi:type="ns1:ArrayOfInt"><ns1:int>1</ns1:int><ns1:int>2</ns1:int><`},
		{TValue{Type: "ArrayOfByte", Value: []byte{1}}, `xsi:type="ns1:ArrayOfByte"><ns1:byte>1</ns1:byte><`},
		// Pointers and structs that define their own text form are written in it.
		{TValue{Type: "decimal", Value: big.NewInt(123)}, `xsi:type="xsd:decimal">123<`},
		{TValue{Type: "string", Value: &url.URL{Scheme: "http", Host: "example.invalid"}}, `xsi:type="xsd:string">http://example.invalid<`},
		// So are those with a Format or an Error method only, which fmt prefers as well.
		{TValue{Type: "string", Value: formattedStruct{7}}, `xsi:type="xsd:string">level 7<`},
		{TValue{Type: "string", Value: errorStruct{7}}, `xsi:type="xsd:string">alarm 7<`},
	}
	for _, tc := range cases {
		if element, _ := writeAndDecode(t, tc.value); !strings.Contains(element, tc.want) {
			t.Errorf("%T as %s: expected %s, got %s", tc.value.Value, tc.value.Type, tc.want, element)
		}
	}
}

// TestBuildBrowsePayloadOmitsEmptyBrowseFilter pins down that an unset BrowseFilter is
// left out rather than sent as BrowseFilter="": the attribute is an enumeration
// (all/branch/item, default all) and a Java/Axis server rejected every Browse with
// HTTP 500 over the empty value.
func TestBuildBrowsePayloadOmitsEmptyBrowseFilter(t *testing.T) {
	crh := "crh1"
	payload, err := buildBrowsePayload(testServer(), &crh, "", "ns1", TBrowseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(payload, "BrowseFilter") {
		t.Fatalf("expected no BrowseFilter attribute when unset, got: %s", payload)
	}
	payload, err = buildBrowsePayload(testServer(), &crh, "", "ns1", TBrowseOptions{BrowseFilter: "item"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, `BrowseFilter="item"`) {
		t.Fatalf("expected BrowseFilter=\"item\", got: %s", payload)
	}
}

// TestBrowseRejectsAnUnknownBrowseFilter pins down that only the values of the enumeration
// browseFilter (p. 92/93, WSDL), which are case-sensitive, are sent.
func TestBrowseRejectsAnUnknownBrowseFilter(t *testing.T) {
	crh := "crh1"
	for _, filter := range []string{"Branch", "ALL", "items", " item", " ", "all,item"} {
		_, err := buildBrowsePayload(testServer(), &crh, "", "ns1", TBrowseOptions{BrowseFilter: filter})
		if err == nil || !strings.Contains(err.Error(), "BrowseFilter "+strconv.Quote(filter)) {
			t.Errorf("%q: expected an error naming the BrowseFilter, got %v", filter, err)
		}
	}
	for _, filter := range []string{"all", "branch", "item"} {
		payload, err := buildBrowsePayload(testServer(), &crh, "", "ns1", TBrowseOptions{BrowseFilter: filter})
		if err != nil || !strings.Contains(payload, `BrowseFilter="`+filter+`"`) {
			t.Errorf("%q: expected it to be sent, got %v, %s", filter, err, payload)
		}
	}
}

// TestBrowseChecksTheRangeOfMaxElementsReturned pins down that MaxElementsReturned, an
// xs:int (p. 92, WSDL), is limited to 0, which means no limit (p. 70, section 3.8.1), to
// math.MaxInt32.
func TestBrowseChecksTheRangeOfMaxElementsReturned(t *testing.T) {
	crh := "crh1"
	payload, err := buildBrowsePayload(testServer(), &crh, "", "ns1", TBrowseOptions{MaxElementsReturned: math.MaxInt32})
	if err != nil || !strings.Contains(payload, `MaxElementsReturned="2147483647"`) {
		t.Errorf("expected math.MaxInt32 to be sent, got %v, %s", err, payload)
	}
	payload, err = buildBrowsePayload(testServer(), &crh, "", "ns1", TBrowseOptions{MaxElementsReturned: 0})
	if err != nil || !strings.Contains(payload, `MaxElementsReturned="0"`) {
		t.Errorf("expected 0 to be sent, got %v, %s", err, payload)
	}
	for _, negative := range []int{-1, math.MinInt32} {
		_, err = buildBrowsePayload(testServer(), &crh, "", "ns1", TBrowseOptions{MaxElementsReturned: negative})
		if err == nil || !strings.Contains(err.Error(), "MaxElementsReturned "+strconv.Itoa(negative)) {
			t.Errorf("%d: expected an error naming MaxElementsReturned, got %v", negative, err)
		}
	}
	if strconv.IntSize == 32 {
		t.Skip("an int can't exceed math.MaxInt32")
	}
	above := int64(math.MaxInt32) + 1 // no constant, which wouldn't compile for 32-bit
	_, err = buildBrowsePayload(testServer(), &crh, "", "ns1", TBrowseOptions{MaxElementsReturned: int(above)})
	if err == nil || !strings.Contains(err.Error(), "MaxElementsReturned 2147483648") {
		t.Errorf("expected an error naming MaxElementsReturned, got %v", err)
	}
}

// TestBuildSubscribePayloadQualifiesItemListType pins down that the ItemList's xsi:type
// is a QName in the OPC XML-DA namespace: the envelope declares no default namespace, so
// an unprefixed name would be in no namespace and name no type (p. 90, WSDL).
func TestBuildSubscribePayloadQualifiesItemListType(t *testing.T) {
	crh := "crh1"
	handles := []string{"h0"}
	items := []TItem{{ItemName: "Item1"}}
	payload, err := buildSubscribePayload("ns1", items, &crh, &handles, false, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, `<ns1:ItemList xsi:type="ns1:SubscribeRequestItemList" `) {
		t.Fatalf("expected a qualified xsi:type on the ItemList, got: %s", payload)
	}
}

// TestGetPropertiesPropertyNamesAreInTheOPCNamespace resolves the QName in each
// <PropertyNames> element the way an XML processor does. An unprefixed name has to name
// the standard property, which needs the OPC XML-DA namespace as default namespace in
// scope (p. 76/77, section 3.9.1; p. 24: QNames are only equal with equal namespaces).
func TestGetPropertiesPropertyNamesAreInTheOPCNamespace(t *testing.T) {
	var body []byte
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(soapEnvelope(`<GetPropertiesResponse/>`)))
	})
	defer ts.Close()
	crh := ""
	options := TPropertyOptions{PropertyNames: []string{"accessRights", "ns1:euType"}}
	if _, err := s.GetProperties(context.Background(), []TItem{{ItemName: "Item1"}}, options, &crh, "ns1"); err != nil {
		t.Fatal(err)
	}

	const opc = "http://opcfoundation.org/webservices/XMLDA/1.0/"
	want := []xml.Name{{Space: opc, Local: "accessRights"}, {Space: opc, Local: "euType"}}
	if got := resolvePropertyNames(t, body); !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %v, got %v in: %s", want, got, body)
	}
}

// resolvePropertyNames returns the QName in every <PropertyNames> element of body,
// resolved against the namespace declarations in scope there.
func resolvePropertyNames(t *testing.T, body []byte) []xml.Name {
	t.Helper()
	var names []xml.Name
	// The innermost scope is last; the key "" is the default namespace.
	scopes := []map[string]string{{}}
	decoder := xml.NewDecoder(strings.NewReader(string(body)))
	inName, text := false, ""
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		switch token := token.(type) {
		case xml.StartElement:
			scope := map[string]string{}
			for prefix, space := range scopes[len(scopes)-1] {
				scope[prefix] = space
			}
			for _, attr := range token.Attr {
				if attr.Name.Space == "xmlns" {
					scope[attr.Name.Local] = attr.Value
				} else if attr.Name.Space == "" && attr.Name.Local == "xmlns" {
					scope[""] = attr.Value
				}
			}
			scopes = append(scopes, scope)
			inName, text = token.Name.Local == "PropertyNames", ""
		case xml.CharData:
			text += string(token)
		case xml.EndElement:
			if inName {
				prefix, local, found := strings.Cut(strings.TrimSpace(text), ":")
				if !found {
					prefix, local = "", prefix
				}
				names = append(names, xml.Name{Space: scopes[len(scopes)-1][prefix], Local: local})
				inName = false
			}
			scopes = scopes[:len(scopes)-1]
		}
	}
}

// requestOptions returns the attributes of the <Options> element of a request.
func requestOptions(t *testing.T, body []byte) map[string]string {
	t.Helper()
	decoder := xml.NewDecoder(strings.NewReader(string(body)))
	for {
		token, err := decoder.Token()
		if err != nil {
			t.Fatalf("no <Options> element (%v) in: %s", err, body)
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "Options" {
			attrs := map[string]string{}
			for _, attr := range start.Attr {
				attrs[attr.Name.Local] = attr.Value
			}
			return attrs
		}
	}
}

// TestEveryMethodRejectsANilServer pins down that a nil *Server is an error, not a panic, for
// every method, although most of them read its LocaleID to build the request.
func TestEveryMethodRejectsANilServer(t *testing.T) {
	var s *Server
	ctx, items := context.Background(), []TItem{{ItemName: "Plant/A", Value: TValue{Value: 1}}}
	for name, call := range map[string]func(crh *string, cih *[]string) error{
		"GetStatus": func(crh *string, _ *[]string) error { _, err := s.GetStatus(ctx, crh, ""); return err },
		"Read":      func(crh *string, cih *[]string) error { _, err := s.Read(ctx, items, crh, cih, "", nil); return err },
		"Browse": func(crh *string, _ *[]string) error {
			_, err := s.Browse(ctx, "", crh, "", TBrowseOptions{})
			return err
		},
		"Write": func(crh *string, cih *[]string) error { _, err := s.Write(ctx, items, crh, cih, "", nil); return err },
		"Subscribe": func(crh *string, cih *[]string) error {
			_, err := s.Subscribe(ctx, items, crh, cih, "", false, 0, nil)
			return err
		},
		"SubscriptionPolledRefresh": func(crh *string, _ *[]string) error {
			_, err := s.SubscriptionPolledRefresh(ctx, "sub1", 0, "", crh, nil, TServerTime{UseClientTime: true})
			return err
		},
		"SubscriptionCancel": func(crh *string, _ *[]string) error {
			_, err := s.SubscriptionCancel(ctx, "sub1", "", crh)
			return err
		},
		"GetProperties": func(crh *string, _ *[]string) error {
			_, err := s.GetProperties(ctx, items, TPropertyOptions{}, crh, "")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("panic: %v", r)
				}
			}()
			err := call(new(string), new([]string))
			if err == nil || err.Error() != "gopcxmlda: Server must not be nil" {
				t.Errorf("expected the error for a nil Server, got %v", err)
			}
		})
	}
}

// TestTimeOptionIsSentAsUTCDateTime pins down the form of a time.Time option such as
// RequestDeadline: an xsd:dateTime, in UTC (p. 34, section 3.1.6).
func TestTimeOptionIsSentAsUTCDateTime(t *testing.T) {
	cet := time.FixedZone("CET", 3600)
	cases := map[string]struct {
		value time.Time
		want  string
	}{
		"UTC":                  {time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "2026-01-02T03:04:05Z"},
		"offset":               {time.Date(2026, 1, 2, 4, 4, 5, 0, cet), "2026-01-02T03:04:05Z"},
		"fraction of a second": {time.Date(2026, 1, 2, 3, 4, 5, 250_000_000, time.UTC), "2026-01-02T03:04:05.25Z"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			crh, cih := "crh1", []string{"h0"}
			payload, err := buildReadPayload(testServer(), &crh, &cih, "ns1", []TItem{{ItemName: "Item1"}},
				map[string]interface{}{"RequestDeadline": tc.value})
			if err != nil {
				t.Fatal(err)
			}
			if got := requestOptions(t, []byte(payload))["RequestDeadline"]; got != tc.want {
				t.Errorf("expected RequestDeadline %q, got %q", tc.want, got)
			}
		})
	}
}

// TestTimePointerOptionIsSentLikeTheTime pins down that a *time.Time is written like the
// time.Time it points to (p. 34, section 3.1.6: RequestDeadline is an s:dateTime), by every
// method with options, and is not modified.
func TestTimePointerOptionIsSentLikeTheTime(t *testing.T) {
	items := []TItem{{ItemName: "Item1", Value: TValue{Value: 1}}}
	for name, build := range map[string]func(options map[string]interface{}) (string, error){
		"Read": func(options map[string]interface{}) (string, error) {
			return buildReadPayload(testServer(), new(string), &[]string{"h0"}, "ns1", items, options)
		},
		"Write": func(options map[string]interface{}) (string, error) {
			return buildWritePayload(testServer(), "ns1", items, new(string), &[]string{"h0"}, options)
		},
		"Subscribe": func(options map[string]interface{}) (string, error) {
			return buildSubscribePayload("ns1", items, new(string), &[]string{"h0"}, false, 0, options)
		},
		"SubscriptionPolledRefresh": func(options map[string]interface{}) (string, error) {
			return buildSubscriptionPolledRefreshPayload("sub1", "ns1", new(string), 0, options, TServerTime{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			original := time.Date(2030, 1, 2, 3, 4, 5, 250_000_000, time.FixedZone("X", 3600))
			deadline := original
			payload, err := build(map[string]interface{}{"RequestDeadline": &deadline})
			if err != nil {
				t.Fatal(err)
			}
			if got, want := requestOptions(t, []byte(payload))["RequestDeadline"], "2030-01-02T02:04:05.25Z"; got != want {
				t.Errorf("expected RequestDeadline %q, got %q", want, got)
			}
			if deadline != original {
				t.Errorf("the caller's time was changed to %v", deadline)
			}

			deadline = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
			_, err = build(map[string]interface{}{"RequestDeadline": &deadline})
			if err == nil || !strings.Contains(err.Error(), "RequestDeadline") || !strings.Contains(err.Error(), "year") {
				t.Errorf("year 10000: expected an error naming the option and the year, got %v", err)
			}
		})
	}
}

// TestSubscribeRangeErrorsNameTheirSource pins down that a value outside its range is
// reported with the item or parameter it came from.
func TestSubscribeRangeErrorsNameTheirSource(t *testing.T) {
	cases := map[string]struct {
		item     TItem
		pingRate uint
		want     []string
	}{
		"ping rate": {TItem{ItemName: "Plant/Power"}, math.MaxInt32 + 1, []string{"SubscriptionPingRate"}},
		"sampling rate": {TItem{ItemName: "Plant/Power", RequestedSamplingRate: math.MaxInt32 + 1}, 0,
			[]string{"RequestedSamplingRate", `"Plant/Power"`}},
		"deadband": {TItem{ItemName: "Plant/Power", DeadBand: 100.5}, 0, []string{"DeadBand", `"Plant/Power"`}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			crh, cih := "crh1", []string{"h0"}
			_, err := buildSubscribePayload("ns1", []TItem{tc.item}, &crh, &cih, false, tc.pingRate, nil)
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("expected %q in: %v", want, err)
				}
			}
		})
	}
}

// TestSubscribeAcceptsTheRangeLimits pins down that the limits themselves are valid.
func TestSubscribeAcceptsTheRangeLimits(t *testing.T) {
	crh, cih := "crh1", []string{"h0", "h1"}
	items := []TItem{
		{ItemName: "Item1", DeadBand: 100, RequestedSamplingRate: math.MaxInt32},
		{ItemName: "Item2"},
	}
	payload, err := buildSubscribePayload("ns1", items, &crh, &cih, false, math.MaxInt32, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`SubscriptionPingRate="2147483647"`, `RequestedSamplingRate="2147483647"`,
		`Deadband="100"`, `Deadband="0"`} {
		if !strings.Contains(payload, want) {
			t.Errorf("expected %s in: %s", want, payload)
		}
	}
}

// localeIDs returns the value of every LocaleID attribute of a request, wherever it is.
func localeIDs(t *testing.T, body []byte) []string {
	t.Helper()
	decoder := xml.NewDecoder(strings.NewReader(string(body)))
	var ids []string
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return ids
		}
		if err != nil {
			t.Fatalf("%v in: %s", err, body)
		}
		if start, ok := token.(xml.StartElement); ok {
			for _, attr := range start.Attr {
				if attr.Name.Local == "LocaleID" {
					ids = append(ids, attr.Value)
				}
			}
		}
	}
}

// TestRequestsSendALocaleIDOnlyIfOneIsSet pins down the LocaleID of every operation that
// has one. A client that wants the server's default locale must not send any value, and an
// empty string asks for the invariant locale instead (p. 11, section 2.4). A "LocaleID"
// option of the caller takes precedence over Server.LocaleID.
func TestRequestsSendALocaleIDOnlyIfOneIsSet(t *testing.T) {
	var body []byte
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		action := strings.Trim(r.Header.Get("SOAPAction"), `"`)
		operation := action[strings.LastIndex(action, "/")+1:]
		_, _ = w.Write([]byte(soapEnvelope("<" + operation + "Response/>")))
	})
	defer ts.Close()
	ctx := context.Background()
	items := []TItem{{ItemName: "Item1", Value: TValue{Value: 1}}}

	type call func(options map[string]interface{}) error
	withoutOptions := map[string]call{
		"GetStatus": func(map[string]interface{}) error {
			crh := "crh1"
			_, err := s.GetStatus(ctx, &crh, "")
			return err
		},
		"Browse": func(map[string]interface{}) error {
			crh := "crh1"
			_, err := s.Browse(ctx, "", &crh, "", TBrowseOptions{})
			return err
		},
		"GetProperties": func(map[string]interface{}) error {
			crh := "crh1"
			_, err := s.GetProperties(ctx, items, TPropertyOptions{}, &crh, "")
			return err
		},
	}
	withOptions := map[string]call{
		"Read": func(options map[string]interface{}) error {
			crh, cih := "crh1", []string{"h0"}
			_, err := s.Read(ctx, items, &crh, &cih, "", options)
			return err
		},
		"Write": func(options map[string]interface{}) error {
			crh, cih := "crh1", []string{"h0"}
			_, err := s.Write(ctx, items, &crh, &cih, "", options)
			return err
		},
		"Subscribe": func(options map[string]interface{}) error {
			crh, cih := "crh1", []string{"h0"}
			_, err := s.Subscribe(ctx, items, &crh, &cih, "", false, 0, options)
			return err
		},
		"SubscriptionPolledRefresh": func(options map[string]interface{}) error {
			crh := "crh1"
			_, err := s.SubscriptionPolledRefresh(ctx, "sub1", 0, "", &crh, options, TServerTime{UseClientTime: true})
			return err
		},
	}

	check := func(name string, c call, localeID string, options map[string]interface{}, want []string) {
		t.Run(name, func(t *testing.T) {
			s.LocaleID = localeID
			var before map[string]interface{}
			if options != nil {
				before = mergeOptions(options, nil)
			}
			if err := c(options); err != nil {
				t.Fatal(err)
			}
			if got := localeIDs(t, body); !reflect.DeepEqual(got, want) {
				t.Errorf("expected LocaleIDs %q, got %q in: %s", want, got, body)
			}
			if !reflect.DeepEqual(options, before) {
				t.Errorf("the caller's options were modified: %v", options)
			}
		})
	}
	for method, c := range withoutOptions {
		check(method+" no locale", c, "", nil, nil)
		check(method+" server locale", c, "de-DE", nil, []string{"de-DE"})
	}
	for method, c := range withOptions {
		check(method+" no locale", c, "", nil, nil)
		check(method+" other option only", c, "", map[string]interface{}{"ReturnItemTime": true}, nil)
		check(method+" server locale", c, "de-DE", nil, []string{"de-DE"})
		check(method+" server locale and other option", c, "de-DE",
			map[string]interface{}{"ReturnItemTime": true}, []string{"de-DE"})
		check(method+" caller's locale only", c, "", map[string]interface{}{"LocaleID": "fr-FR"}, []string{"fr-FR"})
		check(method+" caller's locale wins", c, "de-DE", map[string]interface{}{"LocaleID": "fr-FR"}, []string{"fr-FR"})
		// The invariant locale, asked for explicitly.
		check(method+" caller's empty locale", c, "de-DE", map[string]interface{}{"LocaleID": ""}, []string{""})
	}
}

// TestPolledRefreshSendsHoldTimeOnlyIfATimeIsGiven pins down that without a server time,
// and without UseClientTime, no HoldTime is sent: the attribute is optional (p. 62,
// section 3.6.1), and there is no time to compute it from. The rest of the request is the
// same either way.
func TestPolledRefreshSendsHoldTimeOnlyIfATimeIsGiven(t *testing.T) {
	var body []byte
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(soapEnvelope(`<SubscriptionPolledRefreshResponse/>`)))
	})
	defer ts.Close()
	// request sends a refresh and returns the SubscriptionPolledRefresh element.
	request := func(t *testing.T, holdOffset uint, serverTime TServerTime) string {
		t.Helper()
		crh := "crh1"
		if _, err := s.SubscriptionPolledRefresh(context.Background(), "sub1", holdOffset, "", &crh, nil, serverTime); err != nil {
			t.Fatal(err)
		}
		element := regexp.MustCompile(`<ns0:SubscriptionPolledRefresh .*</ns0:SubscriptionPolledRefresh>`).Find(body)
		return string(element)
	}
	element := func(holdTime string) string {
		return `<ns0:SubscriptionPolledRefresh ` + holdTime + `ReturnAllItems="false" WaitTime="500">` +
			`<ns0:Options ClientRequestHandle="crh1"></ns0:Options>` +
			`<ns0:ServerSubHandles>sub1</ns0:ServerSubHandles>` +
			`</ns0:SubscriptionPolledRefresh>`
	}

	serverTime := time.Date(2026, 9, 25, 12, 0, 0, 750_000_000, time.FixedZone("CET", 3600))
	for _, tc := range []struct {
		name       string
		holdOffset uint
		serverTime TServerTime
		want       string
	}{
		{"server time", 1000, TServerTime{ServerTime: serverTime}, `HoldTime="2026-09-25T12:00:01.75+01:00" `},
		{"server time without offset", 0, TServerTime{ServerTime: serverTime}, `HoldTime="2026-09-25T12:00:00.75+01:00" `},
		{"no time", 1000, TServerTime{}, ""},
		{"no time without offset", 0, TServerTime{}, ""},
		{"zero time in another zone", 1000, TServerTime{ServerTime: time.Time{}.In(time.FixedZone("CET", 3600))}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, want := request(t, tc.holdOffset, tc.serverTime), element(tc.want); got != want {
				t.Errorf("expected %s, got %s", want, got)
			}
		})
	}

	t.Run("client time", func(t *testing.T) {
		before := time.Now()
		got := request(t, 1000, TServerTime{UseClientTime: true})
		after := time.Now()
		match := regexp.MustCompile(`HoldTime="([^"]*)" `).FindStringSubmatch(got)
		if match == nil || got != element(match[0]) {
			t.Fatalf("expected a HoldTime from the client's clock, got %s", got)
		}
		if holdTime, err := time.Parse(time.RFC3339Nano, match[1]); err != nil || holdTime.Before(before.Add(time.Second)) ||
			holdTime.After(after.Add(time.Second)) {
			t.Errorf("expected a HoldTime 1s after the client time, between %v and %v, got %q (%v)",
				before.Add(time.Second), after.Add(time.Second), match[1], err)
		}
	})
}

// TestWriteRejectsIntegersOutsideThe32BitTypes pins down that nothing is sent for an
// integer that int or unsignedInt, which are 32-bit (p. 23, section 2.7.1), can't hold,
// whether the type is inferred or set by the caller.
func TestWriteRejectsIntegersOutsideThe32BitTypes(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("server contacted despite a value out of range")
	})
	defer ts.Close()

	// Variables, so that the conversions to int and uint compile on 32-bit platforms.
	tooBig, tooSmall := int64(5_000_000_000), int64(-5_000_000_000)
	type counter int64
	cases := map[string]struct {
		value TValue
		want  []string // parts of the error besides the item's name
	}{
		"int64 as int":                {TValue{Type: "int", Value: tooBig}, []string{"5000000000", "for int "}},
		"int64 below int":             {TValue{Type: "int", Value: int64(math.MinInt32) - 1}, []string{"-2147483649", "for int "}},
		"uint64 as int":               {TValue{Type: "int", Value: uint64(math.MaxInt32) + 1}, []string{"2147483648", "for int "}},
		"named int as int":            {TValue{Type: "int", Value: counter(tooBig)}, []string{"5000000000", "for int "}},
		"*big.Int as int":             {TValue{Type: "int", Value: big.NewInt(tooBig)}, []string{"5000000000", "for int "}},
		"whole float64 as int":        {TValue{Type: "int", Value: 5e9}, []string{"5000000000", "for int "}},
		"int64 as unsignedInt":        {TValue{Type: "unsignedInt", Value: tooBig}, []string{"5000000000", "for unsignedInt "}},
		"negative as unsignedInt":     {TValue{Type: "unsignedInt", Value: -1}, []string{"-1", "for unsignedInt "}},
		"[]int64 as ArrayOfInt":       {TValue{Type: "ArrayOfInt", Value: []int64{1, tooBig}}, []string{"element 1", "5000000000", "for int "}},
		"array as ArrayOfInt":         {TValue{Type: "ArrayOfInt", Value: [1]int64{tooSmall}}, []string{"element 0", "-5000000000", "for int "}},
		"negative in unsigned array":  {TValue{Type: "ArrayOfUnsignedInt", Value: []int{-1}}, []string{"element 0", "-1", "for unsignedInt "}},
		"[]uint64 as ArrayOfUnsigned": {TValue{Type: "ArrayOfUnsignedInt", Value: []uint64{uint64(math.MaxUint32) + 1}}, []string{"element 0", "4294967296", "for unsignedInt "}},
	}
	if strconv.IntSize > 32 {
		for name, tc := range map[string]struct {
			value TValue
			want  []string
		}{
			"int":            {TValue{Value: int(tooBig)}, []string{"5000000000", "for int "}},
			"negative int":   {TValue{Value: int(tooSmall)}, []string{"-5000000000", "for int "}},
			"uint":           {TValue{Value: uint(tooBig)}, []string{"5000000000", "for unsignedInt "}},
			"[]int":          {TValue{Value: []int{1, int(tooBig)}}, []string{"element 1", "5000000000", "for int "}},
			"[]uint":         {TValue{Value: []uint{uint(tooBig)}}, []string{"element 0", "5000000000", "for unsignedInt "}},
			"int in anyType": {TValue{Type: "ArrayOfAnyType", Value: []interface{}{"a", int(tooBig)}}, []string{"element 1", "for int "}},
			"uint in nested anyType": {TValue{Type: "ArrayOfAnyType", Value: []interface{}{[]interface{}{uint(tooBig)}}},
				[]string{"element 0", "for unsignedInt "}},
			"[]int in anyType": {TValue{Type: "ArrayOfAnyType", Value: []interface{}{[]int{int(tooBig)}}},
				[]string{"element 0", "for int "}},
		} {
			cases[name] = tc
		}
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			crh, cih := "", []string(nil)
			items := []TItem{{ItemName: "Plant/Small", Value: TValue{Value: 1}}, {ItemName: "Plant/Counter", Value: tc.value}}
			_, err := s.Write(context.Background(), items, &crh, &cih, "", nil)
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, part := range append(tc.want, `"Plant/Counter"`, "int64", "uint64") {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("expected %q in the error: %v", part, err)
				}
			}
		})
	}
}

// TestWriteSendsStringsForIntegerTypesAsGiven checks that the range of int is not applied
// to a string: it is the caller's own text.
func TestWriteSendsStringsForIntegerTypesAsGiven(t *testing.T) {
	for _, tc := range []struct {
		value TValue
		want  string
	}{
		{TValue{Type: "int", Value: "5000000000"}, `xsi:type="xsd:int">5000000000<`},
		{TValue{Type: "ArrayOfInt", Value: []string{"5000000000"}}, `<ns1:int>5000000000</ns1:int>`},
	} {
		if got := writtenValue(t, tc.value); !strings.Contains(got, tc.want) {
			t.Errorf("%T(%v): expected %s, got %s", tc.value.Value, tc.value.Value, tc.want, got)
		}
	}
}

// TestWriteRangeCheckGoesOnAfterAnUnknownElement checks that an array element of an
// unsupported type doesn't end the range check of the elements after it.
func TestWriteRangeCheckGoesOnAfterAnUnknownElement(t *testing.T) {
	if strconv.IntSize == 32 {
		t.Skip("an int can't be out of range for int")
	}
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("server contacted despite a value out of range")
	})
	defer ts.Close()

	type unsupported struct{}
	tooBig := int64(5_000_000_000)
	crh, cih := "", []string(nil)
	_, err := s.Write(context.Background(), []TItem{{ItemName: "Plant/Mixed", Value: TValue{
		Type: "ArrayOfAnyType", Value: []interface{}{unsupported{}, int(tooBig)}}}}, &crh, &cih, "", nil)
	if err == nil || !strings.Contains(err.Error(), "element 1") || !strings.Contains(err.Error(), "out of range for int ") {
		t.Errorf("expected element 1 to be out of range, got: %v", err)
	}
}

// TestWriteRejectsIntegersOutsideTheirType pins down the ranges of all eight integer types
// (p. 23, section 2.7.1), for a single value and for an array element.
func TestWriteRejectsIntegersOutsideTheirType(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("server contacted despite a value out of range")
	})
	defer ts.Close()

	beyondUint64 := new(big.Int).Lsh(big.NewInt(1), 64)
	belowInt64 := new(big.Int).Sub(big.NewInt(math.MinInt64), big.NewInt(1))
	cases := []struct {
		typ, arrayType string // arrayType is empty where the specification defines none
		limits         string
		values         []interface{} // one beyond each limit, and other shapes of numbers
	}{
		{"byte", "ArrayOfByte", "(-128 to 127)", []interface{}{-129, 128, uint8(128), 128.0, float32(-129), big.NewInt(128)}},
		{"unsignedByte", "", "(0 to 255)", []interface{}{-1, 256, int8(-1), 256.0}},
		{"short", "ArrayOfShort", "(-32768 to 32767)", []interface{}{-32769, 32768, uint16(32768)}},
		{"unsignedShort", "ArrayOfUnsignedShort", "(0 to 65535)", []interface{}{-1, 65536, int16(-1)}},
		{"int", "ArrayOfInt", "(-2147483648 to 2147483647)",
			[]interface{}{int64(math.MinInt32) - 1, int64(math.MaxInt32) + 1}},
		{"unsignedInt", "ArrayOfUnsignedInt", "(0 to 4294967295)",
			[]interface{}{-1, int64(math.MaxUint32) + 1}},
		{"long", "ArrayOfLong", "(-9223372036854775808 to 9223372036854775807)",
			[]interface{}{uint64(math.MaxInt64) + 1, belowInt64, float64(math.MaxInt64), 1e21}},
		{"unsignedLong", "ArrayOfUnsignedLong", "(0 to 18446744073709551615)",
			[]interface{}{-1, int64(math.MinInt64), beyondUint64, float64(math.MaxUint64)}},
	}
	for _, tc := range cases {
		for _, value := range tc.values {
			values := map[string]TValue{"scalar": {Type: tc.typ, Value: value}}
			if tc.arrayType != "" {
				values["element"] = TValue{Type: tc.arrayType, Value: []interface{}{0, value}}
			}
			for shape, written := range values {
				t.Run(fmt.Sprintf("%s %s %T(%v)", tc.typ, shape, value, value), func(t *testing.T) {
					crh, cih := "", []string(nil)
					items := []TItem{{ItemName: "Plant/Small", Value: TValue{Value: 1}}, {ItemName: "Plant/Counter", Value: written}}
					_, err := s.Write(context.Background(), items, &crh, &cih, "", nil)
					if err == nil {
						t.Fatal("expected an error")
					}
					want := []string{`"Plant/Counter"`, " is out of range for " + tc.typ + " " + tc.limits}
					if shape == "element" {
						want = append(want, "element 1")
					}
					for _, part := range want {
						if !strings.Contains(err.Error(), part) {
							t.Errorf("expected %q in the error: %v", part, err)
						}
					}
					hint := tc.typ == "int" || tc.typ == "unsignedInt"
					if got := strings.Contains(err.Error(), "pass it as int64 or uint64"); got != hint {
						t.Errorf("expected the hint to use int64 or uint64: %t, got: %v", hint, err)
					}
				})
			}
		}
	}
}

// TestWriteSendsIntegersAtTheLimitsOfTheirType pins down that the limits of every integer
// type, inferred or set, are sent as they are.
func TestWriteSendsIntegersAtTheLimitsOfTheirType(t *testing.T) {
	scalar := func(typ, text string) string { return `xsi:type="xsd:` + typ + `">` + text + `<` }
	array := func(typ, low, high string) string {
		return `<ns1:` + typ + `>` + low + `</ns1:` + typ + `><ns1:` + typ + `>` + high + `</ns1:` + typ + `>`
	}
	cases := []struct {
		value TValue
		want  string
	}{
		{TValue{Value: int8(math.MinInt8)}, scalar("byte", "-128")},
		{TValue{Value: int8(math.MaxInt8)}, scalar("byte", "127")},
		{TValue{Value: uint8(math.MaxUint8)}, scalar("unsignedByte", "255")},
		{TValue{Value: int16(math.MinInt16)}, scalar("short", "-32768")},
		{TValue{Value: uint16(math.MaxUint16)}, scalar("unsignedShort", "65535")},
		{TValue{Value: int64(math.MinInt64)}, scalar("long", "-9223372036854775808")},
		{TValue{Value: uint64(math.MaxUint64)}, scalar("unsignedLong", "18446744073709551615")},
		{TValue{Value: []int8{math.MinInt8, math.MaxInt8}}, array("byte", "-128", "127")},
		{TValue{Value: []int16{math.MinInt16, math.MaxInt16}}, array("short", "-32768", "32767")},
		{TValue{Value: []uint16{0, math.MaxUint16}}, array("unsignedShort", "0", "65535")},
		{TValue{Value: []int64{math.MinInt64, math.MaxInt64}},
			array("long", "-9223372036854775808", "9223372036854775807")},
		{TValue{Value: []uint64{0, math.MaxUint64}}, array("unsignedLong", "0", "18446744073709551615")},
	}
	for _, limits := range []struct {
		typ, arrayType string
		low, high      interface{}
		lowText        string
		highText       string
	}{
		{"byte", "ArrayOfByte", -128, 127, "-128", "127"},
		{"unsignedByte", "", 0, 255, "0", "255"},
		{"short", "ArrayOfShort", -32768, 32767, "-32768", "32767"},
		{"unsignedShort", "ArrayOfUnsignedShort", 0, 65535, "0", "65535"},
		{"int", "ArrayOfInt", int64(math.MinInt32), int64(math.MaxInt32), "-2147483648", "2147483647"},
		{"unsignedInt", "ArrayOfUnsignedInt", 0, int64(math.MaxUint32), "0", "4294967295"},
		{"long", "ArrayOfLong", int64(math.MinInt64), uint64(math.MaxInt64),
			"-9223372036854775808", "9223372036854775807"},
		{"unsignedLong", "ArrayOfUnsignedLong", 0, uint64(math.MaxUint64), "0", "18446744073709551615"},
	} {
		cases = append(cases,
			struct {
				value TValue
				want  string
			}{TValue{Type: limits.typ, Value: limits.low}, scalar(limits.typ, limits.lowText)},
			struct {
				value TValue
				want  string
			}{TValue{Type: limits.typ, Value: limits.high}, scalar(limits.typ, limits.highText)})
		if limits.arrayType != "" {
			cases = append(cases, struct {
				value TValue
				want  string
			}{TValue{Type: limits.arrayType, Value: []interface{}{limits.low, limits.high}},
				array(limits.typ, limits.lowText, limits.highText)})
		}
	}
	for _, tc := range cases {
		if got := writtenValue(t, tc.value); !strings.Contains(got, tc.want) {
			t.Errorf("%T(%v) as %q: expected %s, got %s", tc.value.Value, tc.value.Value, tc.value.Type, tc.want, got)
		}
	}
}

// TestWriteWholeFloatAsIntegerIsExact pins down that a whole float sent as an integer type is
// written with all the digits of its value, not as the shortest text that reads back as the
// same float, and that the range check judges that exact number.
func TestWriteWholeFloatAsIntegerIsExact(t *testing.T) {
	var body []byte
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(soapEnvelope(`<WriteResponse/>`)))
	})
	defer ts.Close()
	write := func(value TValue) error {
		body = nil
		crh, cih := "", []string(nil)
		_, err := s.Write(context.Background(), []TItem{{ItemName: "Plant/Counter", Value: value}}, &crh, &cih, "ns1", nil)
		return err
	}
	arrayTypes := map[string]string{}
	for arrayType, elemType := range arrayElementTypes {
		arrayTypes[elemType] = arrayType
	}
	// slice returns a slice of value's own float type.
	slice := func(value interface{}) interface{} {
		if f, ok := value.(float32); ok {
			return []float32{0, f}
		}
		return []float64{0, value.(float64)}
	}
	cases := []struct {
		typ   string
		value interface{}
		want  string // empty if the value is out of range
		exact string // the number an error names
	}{}
	add := func(typ string, value interface{}, inRange bool, text string) {
		c := struct {
			typ   string
			value interface{}
			want  string
			exact string
		}{typ: typ, value: value, exact: text}
		if inRange {
			c.want = text
		}
		cases = append(cases, c)
	}
	// The types whose limits and their neighbours both float types hold exactly.
	for _, limits := range []struct {
		typ       string
		low, high int
	}{
		{"byte", -128, 127}, {"unsignedByte", 0, 255}, {"short", -32768, 32767}, {"unsignedShort", 0, 65535},
	} {
		for _, n := range []struct {
			value   int
			inRange bool
		}{
			{limits.low - 1, false}, {limits.low, true}, {limits.low + 1, true},
			{limits.high - 1, true}, {limits.high, true}, {limits.high + 1, false},
		} {
			add(limits.typ, float32(n.value), n.inRange, strconv.Itoa(n.value))
			add(limits.typ, float64(n.value), n.inRange, strconv.Itoa(n.value))
		}
	}
	// int and unsignedInt: float64 holds the limits and their neighbours.
	add("int", float64(-2147483649), false, "-2147483649")
	add("int", float64(math.MinInt32), true, "-2147483648")
	add("int", float64(-2147483647), true, "-2147483647")
	add("int", float64(2147483646), true, "2147483646")
	add("int", float64(math.MaxInt32), true, "2147483647")
	add("int", float64(1<<31), false, "2147483648")
	add("unsignedInt", float64(-1), false, "-1")
	add("unsignedInt", float64(0), true, "0")
	add("unsignedInt", float64(1), true, "1")
	add("unsignedInt", float64(4294967294), true, "4294967294")
	add("unsignedInt", float64(math.MaxUint32), true, "4294967295")
	add("unsignedInt", float64(1<<32), false, "4294967296")
	// Beyond that, the nearest floats on either side of each limit.
	add("int", float32(-2147483904), false, "-2147483904")
	add("int", float32(math.MinInt32), true, "-2147483648")
	add("int", float32(-2147483520), true, "-2147483520")
	add("int", float32(2147483520), true, "2147483520")
	add("int", float32(1<<31), false, "2147483648")
	add("unsignedInt", float32(-1), false, "-1")
	add("unsignedInt", float32(4294967040), true, "4294967040")
	add("unsignedInt", float32(1<<32), false, "4294967296")
	add("long", float64(-9223372036854777856), false, "-9223372036854777856")
	add("long", float64(math.MinInt64), true, "-9223372036854775808")
	add("long", float64(-9223372036854774784), true, "-9223372036854774784")
	add("long", float64(1<<60), true, "1152921504606846976")
	add("long", float64(9223372036854774784), true, "9223372036854774784")
	add("long", float64(1<<63), false, "9223372036854775808")
	add("long", float32(-9223373136366403584), false, "-9223373136366403584")
	add("long", float32(math.MinInt64), true, "-9223372036854775808")
	add("long", float32(9223371487098961920), true, "9223371487098961920")
	add("long", float32(1<<63), false, "9223372036854775808")
	add("unsignedLong", float64(-1), false, "-1")
	add("unsignedLong", float64(18446744073709549568), true, "18446744073709549568")
	add("unsignedLong", float64(1<<64), false, "18446744073709551616")
	add("unsignedLong", float32(-1), false, "-1")
	add("unsignedLong", float32(18446742974197923840), true, "18446742974197923840")
	add("unsignedLong", float32(1<<64), false, "18446744073709551616")
	// Negative zero keeps its sign only in a signed type: the decoder rejects it in the others.
	add("int", math.Copysign(0, -1), true, "-0")
	add("unsignedInt", float32(math.Copysign(0, -1)), true, "0")

	for _, tc := range cases {
		shapes := map[string]TValue{"scalar": {Type: tc.typ, Value: tc.value}}
		if arrayType := arrayTypes[tc.typ]; arrayType != "" {
			shapes["slice"] = TValue{Type: arrayType, Value: slice(tc.value)}
		}
		for shape, written := range shapes {
			t.Run(fmt.Sprintf("%s %s %T(%v)", tc.typ, shape, tc.value, tc.value), func(t *testing.T) {
				err := write(written)
				if tc.want == "" {
					want := tc.exact + " is out of range for " + tc.typ
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("expected %q in an error, got %v", want, err)
					}
					if body != nil {
						t.Error("server contacted")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				want := `xsi:type="xsd:` + tc.typ + `">` + tc.want + `<`
				if shape == "slice" {
					want = `<ns1:` + tc.typ + `>` + tc.want + `</ns1:` + tc.typ + `></ns1:Value>`
				}
				if !bytes.Contains(body, []byte(want)) {
					t.Errorf("expected %s in %s", want, body)
				}
			})
		}
	}
}

// TestWriteFloatsNotForcedToAnIntegerKeepTheirForm pins down that only whole floats sent as
// an integer type are written with all their digits.
func TestWriteFloatsNotForcedToAnIntegerKeepTheirForm(t *testing.T) {
	for _, tc := range []struct {
		value TValue
		want  string
	}{
		{TValue{Value: float32(2147483520)}, `xsd:float">2.1474835e+09<`},
		{TValue{Value: float64(1 << 60)}, `xsd:double">1.152921504606847e+18<`},
		{TValue{Type: "decimal", Value: float32(2147483520)}, `xsd:decimal">2147483500<`},
		{TValue{Type: "decimal", Value: float64(1 << 60)}, `xsd:decimal">1152921504606847000<`},
		{TValue{Type: "string", Value: 1e21}, `xsd:string">1e+21<`},
		{TValue{Type: "ArrayOfDouble", Value: []float64{1 << 60}}, `<ns1:double>1.152921504606847e+18</ns1:double>`},
		{TValue{Type: "ArrayOfAnyType", Value: []interface{}{float64(1 << 60)}}, `xsd:double">1.152921504606847e+18<`},
	} {
		if element := writtenValue(t, tc.value); !strings.Contains(element, tc.want) {
			t.Errorf("%T(%v) as %q: expected %s, got %s", tc.value.Value, tc.value.Value, tc.value.Type, tc.want, element)
		}
	}
}

// requestElement is an element of a request as an XML processor sees it: names resolved to
// their namespace, xsi:type resolved to the name of a type, and no prefixes left.
type requestElement struct {
	Name     xml.Name
	Type     xml.Name          // xsi:type
	Attrs    map[string]string // the other attributes, without namespace declarations; nil if none
	Text     string
	Children []requestElement
}

// parseRequest returns the element in the SOAP Body of request, after checking that it is
// what SOAP 1.1 (section 4) asks for: an Envelope with an optional Header and one Body.
func parseRequest(t *testing.T, request []byte) requestElement {
	t.Helper()
	decoder := xml.NewDecoder(bytes.NewReader(request))
	var parse func(start xml.StartElement, prefixes map[string]string) requestElement
	parse = func(start xml.StartElement, outer map[string]string) requestElement {
		element := requestElement{Name: start.Name}
		prefixes := map[string]string{}
		for prefix, space := range outer {
			prefixes[prefix] = space
		}
		typeName := ""
		for _, attr := range start.Attr {
			switch {
			case attr.Name.Space == "xmlns":
				prefixes[attr.Name.Local] = attr.Value
			case attr.Name == xml.Name{Local: "xmlns"}:
				prefixes[""] = attr.Value
			case attr.Name == xml.Name{Space: "http://www.w3.org/2001/XMLSchema-instance", Local: "type"}:
				typeName = attr.Value
			case attr.Name.Space != "":
				t.Errorf("unexpected attribute %v on <%s>", attr.Name, start.Name.Local)
			default:
				if element.Attrs == nil {
					element.Attrs = map[string]string{}
				}
				if _, twice := element.Attrs[attr.Name.Local]; twice {
					t.Errorf("attribute %s occurs twice on <%s>", attr.Name.Local, start.Name.Local)
				}
				element.Attrs[attr.Name.Local] = attr.Value
			}
		}
		if typeName != "" {
			prefix, local, found := strings.Cut(typeName, ":")
			if !found {
				prefix, local = "", prefix
			}
			element.Type = xml.Name{Space: prefixes[prefix], Local: local}
		}
		for {
			token, err := decoder.Token()
			if err != nil {
				t.Fatalf("%v in: %s", err, request)
			}
			switch token := token.(type) {
			case xml.StartElement:
				element.Children = append(element.Children, parse(token, prefixes))
			case xml.CharData:
				element.Text += string(token)
			case xml.EndElement:
				return element
			}
		}
	}
	// The declaration names the encoding that the Content-Type header names, see
	// DefaultContentType.
	token, err := decoder.Token()
	if declaration, ok := token.(xml.ProcInst); err != nil || !ok || declaration.Target != "xml" ||
		!strings.Contains(string(declaration.Inst), `encoding="UTF-8"`) {
		t.Errorf("expected an XML declaration with the encoding UTF-8 (%v) in: %s", err, request)
	}
	for ; ; token, err = decoder.Token() {
		if err != nil {
			t.Fatalf("no element (%v) in: %s", err, request)
		}
		if text, ok := token.(xml.CharData); ok && strings.TrimSpace(string(text)) != "" {
			t.Errorf("unexpected text %q before the envelope: %s", text, request)
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		const soap = "http://schemas.xmlsoap.org/soap/envelope/"
		envelope := parse(start, nil)
		parts := envelope.Children
		if len(parts) == 2 && parts[0].Name == (xml.Name{Space: soap, Local: "Header"}) && len(parts[0].Children) == 0 {
			parts = parts[1:]
		}
		if envelope.Name != (xml.Name{Space: soap, Local: "Envelope"}) || len(parts) != 1 ||
			parts[0].Name != (xml.Name{Space: soap, Local: "Body"}) || len(parts[0].Children) != 1 {
			t.Fatalf("expected one element in the Body of a SOAP 1.1 envelope, got: %s", request)
		}
		// Neither has attributes of its own, only namespace declarations, or text.
		for _, element := range []requestElement{envelope, parts[0]} {
			if element.Attrs != nil || strings.TrimSpace(element.Text) != "" {
				t.Errorf("unexpected attributes %v or text %q in <%s> of: %s", element.Attrs, element.Text, element.Name.Local, request)
			}
		}
		if rest, err := decoder.Token(); err != io.EOF {
			t.Errorf("expected nothing after the envelope, got %v, %v in: %s", rest, err, request)
		}
		return parts[0].Children[0]
	}
}

// requestServer answers every request with an empty response of the called operation. The
// returned function parses the last request.
func requestServer(t *testing.T) (*Server, func(t *testing.T) requestElement) {
	t.Helper()
	var body []byte
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		action := strings.Trim(r.Header.Get("SOAPAction"), `"`)
		operation := action[strings.LastIndex(action, "/")+1:]
		_, _ = w.Write([]byte(soapEnvelope("<" + operation + "Response/>")))
	})
	t.Cleanup(ts.Close)
	return s, func(t *testing.T) requestElement {
		t.Helper()
		return parseRequest(t, body)
	}
}

// TestRequestsCarryEveryArgument compares the whole request of every operation with the
// elements and attributes that the specification's WSDL (p. 83 to 94) defines for the
// arguments given, for all of them set and for as few as possible. An attribute under a
// wrong name, an argument that is dropped or two that are swapped would ask the server for
// something else than the caller did, and mostly without an error.
func TestRequestsCarryEveryArgument(t *testing.T) {
	ctx := context.Background()
	type attrs = map[string]string
	opc := func(local string) xml.Name {
		return xml.Name{Space: "http://opcfoundation.org/webservices/XMLDA/1.0/", Local: local}
	}
	xsd := func(local string) xml.Name {
		return xml.Name{Space: "http://www.w3.org/2001/XMLSchema", Local: local}
	}
	options := map[string]interface{}{"ReturnItemTime": true, "ReturnErrorText": false}
	allOptions := requestElement{Name: opc("Options"), Attrs: attrs{"ReturnItemTime": "true", "ReturnErrorText": "false",
		"ClientRequestHandle": "crh1", "LocaleID": "de-DE"}}
	fewOptions := requestElement{Name: opc("Options"), Attrs: attrs{"ClientRequestHandle": "crh1"}}
	reply := time.Date(2026, 9, 25, 12, 0, 0, 250_000_000, time.UTC)

	cases := []struct {
		name, localeID string
		call           func(s *Server, crh *string, cih *[]string) error
		want           requestElement
	}{
		{"GetStatus", "de-DE", func(s *Server, crh *string, _ *[]string) error {
			_, err := s.GetStatus(ctx, crh, "ns1")
			return err
		}, requestElement{Name: opc("GetStatus"), Attrs: attrs{"LocaleID": "de-DE", "ClientRequestHandle": "crh1"}}},

		{"Read", "de-DE", func(s *Server, crh *string, cih *[]string) error {
			_, err := s.Read(ctx, []TItem{
				{ItemName: "Power", ItemPath: "Plant/A", MaxAge: MaxAgeMillis(500)},
				{ItemName: "Mode"},
			}, crh, cih, "ns1", map[string]interface{}{"ReturnItemTime": true, "ReturnErrorText": false, "MaxAge": 2000})
			return err
		}, requestElement{Name: opc("Read"), Children: []requestElement{allOptions,
			{Name: opc("ItemList"), Attrs: attrs{"MaxAge": "2000"}, Children: []requestElement{
				{Name: opc("Items"), Attrs: attrs{"ItemName": "Power", "ItemPath": "Plant/A", "ClientItemHandle": "h0", "MaxAge": "500"}},
				{Name: opc("Items"), Attrs: attrs{"ItemName": "Mode", "ClientItemHandle": "h1"}},
			}}}}},
		{"Read with little", "", func(s *Server, crh *string, cih *[]string) error {
			_, err := s.Read(ctx, []TItem{{ItemName: "Power"}, {ItemName: "Mode"}}, crh, cih, "", nil)
			return err
		}, requestElement{Name: opc("Read"), Children: []requestElement{fewOptions,
			{Name: opc("ItemList"), Children: []requestElement{
				{Name: opc("Items"), Attrs: attrs{"ItemName": "Power", "ClientItemHandle": "h0"}},
				{Name: opc("Items"), Attrs: attrs{"ItemName": "Mode", "ClientItemHandle": "h1"}},
			}}}}},

		{"Write", "de-DE", func(s *Server, crh *string, cih *[]string) error {
			_, err := s.Write(ctx, []TItem{
				{ItemName: "Setpoint", ItemPath: "Plant/A", Value: TValue{Value: 2.5}},
				{ItemName: "Limits", Value: TValue{Value: []int{1, 2}}},
			}, crh, cih, "ns1", options)
			return err
		}, requestElement{Name: opc("Write"), Attrs: attrs{"ReturnValuesOnReply": "true"}, Children: []requestElement{allOptions,
			{Name: opc("ItemList"), Children: []requestElement{
				{Name: opc("Items"), Attrs: attrs{"ItemName": "Setpoint", "ItemPath": "Plant/A", "ClientItemHandle": "h0"},
					Children: []requestElement{{Name: opc("Value"), Type: xsd("double"), Text: "2.5"}}},
				{Name: opc("Items"), Attrs: attrs{"ItemName": "Limits", "ClientItemHandle": "h1"},
					Children: []requestElement{{Name: opc("Value"), Type: opc("ArrayOfInt"),
						Children: []requestElement{{Name: opc("int"), Text: "1"}, {Name: opc("int"), Text: "2"}}}}},
			}}}}},

		{"Browse", "de-DE", func(s *Server, crh *string, _ *[]string) error {
			_, err := s.Browse(ctx, "Plant/A", crh, "ns1", TBrowseOptions{
				ItemName: "Pumps", ClientRequestHandle: "ignored", ContinuationPoint: "cp7", MaxElementsReturned: 50,
				BrowseFilter: "branch", ElementNameFilter: "P*", VendorFilter: "v1",
				ReturnAllProperties: true, ReturnPropertyValues: true, ReturnErrorText: true})
			return err
		}, requestElement{Name: opc("Browse"), Attrs: attrs{"LocaleID": "de-DE", "ClientRequestHandle": "crh1",
			"ItemPath": "Plant/A", "ItemName": "Pumps", "ContinuationPoint": "cp7", "MaxElementsReturned": "50",
			"BrowseFilter": "branch", "ElementNameFilter": "P*", "VendorFilter": "v1",
			"ReturnAllProperties": "true", "ReturnPropertyValues": "true", "ReturnErrorText": "true"}}},
		// The specification doesn't ask for the empty and default attributes; that they are
		// sent at all is a pin of the present behaviour.
		{"Browse with little", "", func(s *Server, crh *string, _ *[]string) error {
			_, err := s.Browse(ctx, "", crh, "", TBrowseOptions{})
			return err
		}, requestElement{Name: opc("Browse"), Attrs: attrs{"ClientRequestHandle": "crh1",
			"ItemPath": "", "ItemName": "", "ContinuationPoint": "", "MaxElementsReturned": "0",
			"ElementNameFilter": "", "VendorFilter": "",
			"ReturnAllProperties": "false", "ReturnPropertyValues": "false", "ReturnErrorText": "false"}}},

		// The xsi:type of the list and its items, which the schema allows but doesn't need, and
		// the empty ItemPath of the list are pins as well.
		{"Subscribe", "de-DE", func(s *Server, crh *string, cih *[]string) error {
			_, err := s.Subscribe(ctx, []TItem{
				{ItemName: "Power", ItemPath: "Plant/A", DeadBand: 2.5, RequestedSamplingRate: 1500, EnableBuffering: true},
				{ItemName: "Mode"},
			}, crh, cih, "ns1", true, 5000, options)
			return err
		}, requestElement{Name: opc("Subscribe"), Attrs: attrs{"ReturnValuesOnReply": "true", "SubscriptionPingRate": "5000"},
			Children: []requestElement{allOptions,
				{Name: opc("ItemList"), Type: opc("SubscribeRequestItemList"), Attrs: attrs{"ItemPath": ""}, Children: []requestElement{
					{Name: opc("Items"), Type: opc("SubscribeRequestItem"), Attrs: attrs{"ItemName": "Power", "ItemPath": "Plant/A",
						"ClientItemHandle": "h0", "Deadband": "2.5", "RequestedSamplingRate": "1500", "EnableBuffering": "true"}},
					{Name: opc("Items"), Type: opc("SubscribeRequestItem"), Attrs: attrs{"ItemName": "Mode",
						"ClientItemHandle": "h1", "Deadband": "0", "RequestedSamplingRate": "0", "EnableBuffering": "false"}},
				}}}}},
		{"Subscribe with little", "", func(s *Server, crh *string, cih *[]string) error {
			*cih = []string{"h0"}
			_, err := s.Subscribe(ctx, []TItem{{ItemName: "Power"}}, crh, cih, "", false, 0, nil)
			return err
		}, requestElement{Name: opc("Subscribe"), Attrs: attrs{"ReturnValuesOnReply": "false", "SubscriptionPingRate": "0"},
			Children: []requestElement{fewOptions,
				{Name: opc("ItemList"), Type: opc("SubscribeRequestItemList"), Attrs: attrs{"ItemPath": ""}, Children: []requestElement{
					{Name: opc("Items"), Type: opc("SubscribeRequestItem"), Attrs: attrs{"ItemName": "Power",
						"ClientItemHandle": "h0", "Deadband": "0", "RequestedSamplingRate": "0", "EnableBuffering": "false"}},
				}}}}},

		{"SubscriptionPolledRefresh", "de-DE", func(s *Server, crh *string, _ *[]string) error {
			_, err := s.SubscriptionPolledRefresh(ctx, "sub1", 1000, "ns1", crh, options, TServerTime{ServerTime: reply})
			return err
		}, requestElement{Name: opc("SubscriptionPolledRefresh"),
			Attrs:    attrs{"HoldTime": "2026-09-25T12:00:01.25Z", "WaitTime": "500", "ReturnAllItems": "false"},
			Children: []requestElement{allOptions, {Name: opc("ServerSubHandles"), Text: "sub1"}}}},

		{"SubscriptionCancel", "de-DE", func(s *Server, crh *string, _ *[]string) error {
			_, err := s.SubscriptionCancel(ctx, "sub1", "ns1", crh)
			return err
		}, requestElement{Name: opc("SubscriptionCancel"), Attrs: attrs{"ServerSubHandle": "sub1", "ClientRequestHandle": "crh1"}}},

		{"GetProperties", "de-DE", func(s *Server, crh *string, _ *[]string) error {
			_, err := s.GetProperties(ctx, []TItem{{ItemName: "Power", ItemPath: "Plant/A"}, {ItemName: "Mode"}}, TPropertyOptions{
				ReturnAllProperties: true, PropertyNames: []string{"accessRights", "euType"},
				ReturnPropertyValues: true, ReturnErrorText: true}, crh, "ns1")
			return err
		}, requestElement{Name: opc("GetProperties"), Attrs: attrs{"LocaleID": "de-DE", "ClientRequestHandle": "crh1",
			"ReturnAllProperties": "true", "ReturnPropertyValues": "true", "ReturnErrorText": "true"},
			Children: []requestElement{
				{Name: opc("ItemIDs"), Attrs: attrs{"ItemName": "Power", "ItemPath": "Plant/A"}},
				{Name: opc("ItemIDs"), Attrs: attrs{"ItemName": "Mode", "ItemPath": ""}}, // the empty one is a pin
				{Name: opc("PropertyNames"), Text: "accessRights"},
				{Name: opc("PropertyNames"), Text: "euType"},
			}}},
		{"GetProperties with little", "", func(s *Server, crh *string, _ *[]string) error {
			_, err := s.GetProperties(ctx, nil, TPropertyOptions{}, crh, "")
			return err
		}, requestElement{Name: opc("GetProperties"), Attrs: attrs{"ClientRequestHandle": "crh1",
			"ReturnAllProperties": "false", "ReturnPropertyValues": "false", "ReturnErrorText": "false"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, request := requestServer(t)
			s.LocaleID = tc.localeID
			crh, cih := "crh1", []string{"h0", "h1"}
			if err := tc.call(s, &crh, &cih); err != nil {
				t.Fatal(err)
			}
			if got := request(t); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("expected the request\n%+v, got\n%+v", tc.want, got)
			}
		})
	}
}

// TestBrowseAndGetPropertiesSendEachFlagAlone checks the boolean attributes of both
// requests one at a time, as only that tells them apart (WSDL, p. 93 and 94).
func TestBrowseAndGetPropertiesSendEachFlagAlone(t *testing.T) {
	flags := []string{"ReturnAllProperties", "ReturnPropertyValues", "ReturnErrorText"}
	for i, flag := range flags {
		check := func(t *testing.T, got requestElement) {
			t.Helper()
			for _, name := range flags {
				if want := strconv.FormatBool(name == flag); got.Attrs[name] != want {
					t.Errorf("only %s is set: expected %s=%q, got %q", flag, name, want, got.Attrs[name])
				}
			}
		}
		t.Run("Browse "+flag, func(t *testing.T) {
			s, request := requestServer(t)
			crh := ""
			if _, err := s.Browse(context.Background(), "", &crh, "", TBrowseOptions{
				ReturnAllProperties: i == 0, ReturnPropertyValues: i == 1, ReturnErrorText: i == 2}); err != nil {
				t.Fatal(err)
			}
			check(t, request(t))
		})
		t.Run("GetProperties "+flag, func(t *testing.T) {
			s, request := requestServer(t)
			crh := ""
			if _, err := s.GetProperties(context.Background(), nil, TPropertyOptions{
				ReturnAllProperties: i == 0, ReturnPropertyValues: i == 1, ReturnErrorText: i == 2}, &crh, ""); err != nil {
				t.Fatal(err)
			}
			check(t, request(t))
		})
	}
}

// TestRequestsWithEmptyNames pins which empty texts are sent as an empty attribute and which
// are left out. The schema makes the attributes optional (WSDL, p. 85 to 94), and nothing
// documents the difference except for the ItemPath, see TestWriteSendsItemPath. The text of
// section 3.1.4 calls ItemName a required attribute; the library sends an item without a
// name as it is and leaves it to the server. An item addressed by its path alone therefore
// has no ItemName.
func TestRequestsWithEmptyNames(t *testing.T) {
	ctx := context.Background()
	items := []TItem{{ItemPath: "Plant/A", Value: TValue{Value: 1}}}
	itemOf := func(request requestElement) requestElement { return request.Children[1].Children[0] }
	for name, tc := range map[string]struct {
		call func(s *Server, crh *string, cih *[]string) error
		of   func(request requestElement) requestElement
		want map[string]string
	}{
		"Read": {func(s *Server, crh *string, cih *[]string) error {
			_, err := s.Read(ctx, items, crh, cih, "", nil)
			return err
		}, itemOf, map[string]string{"ItemPath": "Plant/A", "ClientItemHandle": ""}},
		"Write": {func(s *Server, crh *string, cih *[]string) error {
			_, err := s.Write(ctx, items, crh, cih, "", nil)
			return err
		}, itemOf, map[string]string{"ItemPath": "Plant/A", "ClientItemHandle": ""}},
		"Subscribe": {func(s *Server, crh *string, cih *[]string) error {
			_, err := s.Subscribe(ctx, items, crh, cih, "", false, 0, nil)
			return err
		}, itemOf, map[string]string{"ItemPath": "Plant/A", "ClientItemHandle": "",
			"Deadband": "0", "RequestedSamplingRate": "0", "EnableBuffering": "false"}},
		"GetProperties": {func(s *Server, crh *string, _ *[]string) error {
			_, err := s.GetProperties(ctx, items, TPropertyOptions{}, crh, "")
			return err
		}, func(request requestElement) requestElement { return request.Children[0] },
			map[string]string{"ItemPath": "Plant/A", "ItemName": ""}},
		"SubscriptionCancel": {func(s *Server, crh *string, _ *[]string) error {
			_, err := s.SubscriptionCancel(ctx, "", "", crh)
			return err
		}, func(request requestElement) requestElement { return request },
			map[string]string{"ServerSubHandle": "", "ClientRequestHandle": "crh1"}},
	} {
		t.Run(name, func(t *testing.T) {
			s, request := requestServer(t)
			crh, cih := "crh1", []string{""}
			if err := tc.call(s, &crh, &cih); err != nil {
				t.Fatal(err)
			}
			if got := tc.of(request(t)).Attrs; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("expected the attributes %v, got %v", tc.want, got)
			}
		})
	}
}

// TestWriteReturnValuesOnReplyOption pins down that the "ReturnValuesOnReply" key of Write's
// options sets the required attribute of <Write> (p. 51, section 3.4.1), true without the key,
// and never an attribute of <Options>, which has none of that name.
func TestWriteReturnValuesOnReplyOption(t *testing.T) {
	s, request := requestServer(t)
	write := func(options map[string]interface{}) error {
		crh, cih := "crh1", []string{"h0"}
		_, err := s.Write(context.Background(), []TItem{{ItemName: "Setpoint", Value: TValue{Value: 1}}}, &crh, &cih, "", options)
		return err
	}
	const key = "ReturnValuesOnReply"
	for _, tc := range []struct {
		options map[string]interface{}
		want    string
	}{
		{nil, "true"},
		{map[string]interface{}{"ReturnItemName": true}, "true"},
		{map[string]interface{}{key: true}, "true"},
		{map[string]interface{}{key: false}, "false"},
		{map[string]interface{}{key: "true"}, "true"},
		{map[string]interface{}{key: "false"}, "false"},
		{map[string]interface{}{key: "1"}, "true"},
		{map[string]interface{}{key: "0"}, "false"},
		{map[string]interface{}{key: "\t false\r\n"}, "false"},
		{map[string]interface{}{" " + key: false, "ReturnItemName": true}, "false"},
	} {
		before := mergeOptions(tc.options, nil)
		if err := write(tc.options); err != nil {
			t.Errorf("%#v: %v", tc.options, err)
			continue
		}
		got := request(t)
		if want := map[string]string{key: tc.want}; !reflect.DeepEqual(got.Attrs, want) {
			t.Errorf("%#v: expected the attributes %v of <Write>, got %v", tc.options, want, got.Attrs)
		}
		wantOptions := map[string]string{"ClientRequestHandle": "crh1"}
		if tc.options["ReturnItemName"] != nil {
			wantOptions["ReturnItemName"] = "true"
		}
		if options := got.Children[0]; options.Name.Local != "Options" || !reflect.DeepEqual(options.Attrs, wantOptions) {
			t.Errorf("%#v: expected the attributes %v of <Options>, got %v", tc.options, wantOptions, options)
		}
		if len(tc.options) != len(before) || len(before) > 0 && !reflect.DeepEqual(tc.options, before) {
			t.Errorf("the caller's map was changed from %#v to %#v", before, tc.options)
		}
	}

	// Read has no such attribute, there the key stays an option like any other.
	crh, cih := "crh1", []string{"h0"}
	if _, err := s.Read(context.Background(), []TItem{{ItemName: "Setpoint"}}, &crh, &cih, "", map[string]interface{}{key: false}); err != nil {
		t.Fatal(err)
	}
	if got := request(t).Children[0].Attrs[key]; got != "false" {
		t.Errorf("Read: expected the option to be sent on <Options>, got %q", got)
	}
}

// TestWriteRejectsAnInvalidReturnValuesOnReply pins down that a value that is neither a bool
// nor the text of an xsd:boolean is an error naming the option, and nothing is sent.
func TestWriteRejectsAnInvalidReturnValuesOnReply(t *testing.T) {
	s, ts := newTestServer(t, func(http.ResponseWriter, *http.Request) {
		t.Error("server contacted despite an invalid option")
	})
	defer ts.Close()
	yes := true
	for _, value := range []interface{}{nil, "", " ", "True", "FALSE", "yes", "2", "\u00a0true", 1, 0, 1.0, &yes, (*bool)(nil), []bool{true}} {
		crh, cih := "", []string(nil)
		_, err := s.Write(context.Background(), []TItem{{ItemName: "Setpoint", Value: TValue{Value: 1}}}, &crh, &cih, "",
			map[string]interface{}{"ReturnValuesOnReply": value})
		if err == nil || !strings.Contains(err.Error(), `option "ReturnValuesOnReply"`) {
			t.Errorf("%T %q: expected an error naming the option, got %v", value, fmt.Sprint(value), err)
		}
	}
}

// TestWriteSendsTheValueTypeQualifier pins down that a qualifier set in a written item is sent
// (p. 24, section 2.7.1, and p. 86, WSDL: an attribute of ItemValue), in the prefix that the
// request declares instead of the one a server chose, and that it doesn't change the xsi:type.
func TestWriteSendsTheValueTypeQualifier(t *testing.T) {
	s, request := requestServer(t)
	day := time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		qualifier string
		value     TValue
		want      string // empty for no attribute
		wantType  string
		wantText  string
	}{
		{"xsd:date", TValue{Type: "dateTime", Value: day}, "xsd:date", "dateTime", "2026-09-25T00:00:00Z"},
		{"ns5:time", TValue{Type: "dateTime", Value: day}, "xsd:time", "dateTime", "2026-09-25T00:00:00Z"},
		{"duration", TValue{Type: "string", Value: "P1DT2H"}, "xsd:duration", "string", "P1DT2H"},
		{"\r\n\t s:duration ", TValue{Value: "P1D"}, "xsd:duration", "string", "P1D"},
		{"xsd:date", TValue{Type: "date", Value: day}, "xsd:date", "date", "2026-09-25Z"},
		{"", TValue{Type: "dateTime", Value: day}, "", "dateTime", "2026-09-25T00:00:00Z"},
		// None is invented for the types it is meant for.
		{"", TValue{Type: "date", Value: day}, "", "date", "2026-09-25Z"},
	} {
		crh, cih := "crh1", []string{"h0", "h1"}
		items := []TItem{{ItemName: "Commissioned", Value: tc.value, ValueTypeQualifier: tc.qualifier}, {ItemName: "Setpoint", Value: TValue{Value: 1}}}
		if _, err := s.Write(context.Background(), items, &crh, &cih, "ns1", nil); err != nil {
			t.Errorf("%q: %v", tc.qualifier, err)
			continue
		}
		sent := request(t).Children[1].Children
		want := map[string]string{"ItemName": "Commissioned", "ClientItemHandle": "h0"}
		if tc.want != "" {
			want["ValueTypeQualifier"] = tc.want
		}
		if !reflect.DeepEqual(sent[0].Attrs, want) {
			t.Errorf("%q: expected the attributes %v, got %v", tc.qualifier, want, sent[0].Attrs)
		}
		wantType := xml.Name{Space: "http://www.w3.org/2001/XMLSchema", Local: tc.wantType}
		if value := sent[0].Children[0]; value.Type != wantType || value.Text != tc.wantText {
			t.Errorf("%q: expected %v %q, got %v %q", tc.qualifier, wantType, tc.wantText, value.Type, value.Text)
		}
		if _, ok := sent[1].Attrs["ValueTypeQualifier"]; ok {
			t.Errorf("%q: sent for the other item, too: %v", tc.qualifier, sent[1].Attrs)
		}
	}
}

// TestWriteSendsAQualifiedGoDurationAsXsdDuration pins down that a time.Duration written the
// way the specification transmits a duration, as a string with the ValueTypeQualifier duration
// (p. 24, section 2.7.1), is sent in the lexical form of XML Schema: the qualifier calls the
// text a duration, which Go's form, e.g. "1h30m0s", is not. The xsi:type stays string, and the
// caller's item is not modified.
func TestWriteSendsAQualifiedGoDurationAsXsdDuration(t *testing.T) {
	s, request := requestServer(t)
	pointed := -1500 * time.Millisecond
	for _, tc := range []struct {
		qualifier string
		value     interface{}
		want      string
	}{
		{"duration", 90 * time.Minute, "PT1H30M"},
		{"ns5:duration", time.Duration(0), "PT0S"},
		{" xsd:duration\n", &pointed, "-PT1.5S"},
		{"duration", "P1DT2H", "P1DT2H"},
		// Only the qualifier duration makes the text one: a plain string, or one under a
		// qualifier that is left out, stays the text form of the value, as before.
		{"", 90 * time.Minute, "1h30m0s"},
		{"xsd:int", 90 * time.Minute, "1h30m0s"},
	} {
		crh, cih := "crh1", []string{"h0"}
		items := []TItem{{ItemName: "Runtime", Value: TValue{Type: "string", Value: tc.value}, ValueTypeQualifier: tc.qualifier}}
		if _, err := s.Write(context.Background(), items, &crh, &cih, "ns1", nil); err != nil {
			t.Errorf("%q, %T(%v): %v", tc.qualifier, tc.value, tc.value, err)
			continue
		}
		value := request(t).Children[1].Children[0].Children[0]
		if want := (xml.Name{Space: "http://www.w3.org/2001/XMLSchema", Local: "string"}); value.Type != want || value.Text != tc.want {
			t.Errorf("%q, %T(%v): expected %v %q, got %v %q", tc.qualifier, tc.value, tc.value, want, tc.want, value.Type, value.Text)
		}
		if got := items[0].Value; got.Type != "string" || !reflect.DeepEqual(got.Value, tc.value) {
			t.Errorf("%q, %T(%v): the caller's item was changed to %+v", tc.qualifier, tc.value, tc.value, got)
		}
	}
}

// TestWriteLeavesOutAnUnknownValueTypeQualifier pins down that a qualifier other than the three
// types the specification names is not sent and is no error: on values of all other types it is
// to be ignored (p. 31, section 3.1.5), so an item read with one can be written back.
func TestWriteLeavesOutAnUnknownValueTypeQualifier(t *testing.T) {
	s, request := requestServer(t)
	for _, qualifier := range []string{"xsd:dateTime", "xsd:int", "Date", "xsd:", "xsd: date", "a:b:date", " ", "\u00a0date", "a\x00b"} {
		crh, cih := "crh1", []string{"h0", "h1"}
		if _, err := s.Write(context.Background(), []TItem{{ItemName: "Setpoint", Value: TValue{Value: 1}, ValueTypeQualifier: qualifier},
			{ItemName: "Commissioned", Value: TValue{Value: "P1D"}, ValueTypeQualifier: "s:duration"}}, &crh, &cih, "", nil); err != nil {
			t.Errorf("%q: %v", qualifier, err)
			continue
		}
		sent := request(t).Children[1].Children
		if want := map[string]string{"ItemName": "Setpoint", "ClientItemHandle": "h0"}; !reflect.DeepEqual(sent[0].Attrs, want) {
			t.Errorf("%q: expected the attributes %v, got %v", qualifier, want, sent[0].Attrs)
		}
		if value := sent[0].Children[0]; value.Type.Local != "int" || value.Text != "1" {
			t.Errorf("%q: expected the int 1, got %v %q", qualifier, value.Type, value.Text)
		}
		if got := sent[1].Attrs["ValueTypeQualifier"]; got != "xsd:duration" {
			t.Errorf("%q: expected the qualifier of the other item to be sent, got %q", qualifier, got)
		}
	}
}
