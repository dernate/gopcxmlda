package gopcxmlda

import (
	"context"
	"encoding/xml"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // for TestEndOfDayIsNextMidnight
)

const valueNamespaces = `xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" ` +
	`xmlns:xsd="http://www.w3.org/2001/XMLSchema" ` +
	`xmlns:ns1="http://opcfoundation.org/webservices/XMLDA/1.0/"`

func decodeValue(t *testing.T, doc string) (TValue, error) {
	t.Helper()
	var v TValue
	err := xml.Unmarshal([]byte(doc), &v)
	return v, err
}

// TestValueDecodesEveryScalarType pins down the Go type every supported scalar
// xsi:type is decoded into - the types callers type-assert Value.Value against.
func TestValueDecodesEveryScalarType(t *testing.T) {
	cases := []struct {
		xsiType, content string
		want             interface{}
	}{
		{"xsd:string", "Hello &amp; &lt;World&gt;", "Hello & <World>"},
		{"xsd:string", "", ""},
		{"xsd:base64Binary", "AQID", []byte{1, 2, 3}},
		{"xsd:base64Binary", "AQ\n ID", []byte{1, 2, 3}}, // whitespace is allowed inside
		{"xsd:base64Binary", "", []byte{}},
		{"xsd:duration", "P1Y2M3DT4H5M6.5S", "P1Y2M3DT4H5M6.5S"},
		{"xsd:duration", " -PT0.5S ", "-PT0.5S"},
		{"xsd:date", "2026-09-25", time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)},
		{"xsd:date", "2026-09-25+02:00", time.Date(2026, 9, 24, 22, 0, 0, 0, time.UTC)},
		{"xsd:time", "15:38:06.5", time.Date(0, 1, 1, 15, 38, 6, 500000000, time.UTC)},
		{"xsd:time", "15:38:06Z", time.Date(0, 1, 1, 15, 38, 6, 0, time.UTC)},
		{"xsd:QName", "xsd:unsignedInt", "xsd:unsignedInt"},
		{"xsd:boolean", "true", true},
		{"xsd:boolean", "0", false},
		{"xsd:int", "-2147483648", -2147483648},
		{"xsd:long", "9223372036854775807", int64(9223372036854775807)},
		{"xsd:unsignedLong", "18446744073709551615", uint64(18446744073709551615)},
		{"xsd:unsignedInt", "4294967295", uint64(4294967295)},
		{"xsd:short", "-32768", int16(-32768)},
		{"xsd:byte", "-128", int16(-128)},
		{"xsd:unsignedShort", "65535", uint16(65535)},
		{"xsd:unsignedByte", "255", uint16(255)},
		{"xsd:float", "1.5", float32(1.5)},
		{"xsd:double", "-2.25", -2.25},
		{"xsd:decimal", "12.125", 12.125},
		{"xsd:dateTime", "2026-09-25T15:38:06.025+02:00", time.Date(2026, 9, 25, 13, 38, 6, 25e6, time.UTC)},
	}
	for _, tc := range cases {
		t.Run(tc.xsiType+"/"+tc.content, func(t *testing.T) {
			v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="`+tc.xsiType+`">`+tc.content+`</Value>`)
			if err != nil {
				t.Fatal(err)
			}
			if want, ok := tc.want.(time.Time); ok {
				got, isTime := v.Value.(time.Time)
				if !isTime || !got.Equal(want) {
					t.Fatalf("expected %v, got %#v", want, v.Value)
				}
				return
			}
			if !reflect.DeepEqual(v.Value, tc.want) {
				t.Fatalf("expected %#v (%T), got %#v (%T)", tc.want, tc.want, v.Value, v.Value)
			}
		})
	}
}

func TestValueDecodesOPCQuality(t *testing.T) {
	v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="ns1:OPCQuality" VendorField="7" LimitField="low" QualityField="uncertain"/>`)
	if err != nil {
		t.Fatal(err)
	}
	want := TQuality{VendorField: "7", LimitField: "low", QualityField: "uncertain"}
	if v.Value != want {
		t.Fatalf("expected %+v, got %#v", want, v.Value)
	}
}

// TestValueDecodesEveryArrayType pins down the element Go type of every supported
// array type. Arrays are always decoded into []interface{}.
func TestValueDecodesEveryArrayType(t *testing.T) {
	cases := []struct {
		arrayType, element string
		values             []string
		want               []interface{}
	}{
		{"ArrayOfString", "string", []string{"a", ""}, []interface{}{"a", ""}},
		{"ArrayOfBoolean", "boolean", []string{"true", "false"}, []interface{}{true, false}},
		{"ArrayOfDateTime", "dateTime", []string{"2026-09-25T15:38:06Z"}, []interface{}{time.Date(2026, 9, 25, 15, 38, 6, 0, time.UTC)}},
		{"ArrayOfLong", "long", []string{"-1", "9223372036854775807"}, []interface{}{int64(-1), int64(9223372036854775807)}},
		{"ArrayOfInt", "int", []string{"-1", "2"}, []interface{}{-1, 2}},
		{"ArrayOfUnsignedLong", "unsignedLong", []string{"18446744073709551615"}, []interface{}{uint64(18446744073709551615)}},
		{"ArrayOfUnsignedInt", "unsignedInt", []string{"4294967295"}, []interface{}{uint(4294967295)}},
		{"ArrayOfShort", "short", []string{"-32768"}, []interface{}{int16(-32768)}},
		{"ArrayOfByte", "byte", []string{"-128", "127"}, []interface{}{int8(-128), int8(127)}},
		{"ArrayOfUnsignedShort", "unsignedShort", []string{"65535"}, []interface{}{uint16(65535)}},
		{"ArrayOfUnsignedByte", "unsignedByte", []string{"255"}, []interface{}{uint8(255)}},
		{"ArrayOfFloat", "float", []string{"1.5"}, []interface{}{float32(1.5)}},
		{"ArrayOfDouble", "double", []string{"-2.25", "0"}, []interface{}{-2.25, 0.0}},
		{"ArrayOfDecimal", "decimal", []string{"12.125"}, []interface{}{12.125}},
	}
	for _, tc := range cases {
		t.Run(tc.arrayType, func(t *testing.T) {
			doc := `<Value ` + valueNamespaces + ` xsi:type="ns1:` + tc.arrayType + `">`
			for _, value := range tc.values {
				doc += `<ns1:` + tc.element + `>` + value + `</ns1:` + tc.element + `>`
			}
			doc += `</Value>`
			v, err := decodeValue(t, doc)
			if err != nil {
				t.Fatal(err)
			}
			if v.Type != tc.arrayType || v.Namespace != "ns1" {
				t.Errorf("expected Type %q Namespace ns1, got Type %q Namespace %q", tc.arrayType, v.Type, v.Namespace)
			}
			if !reflect.DeepEqual(v.Value, tc.want) {
				t.Fatalf("expected %#v, got %#v", tc.want, v.Value)
			}
		})
	}
}

// TestValueDecodesArrayWithWhitespaceAndEmptyArray covers the pretty-printed form real
// servers send (whitespace between elements) and an empty array.
func TestValueDecodesArrayWithWhitespaceAndEmptyArray(t *testing.T) {
	v, err := decodeValue(t, "<Value "+valueNamespaces+" xsi:type=\"ns1:ArrayOfInt\">\n  <ns1:int>1</ns1:int>\n  <ns1:int>2</ns1:int>\n</Value>")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(v.Value, []interface{}{1, 2}) {
		t.Fatalf("expected [1 2], got %#v", v.Value)
	}

	v, err = decodeValue(t, `<Value `+valueNamespaces+` xsi:type="ns1:ArrayOfDouble"></Value>`)
	if err != nil {
		t.Fatal(err)
	}
	if v.Type != "ArrayOfDouble" || len(v.Value.([]interface{})) != 0 {
		t.Fatalf("expected an empty ArrayOfDouble, got %+v", v)
	}
}

// TestValueDecodeErrors pins down that malformed values produce an error instead of
// a silently wrong value (see the fail-fast note on doRequest).
func TestValueDecodeErrors(t *testing.T) {
	cases := map[string]string{
		"missing xsi:type":        `<Value>42</Value>`,
		"unknown scalar type":     `<Value ` + valueNamespaces + ` xsi:type="xsd:gYear">2026</Value>`,
		"unknown array type":      `<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfGYear"><ns1:gYear>2026</ns1:gYear></Value>`,
		"int with text content":   `<Value ` + valueNamespaces + ` xsi:type="xsd:int">abc</Value>`,
		"int out of range":        `<Value ` + valueNamespaces + ` xsi:type="xsd:short">40000</Value>`,
		"invalid boolean":         `<Value ` + valueNamespaces + ` xsi:type="xsd:boolean">yes</Value>`,
		"invalid dateTime":        `<Value ` + valueNamespaces + ` xsi:type="xsd:dateTime">yesterday</Value>`,
		"invalid date":            `<Value ` + valueNamespaces + ` xsi:type="xsd:date">25.09.2026</Value>`,
		"invalid time":            `<Value ` + valueNamespaces + ` xsi:type="xsd:time">3pm</Value>`,
		"invalid base64Binary":    `<Value ` + valueNamespaces + ` xsi:type="xsd:base64Binary">not*base64</Value>`,
		"invalid array element":   `<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfInt"><ns1:int>1</ns1:int><ns1:int>x</ns1:int></Value>`,
		"truncated array element": `<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfInt"><ns1:int>1</ns1:int>`,
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeValue(t, doc); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

// TestValueFindsTypeWithoutXsiNamespaceDeclaration covers the fallback for servers that
// emit a plain "type" attribute without resolving the xsi namespace.
func TestValueFindsTypeWithoutXsiNamespaceDeclaration(t *testing.T) {
	v, err := decodeValue(t, `<Value type="xsd:int">5</Value>`)
	if err != nil {
		t.Fatal(err)
	}
	if v.Value != 5 {
		t.Fatalf("expected 5, got %#v", v.Value)
	}
}

// TestWriteValueRoundTrip renders every Go type Write supports into the <Value>
// element Write would send, decodes that element again and checks the value survives.
// This ties the marshalling side (getOpcXmlDaType, xmlWriteValue) to the unmarshalling
// side (TValue.UnmarshalXML).
func TestWriteValueRoundTrip(t *testing.T) {
	ts := time.Date(2026, 9, 25, 15, 38, 6, 0, time.UTC)
	cases := []struct {
		in   interface{}
		want interface{}
	}{
		{true, true},
		{"text & <markup>", "text & <markup>"},
		{float32(1.5), float32(1.5)},
		{2.25, 2.25},
		{ts, ts},
		{time.Date(2026, 9, 25, 15, 38, 6, 123456789, time.FixedZone("CEST", 2*3600)),
			time.Date(2026, 9, 25, 13, 38, 6, 123456789, time.UTC)},
		{int8(-5), int16(-5)},
		{uint8(5), uint16(5)},
		{int16(-300), int16(-300)},
		{uint16(300), uint16(300)},
		{int64(-1 << 40), int64(-1 << 40)},
		{uint64(1 << 40), uint64(1 << 40)},
		{42, 42},
		{int32(-42), -42},
		{uint(42), uint64(42)},
		{uint32(42), uint64(42)},
		{[]bool{true, false}, []interface{}{true, false}},
		{[]string{"a", "b"}, []interface{}{"a", "b"}},
		{[]float32{1.5}, []interface{}{float32(1.5)}},
		{[]float64{1.5, -2}, []interface{}{1.5, -2.0}},
		{[]time.Time{ts}, []interface{}{ts}},
		{[]int8{-1}, []interface{}{int8(-1)}},
		{[]int16{-1}, []interface{}{int16(-1)}},
		{[]uint16{1}, []interface{}{uint16(1)}},
		{[]int64{-1}, []interface{}{int64(-1)}},
		{[]uint64{1}, []interface{}{uint64(1)}},
		{[]int{1, 2, 3}, []interface{}{1, 2, 3}},
		{[]uint{1}, []interface{}{uint(1)}},
		{[]byte{1, 2, 3}, []byte{1, 2, 3}},
	}
	valueElement := regexp.MustCompile(`<ns1:Value .*?</ns1:Value>`)
	for _, tc := range cases {
		t.Run(reflect.TypeOf(tc.in).String(), func(t *testing.T) {
			crh, handles := "crh1", []string{"h0"}
			payload, err := buildWritePayload(testServer(), "ns1", []TItem{{ItemName: "Item1", Value: TValue{Value: tc.in}}},
				&crh, &handles, nil)
			if err != nil {
				t.Fatal(err)
			}
			element := valueElement.FindString(payload)
			if element == "" {
				t.Fatalf("no Value element in payload: %s", payload)
			}
			// The payload declares xsi and ns1 on the envelope; re-declare them on the
			// extracted element so it can be decoded standalone.
			doc := `<ns1:Value ` + valueNamespaces + element[len(`<ns1:Value`):]
			v, err := decodeValue(t, doc)
			if err != nil {
				t.Fatalf("decoding %s: %v", element, err)
			}
			if want, ok := tc.want.(time.Time); ok {
				if got, isTime := v.Value.(time.Time); !isTime || !got.Equal(want) {
					t.Fatalf("expected %v, got %#v", want, v.Value)
				}
				return
			}
			if !reflect.DeepEqual(v.Value, tc.want) {
				t.Fatalf("expected %#v (%T), got %#v (%T) from %s", tc.want, tc.want, v.Value, v.Value, element)
			}
		})
	}
}

func TestGetOpcXmlDaTypeErrors(t *testing.T) {
	for name, value := range map[string]interface{}{
		"nil":                  nil,
		"struct":               struct{}{},
		"map":                  map[string]int{},
		"slice of unsupported": []complex64{1},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := getOpcXmlDaType(value); err == nil {
				t.Fatalf("expected an error for %T", value)
			}
		})
	}
	if typ, err := getOpcXmlDaType([]int{}); err != nil || typ != "ArrayOfInt" {
		t.Fatalf("expected an empty []int to map to ArrayOfInt, got %q, %v", typ, err)
	}
}

// FuzzValueUnmarshalXML ensures that no input - however malformed - makes value
// decoding panic; it may only return an error. The seed corpus runs as part of the
// normal test suite; `go test -fuzz=FuzzValueUnmarshalXML` explores further.
func FuzzValueUnmarshalXML(f *testing.F) {
	seeds := []string{
		`<Value ` + valueNamespaces + ` xsi:type="xsd:int">42</Value>`,
		`<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfDouble"><ns1:double>1</ns1:double></Value>`,
		`<Value ` + valueNamespaces + ` xsi:type="ns1:OPCQuality" QualityField="good"/>`,
		`<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfInt"><ns1:int>`,
		`<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfAnyType"><ns1:anyType xsi:nil="true"/></Value>`,
		`<Value xsi:nil="true"><a>`,
		`<Value xsi:type=":">x</Value>`,
		`<Value type="a:b:c"></Value>`,
		`<Value>`,
		``,
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, doc string) {
		var v TValue
		_ = xml.Unmarshal([]byte(doc), &v)
	})
}

// TestValueAcceptsUnprefixedXsiType covers the form the specification's own examples
// use: a type in the default namespace, without a prefix.
func TestValueAcceptsUnprefixedXsiType(t *testing.T) {
	const opcDefault = `xmlns="http://opcfoundation.org/webservices/XMLDA/1.0/" ` +
		`xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"`
	v, err := decodeValue(t, `<Value `+opcDefault+` xsi:type="ArrayOfInt"><int>-2147483648</int><int>0</int></Value>`)
	if err != nil {
		t.Fatal(err)
	}
	if v.Type != "ArrayOfInt" || v.Namespace != "" || !reflect.DeepEqual(v.Value, []interface{}{-2147483648, 0}) {
		t.Fatalf("unexpected value: %+v", v)
	}

	v, err = decodeValue(t, `<Value `+opcDefault+` xsi:type="string">plain</Value>`)
	if err != nil {
		t.Fatal(err)
	}
	if v.Type != "string" || v.Value != "plain" {
		t.Fatalf("unexpected value: %+v", v)
	}
}

// TestValueDecodesArrayOfAnyType uses the specification's example: mixed simple
// types plus a nested array.
func TestValueDecodesArrayOfAnyType(t *testing.T) {
	doc := `<Value xmlns="http://opcfoundation.org/webservices/XMLDA/1.0/" ` +
		`xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema" ` +
		`xsi:type="ArrayOfAnyType">
  <anyType xsi:type="xsd:byte">127</anyType>
  <anyType xsi:type="xsd:unsignedByte">255</anyType>
  <anyType xsi:type="xsd:string">Hello&lt;&gt;World</anyType>
  <anyType xsi:type="ArrayOfInt">
    <int>-2147483648</int>
    <int>0</int>
    <int>2147483647</int>
  </anyType>
  <anyType xsi:type="xsd:dateTime">2026-09-25T15:38:06</anyType>
</Value>`
	v, err := decodeValue(t, doc)
	if err != nil {
		t.Fatal(err)
	}
	want := []interface{}{
		int16(127), uint16(255), "Hello<>World",
		[]interface{}{-2147483648, 0, 2147483647},
		time.Date(2026, 9, 25, 15, 38, 6, 0, time.UTC),
	}
	if v.Type != "ArrayOfAnyType" || !reflect.DeepEqual(v.Value, want) {
		t.Fatalf("expected %#v, got %#v", want, v.Value)
	}

	v, err = decodeValue(t, `<Value `+valueNamespaces+` xsi:type="ns1:ArrayOfAnyType"></Value>`)
	if err != nil || len(v.Value.([]interface{})) != 0 {
		t.Fatalf("expected an empty ArrayOfAnyType, got %+v, %v", v, err)
	}

	if _, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="ns1:ArrayOfAnyType"><ns1:anyType>1</ns1:anyType></Value>`); err == nil {
		t.Fatal("expected an error for an ArrayOfAnyType element without xsi:type")
	}
}

// TestValueDecodesNil covers the null values the specification announces with xsi:nil
// (write-only items, items without a value yet, nillable ArrayOfAnyType elements): they
// decode to a nil Value - neither an error nor a made-up zero value.
func TestValueDecodesNil(t *testing.T) {
	cases := []struct {
		name, doc string
		want      TValue
	}{
		{"untyped", `<Value ` + valueNamespaces + ` xsi:nil="true"/>`, TValue{}},
		{"nil=1", `<Value ` + valueNamespaces + ` xsi:nil="1"></Value>`, TValue{}},
		{"nil with whitespace", `<Value ` + valueNamespaces + ` xsi:nil=" true&#10;"/>`, TValue{}},
		{"undeclared xsi prefix", `<Value xsi:nil="true"/>`, TValue{}},
		{"int", `<Value ` + valueNamespaces + ` xsi:type="xsd:int" xsi:nil="true"/>`, TValue{Type: "int", Namespace: "xsd"}},
		{"nil before type", `<Value ` + valueNamespaces + ` xsi:nil="true" xsi:type="xsd:boolean"/>`, TValue{Type: "boolean", Namespace: "xsd"}},
		{"string", `<Value ` + valueNamespaces + ` xsi:type="xsd:string" xsi:nil="true"/>`, TValue{Type: "string", Namespace: "xsd"}},
		{"dateTime", `<Value ` + valueNamespaces + ` xsi:type="xsd:dateTime" xsi:nil="true"/>`, TValue{Type: "dateTime", Namespace: "xsd"}},
		{"array", `<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfInt" xsi:nil="true"/>`, TValue{Type: "ArrayOfInt", Namespace: "ns1"}},
		{"nil=false", `<Value ` + valueNamespaces + ` xsi:type="xsd:int" xsi:nil="false">42</Value>`, TValue{Type: "int", Namespace: "xsd", Value: 42}},
		{"nil=0", `<Value ` + valueNamespaces + ` xsi:type="xsd:int" xsi:nil="0">42</Value>`, TValue{Type: "int", Namespace: "xsd", Value: 42}},
		{"ArrayOfAnyType elements", `<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfAnyType">` +
			`<ns1:anyType xsi:type="xsd:int">1</ns1:anyType><ns1:anyType xsi:nil="true"/>` +
			`<ns1:anyType xsi:type="xsd:int" xsi:nil="true"/><ns1:anyType xsi:type="xsd:string">a</ns1:anyType></Value>`,
			TValue{Type: "ArrayOfAnyType", Namespace: "ns1", Value: []interface{}{1, nil, nil, "a"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, err := decodeValue(t, tc.doc)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(v, tc.want) {
				t.Fatalf("expected %#v, got %#v", tc.want, v)
			}
		})
	}
	for _, doc := range []string{
		`<Value ` + valueNamespaces + `/>`,
		`<Value ` + valueNamespaces + ` xsi:nil="false"/>`,
	} {
		if _, err := decodeValue(t, doc); err == nil {
			t.Errorf("expected an error for a value with neither a type nor xsi:nil: %s", doc)
		}
	}
	// Only the xsi:nil attribute marks a null value. A type that merely is called "nil" is
	// an unknown type like any other, so that its content is not dropped silently.
	for _, doc := range []string{
		`<Value ` + valueNamespaces + ` xsi:type="xsi:nil"/>`,
		`<Value ` + valueNamespaces + ` xsi:type="xsd:nil">5</Value>`,
		`<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfAnyType"><ns1:anyType xsi:type="nil">5</ns1:anyType></Value>`,
	} {
		if _, err := decodeValue(t, doc); err == nil {
			t.Errorf("expected an error for the unknown type \"nil\": %s", doc)
		}
	}
}

// TestDateTimeWithoutOffsetIsUTC pins down that an xsd:dateTime without a zone
// designator - valid per XML Schema - is read as UTC everywhere a dateTime occurs:
// scalar values, array elements, item timestamps and reply times.
func TestDateTimeWithoutOffsetIsUTC(t *testing.T) {
	want := time.Date(2026, 9, 25, 15, 38, 6, 500000000, time.UTC)

	v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="xsd:dateTime">2026-09-25T15:38:06.5</Value>`)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.Value.(time.Time); !got.Equal(want) || got.Location() != time.UTC {
		t.Errorf("scalar: expected %v in UTC, got %v", want, got)
	}

	v, err = decodeValue(t, `<Value `+valueNamespaces+` xsi:type="ns1:ArrayOfDateTime"><ns1:dateTime> 2026-09-25T15:38:06.5 </ns1:dateTime></Value>`)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.Value.([]interface{})[0].(time.Time); !got.Equal(want) {
		t.Errorf("array: expected %v, got %v", want, got)
	}

	doc := `<Envelope><Body><ReadResponse>
<ReadResult ReplyTime="2026-09-25T15:38:06.5" RcvTime="2026-09-25T15:38:06.5+02:00" ServerState="running"/>
<RItemList><Items ItemName="a" Timestamp="2026-09-25T15:38:06.5"/><Items ItemName="b"/></RItemList>
</ReadResponse></Body></Envelope>`
	var r TRead
	if err := xml.Unmarshal([]byte(doc), &r); err != nil {
		t.Fatal(err)
	}
	result := r.Response.Result
	if !result.ReplyTime.Equal(want) || !result.ReceiveTime.Equal(want.Add(-2*time.Hour)) {
		t.Errorf("reply times: expected %v / %v, got %v / %v", want, want.Add(-2*time.Hour), result.ReplyTime, result.ReceiveTime)
	}
	if result.ServerState != "running" {
		t.Errorf("expected the other TBaseResult attributes to still decode, got %+v", result)
	}
	items := r.Response.ItemList.Items
	if !items[0].Timestamp.Equal(want) || items[0].ItemName != "a" {
		t.Errorf("item timestamp: expected %v, got %+v", want, items[0])
	}
	if !items[1].Timestamp.IsZero() {
		t.Errorf("expected a zero Timestamp when the attribute is absent, got %v", items[1].Timestamp)
	}

	var bad TRead
	badDoc := `<Envelope><Body><ReadResponse><RItemList><Items Timestamp="yesterday"/></RItemList></ReadResponse></Body></Envelope>`
	if err := xml.Unmarshal([]byte(badDoc), &bad); err == nil {
		t.Error("expected an error for an invalid Timestamp attribute")
	}
}

// TestValueTypeQualifierIsExposed covers the transmission the specification
// recommends for types .NET couldn't handle: a duration sent as string (and a date as
// dateTime), with ValueTypeQualifier naming the intended type.
func TestValueTypeQualifierIsExposed(t *testing.T) {
	doc := soapEnvelope(`<ReadResponse xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><RItemList>` +
		`<Items ItemName="Runtime" ValueTypeQualifier="xsd:duration"><Value xsi:type="xsd:string">P1DT2H</Value></Items>` +
		`<Items ItemName="Commissioned" ValueTypeQualifier="xsd:date"><Value xsi:type="xsd:dateTime">2026-09-25T00:00:00Z</Value></Items>` +
		`<Items ItemName="Power"><Value xsi:type="xsd:int">74</Value></Items>` +
		`</RItemList></ReadResponse>`)
	var read TRead
	if err := xml.Unmarshal([]byte(doc), &read); err != nil {
		t.Fatal(err)
	}
	items := read.Response.ItemList.Items
	if items[0].ValueTypeQualifier != "xsd:duration" || items[0].Value.Value != "P1DT2H" {
		t.Errorf("unexpected duration item: %+v", items[0])
	}
	if items[1].ValueTypeQualifier != "xsd:date" || !items[1].Value.Value.(time.Time).Equal(time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("unexpected date item: %+v", items[1])
	}
	if items[2].ValueTypeQualifier != "" {
		t.Errorf("expected no qualifier on a plain value, got %q", items[2].ValueTypeQualifier)
	}
}

// TestDecodedValueWritesBackInItsOwnType pins down what TestLiveWrite relies on: a
// value as returned by Read, written back unchanged (Type included), is sent in the
// item's own type and decodes to the same value again.
func TestDecodedValueWritesBackInItsOwnType(t *testing.T) {
	cases := []struct {
		doc, wantType string
	}{
		{`<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfUnsignedInt"><ns1:unsignedInt>0</ns1:unsignedInt><ns1:unsignedInt>7</ns1:unsignedInt></Value>`,
			`xsi:type="ns1:ArrayOfUnsignedInt"><ns1:unsignedInt>0</ns1:unsignedInt><ns1:unsignedInt>7</ns1:unsignedInt>`},
		{`<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfUnsignedShort"><ns1:unsignedShort>65535</ns1:unsignedShort></Value>`,
			`xsi:type="ns1:ArrayOfUnsignedShort"><ns1:unsignedShort>65535</ns1:unsignedShort>`},
		{`<Value ` + valueNamespaces + ` xsi:type="xsd:string">Run</Value>`, `xsi:type="xsd:string">Run<`},
		{`<Value ` + valueNamespaces + ` xsi:type="xsd:unsignedInt">4294967295</Value>`, `xsi:type="xsd:unsignedInt">4294967295<`},
		{`<Value ` + valueNamespaces + ` xsi:type="xsd:byte">-5</Value>`, `xsi:type="xsd:byte">-5<`},
		{`<Value ` + valueNamespaces + ` xsi:type="xsd:float">10.284486</Value>`, `xsi:type="xsd:float">10.284486<`},
		{`<Value ` + valueNamespaces + ` xsi:type="xsd:dateTime">2026-09-25T16:13:53.14Z</Value>`, `xsi:type="xsd:dateTime">2026-09-25T16:13:53.14Z<`},
	}
	valueElement := regexp.MustCompile(`<ns1:Value .*?</ns1:Value>`)
	for _, tc := range cases {
		read, err := decodeValue(t, tc.doc)
		if err != nil {
			t.Fatal(err)
		}
		crh, handles := "crh1", []string{"h0"}
		payload, err := buildWritePayload(testServer(), "ns1",
			[]TItem{{ItemName: "Item1", Value: TValue{Type: read.Type, Value: read.Value}}}, &crh, &handles, nil)
		if err != nil {
			t.Fatalf("%s: %v", read.Type, err)
		}
		if !strings.Contains(payload, tc.wantType) {
			t.Errorf("%s: expected %s in: %s", read.Type, tc.wantType, payload)
			continue
		}
		element := valueElement.FindString(payload)
		again, err := decodeValue(t, `<ns1:Value `+valueNamespaces+element[len(`<ns1:Value`):])
		if err != nil {
			t.Fatalf("%s: decoding the written value: %v", read.Type, err)
		}
		if !reflect.DeepEqual(again.Value, read.Value) && !isEqualTime(again.Value, read.Value) {
			t.Errorf("%s: expected %#v after the round trip, got %#v", read.Type, read.Value, again.Value)
		}
	}
}

func isEqualTime(a, b interface{}) bool {
	ta, okA := a.(time.Time)
	tb, okB := b.(time.Time)
	return okA && okB && ta.Equal(tb)
}

// TestArrayElementWritesBackAsScalar pins down what TestLiveWrite's OPC_WRITE_SCALAR
// mode sends: the first element of a read ArrayOfUnsignedInt, typed as the scalar
// element type with the XML Schema prefix.
func TestArrayElementWritesBackAsScalar(t *testing.T) {
	read, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="ns1:ArrayOfUnsignedInt"><ns1:unsignedInt>0</ns1:unsignedInt><ns1:unsignedInt>0</ns1:unsignedInt></Value>`)
	if err != nil {
		t.Fatal(err)
	}
	element := read.Value.([]interface{})[0]
	crh, handles := "crh1", []string{"h0"}
	payload, err := buildWritePayload(testServer(), "ns1",
		[]TItem{{ItemName: "Item1", Value: TValue{Type: "unsignedInt", Value: element}}}, &crh, &handles, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, `<ns1:Value xsi:type="xsd:unsignedInt">0</ns1:Value>`) {
		t.Fatalf("expected a scalar xsd:unsignedInt value, got: %s", payload)
	}
}

// writtenValue sends value with the public Write and returns the <Value> element the
// server received.
func writtenValue(t *testing.T, value TValue) string {
	t.Helper()
	body := writeRequestBody(t, []TItem{{ItemName: "Item1", Value: value}})
	element := regexp.MustCompile(`<ns1:Value .*?</ns1:Value>`).FindString(body)
	if element == "" {
		t.Fatalf("no Value element in: %s", body)
	}
	return element
}

// writeAndDecode sends value with the public Write and returns the content of the <Value>
// element the server received, along with what the library's own decoder reads from it.
func writeAndDecode(t *testing.T, value TValue) (string, TValue) {
	t.Helper()
	element := writtenValue(t, value)
	decoded, err := decodeValue(t, `<ns1:Value `+valueNamespaces+element[len(`<ns1:Value`):])
	if err != nil {
		t.Fatalf("decoding %s: %v", element, err)
	}
	return element, decoded
}

// TestWriteNamesArrayElementsAfterDeclaredType pins down that the elements of an array are
// named as the WSDL defines for the declared array type, whatever the Go element type: for
// values as returned by Read as well as for a type forced by the caller.
func TestWriteNamesArrayElementsAfterDeclaredType(t *testing.T) {
	ts := time.Date(2026, 9, 25, 15, 38, 6, 0, time.UTC)
	cases := []struct {
		arrayType, element string
		value              interface{}
		text               string
		want               interface{}
	}{
		{"ArrayOfByte", "byte", []int16{1}, "1", int8(1)},
		{"ArrayOfShort", "short", []int{1}, "1", int16(1)},
		{"ArrayOfUnsignedShort", "unsignedShort", []int{1}, "1", uint16(1)},
		{"ArrayOfInt", "int", []int64{1}, "1", 1},
		{"ArrayOfUnsignedInt", "unsignedInt", []uint64{1}, "1", uint(1)},
		{"ArrayOfLong", "long", []int{1}, "1", int64(1)},
		{"ArrayOfUnsignedLong", "unsignedLong", []int{1}, "1", uint64(1)},
		{"ArrayOfFloat", "float", []float64{1.5}, "1.5", float32(1.5)},
		{"ArrayOfDecimal", "decimal", []float64{1.5}, "1.5", 1.5},
		{"ArrayOfDecimal", "decimal", []interface{}{1.5}, "1.5", 1.5}, // as returned by Read
		{"ArrayOfDouble", "double", []float32{1.5}, "1.5", 1.5},
		{"ArrayOfBoolean", "boolean", []int{1}, "1", true},
		{"ArrayOfString", "string", []int{1}, "1", "1"},
		{"ArrayOfDateTime", "dateTime", []string{"2026-09-25T15:38:06Z"}, "2026-09-25T15:38:06Z", ts},
	}
	for _, tc := range cases {
		t.Run(tc.arrayType+"/"+reflect.TypeOf(tc.value).String(), func(t *testing.T) {
			element, decoded := writeAndDecode(t, TValue{Type: tc.arrayType, Value: tc.value})
			want := `<ns1:Value xsi:type="ns1:` + tc.arrayType + `"><ns1:` + tc.element + `>` + tc.text + `</ns1:` + tc.element + `></ns1:Value>`
			if element != want {
				t.Errorf("expected %s, got %s", want, element)
			}
			if !reflect.DeepEqual(decoded.Value, []interface{}{tc.want}) {
				t.Errorf("expected [%#v] after the round trip, got %#v", tc.want, decoded.Value)
			}
		})
	}
}

// TestWriteArrayOfAnyType pins down the structure the specification shows for an
// ArrayOfAnyType: <anyType> elements which each carry their own xsi:type, qualified like
// that of a top-level value, and which may be arrays themselves.
func TestWriteArrayOfAnyType(t *testing.T) {
	ts := time.Date(2026, 9, 25, 15, 38, 6, 0, time.UTC)
	const open, end = `<ns1:Value xsi:type="ns1:ArrayOfAnyType">`, `</ns1:Value>`
	cases := []struct {
		name  string
		value interface{}
		want  string
		again []interface{}
	}{
		{"scalars", []interface{}{1, "x<y", 2.5, true, ts, []byte{1, 2, 3}},
			`<ns1:anyType xsi:type="xsd:int">1</ns1:anyType>` +
				`<ns1:anyType xsi:type="xsd:string">x&lt;y</ns1:anyType>` +
				`<ns1:anyType xsi:type="xsd:double">2.5</ns1:anyType>` +
				`<ns1:anyType xsi:type="xsd:boolean">true</ns1:anyType>` +
				`<ns1:anyType xsi:type="xsd:dateTime">2026-09-25T15:38:06Z</ns1:anyType>` +
				`<ns1:anyType xsi:type="xsd:base64Binary">AQID</ns1:anyType>`,
			[]interface{}{1, "x<y", 2.5, true, ts, []byte{1, 2, 3}}},
		{"nested typed slice", []interface{}{"x", []int{2, 3}},
			`<ns1:anyType xsi:type="xsd:string">x</ns1:anyType>` +
				`<ns1:anyType xsi:type="ns1:ArrayOfInt"><ns1:int>2</ns1:int><ns1:int>3</ns1:int></ns1:anyType>`,
			[]interface{}{"x", []interface{}{2, 3}}},
		{"nested []interface{}", []interface{}{[]interface{}{1, []interface{}{"y"}}},
			`<ns1:anyType xsi:type="ns1:ArrayOfAnyType">` +
				`<ns1:anyType xsi:type="xsd:int">1</ns1:anyType>` +
				`<ns1:anyType xsi:type="ns1:ArrayOfAnyType"><ns1:anyType xsi:type="xsd:string">y</ns1:anyType></ns1:anyType>` +
				`</ns1:anyType>`,
			[]interface{}{[]interface{}{1, []interface{}{"y"}}}},
		{"typed slice", []int{1, 2},
			`<ns1:anyType xsi:type="xsd:int">1</ns1:anyType><ns1:anyType xsi:type="xsd:int">2</ns1:anyType>`,
			[]interface{}{1, 2}},
		{"empty", []interface{}{}, ``, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			element, decoded := writeAndDecode(t, TValue{Type: "ArrayOfAnyType", Value: tc.value})
			if want := open + tc.want + end; element != want {
				t.Errorf("expected %s, got %s", want, element)
			}
			if !reflect.DeepEqual(decoded.Value, tc.again) {
				t.Errorf("expected %#v after the round trip, got %#v", tc.again, decoded.Value)
			}
			// A value as returned by Read can be written back.
			if _, again := writeAndDecode(t, decoded); !reflect.DeepEqual(again, decoded) {
				t.Errorf("expected %#v after writing the read value back, got %#v", decoded, again)
			}
		})
	}
}

// TestWriteDateAndTimeForms pins down that a time.Time forced to the type date or time is
// written in the lexical form of that type, not as a dateTime, and that values read as
// date or time can be written back.
func TestWriteDateAndTimeForms(t *testing.T) {
	cest := time.FixedZone("CEST", 2*3600)
	cases := []struct {
		typ   string
		value time.Time
		text  string
		want  time.Time
	}{
		{"date", time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC), "2026-09-25Z", time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)},
		{"date", time.Date(2026, 9, 25, 0, 0, 0, 0, cest), "2026-09-25+02:00", time.Date(2026, 9, 25, 0, 0, 0, 0, cest)},
		{"date", time.Date(2026, 9, 25, 15, 38, 6, 0, time.UTC), "2026-09-25Z", time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)},
		{"time", time.Date(0, 1, 1, 15, 38, 6, 0, time.UTC), "15:38:06Z", time.Date(0, 1, 1, 15, 38, 6, 0, time.UTC)},
		{"time", time.Date(0, 1, 1, 15, 38, 6, 500000000, cest), "15:38:06.5+02:00", time.Date(0, 1, 1, 15, 38, 6, 500000000, cest)},
		{"time", time.Date(2026, 9, 25, 15, 38, 6, 0, time.UTC), "15:38:06Z", time.Date(0, 1, 1, 15, 38, 6, 0, time.UTC)},
		{"dateTime", time.Date(2026, 9, 25, 15, 38, 6, 0, cest), "2026-09-25T15:38:06+02:00", time.Date(2026, 9, 25, 15, 38, 6, 0, cest)},
	}
	for _, tc := range cases {
		t.Run(tc.typ+"/"+tc.text, func(t *testing.T) {
			element, decoded := writeAndDecode(t, TValue{Type: tc.typ, Value: tc.value})
			if want := `<ns1:Value xsi:type="xsd:` + tc.typ + `">` + tc.text + `</ns1:Value>`; element != want {
				t.Errorf("expected %s, got %s", want, element)
			}
			if !isEqualTime(decoded.Value, tc.want) {
				t.Errorf("expected %v after the round trip, got %#v", tc.want, decoded.Value)
			}
			if again, _ := writeAndDecode(t, decoded); again != element {
				t.Errorf("expected the read value to be written back as %s, got %s", element, again)
			}
		})
	}
}

// TestValueDecodesOPCQualityDefaults pins down that the attributes an OPCQuality value
// leaves out get their schema default, and that sent ones are kept as sent.
func TestValueDecodesOPCQualityDefaults(t *testing.T) {
	cases := []struct {
		attrs string
		want  TQuality
	}{
		{``, TQuality{QualityField: "good", LimitField: "none", VendorField: "0"}},
		{` QualityField="bad"`, TQuality{QualityField: "bad", LimitField: "none", VendorField: "0"}},
		{` LimitField="low"`, TQuality{QualityField: "good", LimitField: "low", VendorField: "0"}},
		{` VendorField="7"`, TQuality{QualityField: "good", LimitField: "none", VendorField: "7"}},
	}
	for _, tc := range cases {
		v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="ns1:OPCQuality"`+tc.attrs+`/>`)
		if err != nil {
			t.Fatal(err)
		}
		if v.Value != tc.want {
			t.Errorf("%q: expected %+v, got %#v", tc.attrs, tc.want, v.Value)
		}
	}
}

// numericAndBooleanTypes maps the scalar types whose lexical space doesn't contain the
// empty string to their array types.
var numericAndBooleanTypes = map[string]string{
	"boolean": "ArrayOfBoolean", "float": "ArrayOfFloat", "double": "ArrayOfDouble", "decimal": "ArrayOfDecimal",
	"long": "ArrayOfLong", "int": "ArrayOfInt", "short": "ArrayOfShort", "byte": "ArrayOfByte",
	"unsignedLong": "ArrayOfUnsignedLong", "unsignedInt": "ArrayOfUnsignedInt",
	"unsignedShort": "ArrayOfUnsignedShort", "unsignedByte": "ArrayOfUnsignedByte",
}

// TestValueRejectsEmptyNumbersAndBooleans pins down that an empty number or boolean is an
// error naming the type, not a 0 or false the server never sent.
func TestValueRejectsEmptyNumbersAndBooleans(t *testing.T) {
	open := func(typ string) string { return `<Value ` + valueNamespaces + ` xsi:type="` + typ + `">` }
	for typ, arrayType := range numericAndBooleanTypes {
		cases := map[string]struct{ doc, named string }{
			"empty":            {open("xsd:"+typ) + `</Value>`, typ},
			"whitespace":       {open("xsd:"+typ) + " \r\n\t </Value>", typ},
			"child element":    {open("xsd:"+typ) + `<int>5</int></Value>`, typ},
			"anyType element":  {open("ns1:ArrayOfAnyType") + `<anyType xsi:type="xsd:` + typ + `"/></Value>`, typ},
			"array element":    {open("ns1:"+arrayType) + `<` + typ + `></` + typ + `></Value>`, arrayType},
			"array whitespace": {open("ns1:"+arrayType) + `<` + typ + `> </` + typ + `></Value>`, arrayType},
			// Typed array elements are not nillable, and their Go values can't be null.
			"nil array element": {open("ns1:"+arrayType) + `<` + typ + ` xsi:nil="true"/></Value>`, arrayType},
		}
		for name, tc := range cases {
			t.Run(typ+"/"+name, func(t *testing.T) {
				v, err := decodeValue(t, tc.doc)
				if err == nil {
					t.Fatalf("expected an error, got %#v", v.Value)
				}
				if !strings.Contains(err.Error(), "empty") || !strings.Contains(err.Error(), tc.named) {
					t.Errorf("expected an error about an empty %s, got: %v", tc.named, err)
				}
			})
		}
	}

	// "TRUE" is no xsd:boolean, so this is not a null value.
	if v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="xsd:int" xsi:nil="TRUE"/>`); err == nil {
		t.Errorf("expected an error for an empty int with xsi:nil=\"TRUE\", got %#v", v.Value)
	}
}

// TestValueKeepsNullsAndEmptyStrings pins down what stays allowed next to
// TestValueRejectsEmptyNumbersAndBooleans.
func TestValueKeepsNullsAndEmptyStrings(t *testing.T) {
	for typ := range numericAndBooleanTypes {
		v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="xsd:`+typ+`" xsi:nil="true"/>`)
		if err != nil || v.Value != nil {
			t.Errorf("%s: expected a nil value, got %#v, %v", typ, v.Value, err)
		}
	}
	v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="ns1:ArrayOfString">`+
		`<string xsi:nil="true"/><string></string></Value>`)
	if err != nil || !reflect.DeepEqual(v.Value, []interface{}{"", ""}) {
		t.Errorf(`expected ["" ""], got %#v, %v`, v.Value, err)
	}
	v, err = decodeValue(t, `<Value `+valueNamespaces+` xsi:type="ns1:ArrayOfAnyType">`+
		`<anyType xsi:type="xsd:int" xsi:nil="true"/><anyType xsi:type="xsd:string"/></Value>`)
	if err != nil || !reflect.DeepEqual(v.Value, []interface{}{nil, ""}) {
		t.Errorf(`expected [nil ""], got %#v, %v`, v.Value, err)
	}
}

// decodeScalarAndElement decodes text once as a scalar of typ and once as the element of
// the typed array of that type, and calls check with each result.
func decodeScalarAndElement(t *testing.T, typ, text string, check func(t *testing.T, got interface{}, element bool, err error)) {
	t.Helper()
	t.Run(typ+"/"+text, func(t *testing.T) {
		v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="xsd:`+typ+`">`+text+`</Value>`)
		check(t, v.Value, false, err)
	})
	t.Run(numericAndBooleanTypes[typ]+"/"+text, func(t *testing.T) {
		v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="ns1:`+numericAndBooleanTypes[typ]+`">`+
			`<`+typ+`>`+text+`</`+typ+`></Value>`)
		var got interface{}
		if elements, ok := v.Value.([]interface{}); ok && len(elements) == 1 {
			got = elements[0]
		}
		check(t, got, true, err)
	})
}

func wantDecodeError(t *testing.T, got interface{}, _ bool, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("expected an error, got %#v", got)
	}
}

// TestValueRejectsGarbageNumbers pins down that text which is no number is an error for
// every numeric type, not the 0 a failed parse yields.
func TestValueRejectsGarbageNumbers(t *testing.T) {
	for _, typ := range []string{"byte", "short", "int", "long", "unsignedByte", "unsignedShort",
		"unsignedInt", "unsignedLong", "float", "double", "decimal"} {
		decodeScalarAndElement(t, typ, "abc", wantDecodeError)
		if strings.HasPrefix(typ, "unsigned") {
			decodeScalarAndElement(t, typ, "-1", wantDecodeError)
		}
	}
}

// TestValueNumberRanges pins down where a number is out of range. Some types are decoded
// into a wider Go type than their XML Schema type, and then accept what that holds.
func TestValueNumberRanges(t *testing.T) {
	for _, tc := range []struct{ typ, text string }{
		{"byte", "32768"}, {"byte", "-32769"},
		{"short", "32768"}, {"short", "-32769"},
		{"int", "9223372036854775808"}, {"long", "9223372036854775808"},
		{"unsignedByte", "65536"}, {"unsignedShort", "65536"},
		{"unsignedInt", "18446744073709551616"}, {"unsignedLong", "18446744073709551616"},
		{"float", "3.5e38"}, {"float", "-3.5e38"},
		{"double", "1e309"}, {"decimal", "1e309"},
	} {
		decodeScalarAndElement(t, tc.typ, tc.text, wantDecodeError)
	}

	// The elements of ArrayOfByte and ArrayOfUnsignedByte are 8 bits wide, unlike the
	// scalars.
	for _, tc := range []struct {
		typ, text string
		scalar    interface{}
	}{
		{"byte", "128", int16(128)},
		{"byte", "-129", int16(-129)},
		{"unsignedByte", "256", uint16(256)},
	} {
		decodeScalarAndElement(t, tc.typ, tc.text, func(t *testing.T, got interface{}, element bool, err error) {
			if element {
				wantDecodeError(t, got, element, err)
			} else if err != nil || got != tc.scalar {
				t.Errorf("expected %#v, got %#v, %v", tc.scalar, got, err)
			}
		})
	}

	type accepted struct {
		typ, text       string
		scalar, element interface{}
	}
	cases := []accepted{
		{"unsignedInt", "4294967295", uint64(4294967295), uint(4294967295)},
		{"float", "16777217", float32(16777216), float32(16777216)},
		{"double", "16777217", float64(16777217), float64(16777217)},
		{"double", "3.5e38", 3.5e38, 3.5e38},
		{"decimal", "3.5e38", 3.5e38, 3.5e38},
	}
	// int and uint, the Go types of int and ArrayOfUnsignedInt elements, are 64 bits wide
	// on 64-bit platforms only.
	if strconv.IntSize == 64 {
		wide := int64(2147483648)
		unsigned := uint64(4294967296)
		cases = append(cases,
			accepted{"int", "2147483648", int(wide), int(wide)},
			accepted{"unsignedInt", "4294967296", unsigned, uint(unsigned)})
	}
	for _, tc := range cases {
		decodeScalarAndElement(t, tc.typ, tc.text, func(t *testing.T, got interface{}, element bool, err error) {
			want := tc.scalar
			if element {
				want = tc.element
			}
			if err != nil || got != want {
				t.Errorf("expected %#v, got %#v, %v", want, got, err)
			}
		})
	}
}

// TestValueIntegersAreDecimal pins down that integers are read in base 10 only: neither
// prefixes nor digit separators count, and a leading zero doesn't make a number octal.
func TestValueIntegersAreDecimal(t *testing.T) {
	for typ, ten := range map[string][2]interface{}{ // the scalar and the element
		"byte":          {int16(10), int8(10)},
		"short":         {int16(10), int16(10)},
		"int":           {10, 10},
		"long":          {int64(10), int64(10)},
		"unsignedByte":  {uint16(10), uint8(10)},
		"unsignedShort": {uint16(10), uint16(10)},
		"unsignedInt":   {uint64(10), uint(10)},
		"unsignedLong":  {uint64(10), uint64(10)},
	} {
		decodeScalarAndElement(t, typ, "0x10", wantDecodeError)
		decodeScalarAndElement(t, typ, "1_000", wantDecodeError)
		decodeScalarAndElement(t, typ, "010", func(t *testing.T, got interface{}, element bool, err error) {
			want := ten[0]
			if element {
				want = ten[1]
			}
			if err != nil || got != want {
				t.Errorf("expected %#v, got %#v, %v", want, got, err)
			}
		})
	}
}

// TestEndOfDayIsNextMidnight checks that 24:00:00, which XML Schema Part 2 allows for the
// end of a day, is read as the first instant of the following day wherever a dateTime
// occurs, and exactly like the usual form of that instant.
func TestEndOfDayIsNextMidnight(t *testing.T) {
	// time.Parse uses time.Local for an offset that is in effect there. Its change to
	// summer time on 2026-03-29 must not shift the result. The import of time/tzdata makes
	// the zone available on a system without a time zone database, too.
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	local := time.Local
	time.Local = berlin
	defer func() { time.Local = local }()

	for _, tc := range []struct{ text, same string }{
		{"2026-03-01T24:00:00Z", "2026-03-02T00:00:00Z"},
		{"2026-03-01T24:00:00", "2026-03-02T00:00:00"},
		{"2026-03-01T24:00:00.0Z", "2026-03-02T00:00:00Z"},
		{"2026-03-01T24:00:00.000", "2026-03-02T00:00:00"},
		{"2026-03-01T24:00:00.000000000000-05:30", "2026-03-02T00:00:00-05:30"},
		{" 2026-03-01T24:00:00Z ", "2026-03-02T00:00:00Z"},
		{"2024-02-28T24:00:00Z", "2024-02-29T00:00:00Z"},
		{"2024-02-29T24:00:00Z", "2024-03-01T00:00:00Z"},
		{"2026-02-28T24:00:00Z", "2026-03-01T00:00:00Z"},
		{"2026-04-30T24:00:00Z", "2026-05-01T00:00:00Z"},
		{"2026-12-31T24:00:00+01:00", "2027-01-01T00:00:00+01:00"},
		{"2026-03-29T24:00:00+01:00", "2026-03-30T00:00:00+01:00"},
		{"2026-03-29T24:00:00+02:00", "2026-03-30T00:00:00+02:00"},
		{"2026-10-25T24:00:00+02:00", "2026-10-26T00:00:00+02:00"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			read := func(text string) []time.Time {
				t.Helper()
				var r TRead
				doc := soapEnvelope(`<ReadResponse ` + valueNamespaces + `><ReadResult ReplyTime="` + text + `" RcvTime="` + text + `"/><RItemList>` +
					`<Items Timestamp="` + text + `"><Value xsi:type="xsd:dateTime">` + text + `</Value></Items>` +
					`<Items><Value xsi:type="ns1:ArrayOfDateTime"><dateTime>` + text + `</dateTime></Value></Items>` +
					`</RItemList></ReadResponse>`)
				if err := xml.Unmarshal([]byte(doc), &r); err != nil {
					t.Fatal(err)
				}
				items := r.Response.ItemList.Items
				return []time.Time{r.Response.Result.ReplyTime, r.Response.Result.ReceiveTime, items[0].Timestamp,
					items[0].Value.Value.(time.Time), items[1].Value.Value.([]interface{})[0].(time.Time)}
			}
			want := read(tc.same)
			for i, got := range read(tc.text) {
				if !got.Equal(want[i]) || got.Format(time.RFC3339Nano) != want[i].Format(time.RFC3339Nano) {
					t.Errorf("time %d: expected %v, got %v", i, want[i], got)
				}
			}
		})
	}

	t.Run("last day of year 9999", func(t *testing.T) {
		v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="xsd:dateTime">9999-12-31T24:00:00Z</Value>`)
		if want := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC); err != nil || !isEqualTime(v.Value, want) {
			t.Errorf("expected %v, got %v, %v", want, v.Value, err)
		}
	})

	// A time has no day, so there it is the same as 00:00:00.
	for text, same := range map[string]string{
		"24:00:00": "00:00:00", "24:00:00Z": "00:00:00Z", "24:00:00.000+02:00": "00:00:00+02:00",
	} {
		t.Run("time/"+text, func(t *testing.T) {
			got, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="xsd:time">`+text+`</Value>`)
			if err != nil {
				t.Fatal(err)
			}
			want, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="xsd:time">`+same+`</Value>`)
			if err != nil {
				t.Fatal(err)
			}
			if !isEqualTime(got.Value, want.Value) || got.Value.(time.Time).Year() != 0 {
				t.Errorf("expected %v, got %v", want.Value, got.Value)
			}
		})
	}
}

// TestDateTimeForms pins down which other forms of dateTime, date and time are accepted,
// next to TestEndOfDayIsNextMidnight.
func TestDateTimeForms(t *testing.T) {
	zone := time.FixedZone("", -(3*3600 + 1800))
	for _, tc := range []struct {
		typ, text string
		want      time.Time // zero if the text is invalid
	}{
		{"dateTime", "2026-03-01T00:00:00Z", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
		{"dateTime", "2026-03-01T23:59:59Z", time.Date(2026, 3, 1, 23, 59, 59, 0, time.UTC)},
		{"dateTime", "2026-03-01T23:59:59.999999999", time.Date(2026, 3, 1, 23, 59, 59, 999999999, time.UTC)},
		{"dateTime", "2026-03-01T12:24:00Z", time.Date(2026, 3, 1, 12, 24, 0, 0, time.UTC)},
		{"dateTime", "2026-03-01T00:24:00", time.Date(2026, 3, 1, 0, 24, 0, 0, time.UTC)},
		{"dateTime", "2026-03-24T00:00:00-03:30", time.Date(2026, 3, 24, 0, 0, 0, 0, zone)},
		{"dateTime", "2024-02-29T00:00:00.000Z", time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC)},
		{"date", "2026-03-24", time.Date(2026, 3, 24, 0, 0, 0, 0, time.UTC)},
		{"date", "2026-03-24-03:30", time.Date(2026, 3, 24, 0, 0, 0, 0, zone)},
		{"time", "00:00:00", time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"time", "23:59:59.5-03:30", time.Date(0, 1, 1, 23, 59, 59, 5e8, zone)},
		{"time", "00:24:00Z", time.Date(0, 1, 1, 0, 24, 0, 0, time.UTC)},

		{typ: "dateTime", text: "2026-03-01T24:00:01Z"},
		{typ: "dateTime", text: "2026-03-01T24:01:00Z"},
		{typ: "dateTime", text: "2026-03-01T24:00:00.5Z"},
		{typ: "dateTime", text: "2026-03-01T24:00:00.05"},
		{typ: "dateTime", text: "2026-03-01T24:00:00.0.5"},
		{typ: "dateTime", text: "2026-03-01T24:00:00."},
		{typ: "dateTime", text: "2026-03-01T24:00:00,0"},
		{typ: "dateTime", text: "2026-03-01T25:00:00Z"},
		{typ: "dateTime", text: "2026-02-30T24:00:00Z"},
		{typ: "dateTime", text: "2026-13-01T24:00:00Z"},
		{typ: "dateTime", text: "2026-03-01T24:00:00+1:00"},
		{typ: "dateTime", text: "2026-03-01T24:00:00+99:00"},
		{typ: "dateTime", text: "2026-03-01T24:00:00T24:00:00"},
		{typ: "dateTime", text: "2026-03-01 24:00:00"},
		{typ: "dateTime", text: "2026-03-01T24:00"},
		{typ: "dateTime", text: "24:00:00"},
		{typ: "dateTime", text: ""},
		{typ: "date", text: "24:00:00"},
		{typ: "date", text: "2026-03-01T24:00:00"},
		{typ: "time", text: "24:00:01"},
		{typ: "time", text: "24:01:00"},
		{typ: "time", text: "24:00:00.5"},
		{typ: "time", text: "24:00:00.0.5"},
		{typ: "time", text: "25:00:00"},
		{typ: "time", text: "2026-03-01T24:00:00"},
		{typ: "time", text: "T24:00:00"},
		// Nothing may precede the time of day of an xsd:time.
		{typ: "time", text: "124:00:00"},
		{typ: "time", text: "-24:00:00"},
		{typ: "time", text: "2026-03-01 24:00:00"},
	} {
		t.Run(tc.typ+"/"+tc.text, func(t *testing.T) {
			v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="xsd:`+tc.typ+`">`+tc.text+`</Value>`)
			if tc.want.IsZero() {
				// The error quotes the text as sent.
				if err == nil || !strings.Contains(err.Error(), strconv.Quote(tc.text)+" is not a valid xsd:"+tc.typ) {
					t.Errorf("expected an error quoting the text, got %v, %v", v.Value, err)
				}
				return
			}
			if err != nil || !isEqualTime(v.Value, tc.want) {
				t.Errorf("expected %v, got %v, %v", tc.want, v.Value, err)
			}
		})
	}
}

// TestZoneOffsetRange checks that an offset is accepted from -14:00 to +14:00, the range of
// XML Schema Part 2, whatever the Go version: time.Parse accepts more, how much depends on
// the version.
func TestZoneOffsetRange(t *testing.T) {
	forms := []struct {
		typ, text string
		want      time.Time // with the clock reading of text, in UTC
	}{
		{"dateTime", "2026-03-01T12:30:00", time.Date(2026, 3, 1, 12, 30, 0, 0, time.UTC)},
		{"dateTime", "2026-03-01T12:30:00.25", time.Date(2026, 3, 1, 12, 30, 0, 25e7, time.UTC)},
		{"dateTime", "2026-03-01T24:00:00", time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)},
		{"dateTime", "2026-03-01T24:00:00.000", time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)},
		{"date", "2026-03-01", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
		{"time", "12:30:00", time.Date(0, 1, 1, 12, 30, 0, 0, time.UTC)},
		{"time", "12:30:00.25", time.Date(0, 1, 1, 12, 30, 0, 25e7, time.UTC)},
		{"time", "24:00:00", time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"time", "24:00:00.000", time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	accepted := map[string]int{ // the offset in minutes
		"": 0, "Z": 0, "+00:00": 0, "-00:00": 0, "+05:30": 330, "-05:00": -300,
		"+13:59": 839, "-13:59": -839, "+14:00": 840, "-14:00": -840,
	}
	rejected := []string{"+14:01", "-14:01", "-14:30", "+15:00", "-15:00", "+20:00", "+24:00", "+24:60", "+13:60", "-00:60", "+99:00", "-99:00"}

	for _, form := range forms {
		// Every text is decoded as a value and as an element of an array. Only dateTime has
		// an array type of its own.
		read := func(t *testing.T, text string, check func(got interface{}, err error)) {
			t.Helper()
			v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="xsd:`+form.typ+`">`+text+`</Value>`)
			check(v.Value, err)
			arrays := []string{`<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfAnyType"><anyType xsi:type="xsd:` + form.typ + `">` + text + `</anyType></Value>`}
			if form.typ == "dateTime" {
				arrays = append(arrays, `<Value `+valueNamespaces+` xsi:type="ns1:ArrayOfDateTime"><dateTime>`+text+`</dateTime></Value>`)
			}
			for _, doc := range arrays {
				v, err := decodeValue(t, doc)
				var got interface{}
				if elements, ok := v.Value.([]interface{}); ok && len(elements) == 1 {
					got = elements[0]
				}
				check(got, err)
			}
		}
		for zone, minutes := range accepted {
			text := form.text + zone
			t.Run(form.typ+"/"+text, func(t *testing.T) {
				want := form.want.Add(-time.Duration(minutes) * time.Minute)
				read(t, text, func(got interface{}, err error) {
					t.Helper()
					if err != nil || !isEqualTime(got, want) {
						t.Errorf("expected %v, got %v, %v", want, got, err)
						return
					}
					if _, offset := got.(time.Time).Zone(); offset != minutes*60 {
						t.Errorf("expected an offset of %d minutes, got %d seconds", minutes, offset)
					}
				})
			})
		}
		for _, zone := range rejected {
			text := form.text + zone
			t.Run(form.typ+"/"+text, func(t *testing.T) {
				read(t, text, func(got interface{}, err error) {
					t.Helper()
					if err == nil || !strings.Contains(err.Error(), "gopcxmlda: "+strconv.Quote(text)+" is not a valid xsd:"+form.typ) {
						t.Errorf("expected an error quoting the text, got %v, %v", got, err)
					}
				})
			})
		}
	}
}

// TestReadRejectsZoneOffsetOutOfRange checks that an offset XML Schema doesn't allow in any
// of the dateTime attributes of a response discards the whole response.
func TestReadRejectsZoneOffsetOutOfRange(t *testing.T) {
	const valid, invalid = "2026-03-01T12:30:00+14:00", "2026-03-01T12:30:00+15:00"
	for name, times := range map[string][3]string{
		"valid":     {valid, valid, valid},
		"ReplyTime": {invalid, valid, valid},
		"RcvTime":   {valid, invalid, valid},
		"Timestamp": {valid, valid, invalid},
	} {
		t.Run(name, func(t *testing.T) {
			s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(soapEnvelope(`<ReadResponse ` + valueNamespaces + `>` +
					`<ReadResult ReplyTime="` + times[0] + `" RcvTime="` + times[1] + `"/><RItemList>` +
					`<Items ItemName="Plant/First"><Value xsi:type="xsd:int">1</Value></Items>` +
					`<Items ItemName="Plant/Second" Timestamp="` + times[2] + `"><Value xsi:type="xsd:int">2</Value></Items>` +
					`</RItemList></ReadResponse>`)))
			})
			defer ts.Close()
			requestHandle, itemHandles := "r", []string{"1", "2"}
			got, err := s.Read(context.Background(), []TItem{{ItemName: "Plant/First"}, {ItemName: "Plant/Second"}},
				&requestHandle, &itemHandles, "", nil)
			if name == "valid" {
				if err != nil || len(got.Response.ItemList.Items) != 2 {
					t.Errorf("expected both items, got %+v, %v", got, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), strconv.Quote(invalid)+" is not a valid xsd:dateTime") {
				t.Errorf("expected an error quoting the text, got: %v", err)
			}
			if !reflect.DeepEqual(got, TRead{}) {
				t.Errorf("expected no response, got %+v", got)
			}
		})
	}
}

// TestXsiTypeIgnoresSurroundingWhitespace checks that whitespace around an xsi:type, which
// XML Schema collapses for a QName, is not part of the type or its prefix.
func TestXsiTypeIgnoresSurroundingWhitespace(t *testing.T) {
	for name, tc := range map[string]struct {
		xsiType, content string
		want             TValue
	}{
		"trailing space":      {"xsd:int ", "5", TValue{Type: "int", Namespace: "xsd", Value: 5}},
		"trailing line break": {"xsd:int\r\n", "5", TValue{Type: "int", Namespace: "xsd", Value: 5}},
		"character reference": {"xsd:int&#13;&#10;", "5", TValue{Type: "int", Namespace: "xsd", Value: 5}},
		"leading space":       {" xsd:int", "5", TValue{Type: "int", Namespace: "xsd", Value: 5}},
		"leading tab":         {"\txsd:int", "5", TValue{Type: "int", Namespace: "xsd", Value: 5}},
		"unprefixed":          {" string\n", "a", TValue{Type: "string", Value: "a"}},
		"undeclared prefix":   {" x:int ", "5", TValue{Type: "int", Namespace: "x", Value: 5}},
		"null value":          {" xsd:int ", "", TValue{Type: "int", Namespace: "xsd"}},
		"array": {" ns1:ArrayOfInt ", "<int>1</int><int>2</int>",
			TValue{Type: "ArrayOfInt", Namespace: "ns1", Value: []interface{}{1, 2}}},
		"ArrayOfAnyType elements": {" ns1:ArrayOfAnyType ", `<anyType xsi:type="xsd:int ">1</anyType><anyType xsi:type="&#10; ns1:ArrayOfInt">` +
			`<int>2</int></anyType>`, TValue{Type: "ArrayOfAnyType", Namespace: "ns1", Value: []interface{}{1, []interface{}{2}}}},
	} {
		t.Run(name, func(t *testing.T) {
			nilAttr := ""
			if tc.want.Value == nil {
				nilAttr = ` xsi:nil="true"`
			}
			v, err := decodeValue(t, `<Value `+valueNamespaces+nilAttr+` xsi:type="`+tc.xsiType+`">`+tc.content+`</Value>`)
			if err != nil || !reflect.DeepEqual(v, tc.want) {
				t.Errorf("expected %#v, got %#v, %v", tc.want, v, err)
			}
		})
	}

	// Whitespace inside the name is kept, in the prefix as well as in the type. The prefix
	// isn't checked, and neither is the type of a null value, so these are accepted.
	for _, tc := range []struct {
		attrs, content string
		want           TValue
	}{
		{`xsi:type="xsd :int"`, "5", TValue{Type: "int", Namespace: "xsd ", Value: 5}},
		{`xsi:type=" xsd :int "`, "5", TValue{Type: "int", Namespace: "xsd ", Value: 5}},
		{`xsi:type="xsd :int" xsi:nil="true"`, "", TValue{Type: "int", Namespace: "xsd "}},
		{`xsi:type="xsd: int" xsi:nil="true"`, "", TValue{Type: " int", Namespace: "xsd"}},
	} {
		t.Run("inside/"+tc.attrs, func(t *testing.T) {
			v, err := decodeValue(t, `<Value `+valueNamespaces+` `+tc.attrs+`>`+tc.content+`</Value>`)
			if err != nil || !reflect.DeepEqual(v, tc.want) {
				t.Errorf("expected %#v, got %#v, %v", tc.want, v, err)
			}
		})
	}
	if _, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="xsd: int">5</Value>`); err == nil || err.Error() != "unknown type:  int" {
		t.Errorf(`expected the unknown type " int", got: %v`, err)
	}

	// Only surrounding XML whitespace is ignored; a no-break space is none.
	for _, xsiType := range []string{"xsd:&#10;int", "xsd : int", "xsd:in t", " ", " : ", "xsd: ",
		"xsd:int&#160;", " xsd:gYear "} {
		t.Run("rejected/"+xsiType, func(t *testing.T) {
			if v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="`+xsiType+`">5</Value>`); err == nil {
				t.Errorf("expected an error, got %#v", v)
			}
		})
	}
}

// TestXsiAttributesTakePrecedence checks which of several attributes called type or nil
// counts: the one in the xsi namespace, wherever it stands. The other one is a vendor's own
// and must not decide how a value is read, or whether there is one.
func TestXsiAttributesTakePrecedence(t *testing.T) {
	five := TValue{Type: "int", Namespace: "xsd", Value: 5}
	null := TValue{Type: "int", Namespace: "xsd"}
	for attrs, want := range map[string]TValue{
		`type="xsd:string" xsi:type="xsd:int"`:                five,
		`xsi:type="xsd:int" type="xsd:string"`:                five,
		`xsi:type="xsd:int" nil="true" xsi:nil="false"`:       five,
		`xsi:type="xsd:int" xsi:nil="false" nil="true"`:       five,
		`xsi:type="xsd:int" nil="false" xsi:nil="true"`:       null,
		`xsi:type="xsd:int" xsi:nil="true" nil="false"`:       null,
		`xsi:type="xsd:int" ns1:nil="false" xsi:nil=" 1&#9;"`: null,
	} {
		v, err := decodeValue(t, `<Value `+valueNamespaces+` `+attrs+`>5</Value>`)
		if err != nil || !reflect.DeepEqual(v, want) {
			t.Errorf("%s: expected %#v, got %#v, %v", attrs, want, v, err)
		}
	}
}

// TestNullValueReplacesAnEarlierOne checks that a null value leaves nothing behind of what a
// TValue held before, e.g. if a caller decodes into the same one again.
func TestNullValueReplacesAnEarlierOne(t *testing.T) {
	for attrs, want := range map[string]TValue{
		`xsi:nil="true"`:                       {},
		`xsi:nil="true" xsi:type="xsd:double"`: {Type: "double", Namespace: "xsd"},
	} {
		v := TValue{Type: "int", Namespace: "ns1", Value: 5}
		err := xml.Unmarshal([]byte(`<Value `+valueNamespaces+` `+attrs+`/>`), &v)
		if err != nil || !reflect.DeepEqual(v, want) {
			t.Errorf("%s: expected %#v, got %#v, %v", attrs, want, v, err)
		}
	}
}

// TestValueRejectsMalformedXsiType checks that an xsi:type that is no QName is an error,
// also on a null value, whose type is otherwise not checked.
func TestValueRejectsMalformedXsiType(t *testing.T) {
	for _, xsiType := range []string{"", ":", "xsd:", "a:b:c", "xsd:int:"} {
		for _, isNil := range []string{"", ` xsi:nil="true"`} {
			v, err := decodeValue(t, `<Value `+valueNamespaces+isNil+` xsi:type="`+xsiType+`"/>`)
			if err == nil || !strings.Contains(err.Error(), "xsi:type") {
				t.Errorf("xsi:type=%q%s: expected an error about the xsi:type, got %#v, %v", xsiType, isNil, v, err)
			}
		}
	}
	if _, err := decodeValue(t, `<Value>5</Value>`); err == nil || !strings.Contains(err.Error(), "xsi:type") {
		t.Errorf("expected an error about the missing xsi:type, got: %v", err)
	}
}

// TestArrayRejectsInvalidDateTimeElement checks that an element that is no xsd:dateTime
// fails the array instead of becoming the zero time. TestValueRejectsGarbageNumbers has the
// other types whose elements can be invalid.
func TestArrayRejectsInvalidDateTimeElement(t *testing.T) {
	for _, element := range []string{"yesterday", ""} {
		v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="ns1:ArrayOfDateTime">`+
			`<dateTime>2026-09-25T12:00:00Z</dateTime><dateTime>`+element+`</dateTime></Value>`)
		if err == nil || !strings.Contains(err.Error(), strconv.Quote(element)) {
			t.Errorf("%q: expected an error quoting the element, got %#v, %v", element, v.Value, err)
		}
	}
}

// TestDateTimeAndBinaryValuesIgnoreWhitespace checks the whitespace that XML Schema Part 2
// takes away before it looks at a date, a time or a dateTime (whiteSpace is "collapse"), and
// that it allows anywhere in a base64Binary, e.g. for line breaks.
func TestDateTimeAndBinaryValuesIgnoreWhitespace(t *testing.T) {
	for _, tc := range []struct {
		typ, text string
		want      interface{}
	}{
		{"dateTime", "\n\t 2026-09-25T12:00:00Z \n", time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)},
		{"date", "\n\t 2026-09-25 \n", time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)},
		{"time", "\n\t 12:30:00 \n", time.Date(0, 1, 1, 12, 30, 0, 0, time.UTC)},
		{"base64Binary", "\n\tAQ ID\t\n\tBA==&#13;\n", []byte{1, 2, 3, 4}},
	} {
		v, err := decodeValue(t, `<Value `+valueNamespaces+` xsi:type="xsd:`+tc.typ+`">`+tc.text+`</Value>`)
		if err != nil || !reflect.DeepEqual(v.Value, tc.want) && !isEqualTime(v.Value, tc.want) {
			t.Errorf("%s: expected %v, got %#v, %v", tc.typ, tc.want, v.Value, err)
		}
	}
}

// TestTimeFormsOfTimeParse pins down the two forms of a dateTime and time that XML Schema
// doesn't allow, but time.Parse and therefore the decoder do, see "Limits and deliberate
// choices" in the README: a comma before the fraction of a second, and an hour of one digit.
// If this fails with a new Go version, time.Parse has changed.
func TestTimeFormsOfTimeParse(t *testing.T) {
	for _, tc := range []struct {
		typ, text, strict string
	}{
		{"time", "05:00:00,5", "05:00:00.5"},
		{"time", "05:00:00,25+02:00", "05:00:00.25+02:00"},
		{"time", "5:00:00", "05:00:00"},
		{"time", "5:00:00,5Z", "05:00:00.5Z"},
		{"dateTime", "2026-09-25T05:00:00,5", "2026-09-25T05:00:00.5"},
		{"dateTime", "2026-09-25T05:00:00,25+02:00", "2026-09-25T05:00:00.25+02:00"},
		{"dateTime", "2026-09-25T5:00:00", "2026-09-25T05:00:00"},
		{"dateTime", "2026-09-25T5:00:00Z", "2026-09-25T05:00:00Z"},
	} {
		start := `<Value ` + valueNamespaces + ` xsi:type="xsd:` + tc.typ + `">`
		got, err := decodeValue(t, start+tc.text+`</Value>`)
		want, strictErr := decodeValue(t, start+tc.strict+`</Value>`)
		if err != nil || strictErr != nil {
			t.Errorf("%s %q: %v, %v", tc.typ, tc.text, err, strictErr)
			continue
		}
		if !reflect.DeepEqual(asComparable(got.Value), asComparable(want.Value)) {
			t.Errorf("%s %q: expected %v, got %v", tc.typ, tc.text, want.Value, got.Value)
		}
	}
}
