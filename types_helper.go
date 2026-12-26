package gopcxmlda

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// xsiNamespace is the standard XML Schema Instance namespace URI that xsi:type is
// defined in.
const xsiNamespace = "http://www.w3.org/2001/XMLSchema-instance"

// maxValueDepth is the number of levels a value may nest: a <Value> is the first level,
// the elements of an ArrayOfAnyType are one level below it. Real OPC values nest one or
// two. Decoding recurses once per level, so without a limit a response could overflow
// the goroutine stack - a fatal error that no caller can recover from. Writing has the same
// limit, so that what is sent can be read back. It stops a slice that contains itself, too,
// as an ArrayOfAnyType; for every other type, see hasOwnText.
const maxValueDepth = 64

// findTypeAttr locates the xsi:type attribute among attrs by name, rather than
// assuming it is always the first attribute on the element. Attribute order is not
// semantically significant in XML, so relying on positional order (e.g. attrs[0])
// breaks as soon as a server emits any other attribute (including a locally-scoped
// xmlns declaration) before xsi:type. Prefers an attribute explicitly in the xsi
// namespace, falling back to any attribute simply named "type" for servers that
// don't resolve the namespace as expected.
func findTypeAttr(attrs []xml.Attr) *xml.Attr {
	var fallback *xml.Attr
	for i := range attrs {
		if attrs[i].Name.Local != "type" {
			continue
		}
		if attrs[i].Name.Space == xsiNamespace {
			return &attrs[i]
		}
		if fallback == nil {
			fallback = &attrs[i]
		}
	}
	return fallback
}

// isNilElement reports whether attrs mark the element as null, i.e. carry xsi:nil with
// the xsd:boolean value true. The attribute is located like xsi:type in findTypeAttr:
// preferably in the xsi namespace, otherwise by its local name.
func isNilElement(attrs []xml.Attr) bool {
	var value string
	found := false
	for _, attr := range attrs {
		if attr.Name.Local != "nil" {
			continue
		}
		if attr.Name.Space == xsiNamespace {
			value = attr.Value
			break
		}
		if !found {
			value, found = attr.Value, true
		}
	}
	value = strings.TrimSpace(value)
	return value == "true" || value == "1"
}

// UnmarshalXML Helper function to unmarshal XML into a TValue struct. A value that nests
// more than 64 levels deep is an error.
func (v *TValue) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	return v.unmarshalAtDepth(d, start, 1)
}

// unmarshalAtDepth decodes a value at the given nesting level, see maxValueDepth.
// The tipping point for this function is the switch statement that handles
// either single or array values.
// Array values are handled by the decodeArrayOf function, whereas single values
// are handled by the switch statement that handles the different types.
// A null value (xsi:nil="true") is not decoded at all: Value stays nil. Otherwise a missing
// xsi:type and an empty number, boolean, dateTime, date or time are errors. If the element
// is empty, that error is an emptyValueError, to which only resultValue makes an exception.
func (v *TValue) unmarshalAtDepth(d *xml.Decoder, start xml.StartElement, depth int) error {
	if depth > maxValueDepth {
		return fmt.Errorf("gopcxmlda: value nests more than %d levels deep", maxValueDepth)
	}
	isNil := isNilElement(start.Attr)
	typeAttr := findTypeAttr(start.Attr)
	if typeAttr == nil {
		if isNil {
			v.Type, v.Namespace, v.Value = "", "", nil
			return d.Skip()
		}
		v.Type, v.Namespace = "", ""
		missing := fmt.Sprintf("gopcxmlda: missing xsi:type attribute on <%s> element", start.Name.Local)
		if text, hasChildren, err := decodeText(d, &start); err == nil && text == "" && !hasChildren {
			return emptyValueError(missing)
		}
		return errors.New(missing)
	}
	// xsi:type is a QName. It is usually prefixed ("xsd:int", "ns1:ArrayOfDouble"), but
	// may also be unprefixed when the type is in the default namespace - the form the
	// specification's own examples use (xsi:type="ArrayOfInt"). Namespace then stays
	// empty. Whitespace around a QName is not part of it: its whitespace facet in XML Schema
	// Part 2 is "collapse".
	qname := strings.Trim(typeAttr.Value, xmlWhitespace)
	prefix, local, hasPrefix := strings.Cut(qname, ":")
	if !hasPrefix {
		prefix, local = "", qname
	}
	if local == "" || strings.Contains(local, ":") {
		return fmt.Errorf("gopcxmlda: unexpected xsi:type attribute %q on <%s> element", typeAttr.Value, start.Name.Local)
	}
	v.Namespace = prefix
	v.Type = local
	if isNil {
		v.Value = nil
		return d.Skip()
	}
	switch v.Type {
	case "string", "QName":
		var data string
		if err := d.DecodeElement(&data, &start); err != nil {
			return err
		}
		v.Value = data
	case "base64Binary":
		var data string
		if err := d.DecodeElement(&data, &start); err != nil {
			return err
		}
		decoded, err := decodeBase64Binary(data)
		if err != nil {
			return err
		}
		v.Value = decoded
	case "duration":
		// Kept in its lexical form ("P1DT2H"): time.Duration can't represent years and
		// months exactly, and a string is what the specification maps duration to
		// (VT_BSTR) - and how it recommends transmitting it in the first place.
		var data string
		if err := d.DecodeElement(&data, &start); err != nil {
			return err
		}
		v.Value = strings.TrimSpace(data)
	case "boolean":
		var data bool
		if err := decodeNumberOrBool(d, &start, v.Type+" value", &data); err != nil {
			return err
		}
		v.Value = data
	case "dateTime", "date", "time":
		text, hasChildren, err := decodeText(d, &start)
		if err != nil {
			return err
		}
		var parsed time.Time
		if v.Type == "dateTime" {
			parsed, err = parseXsdDateTime(text)
		} else {
			parsed, err = parseXsdDateOrTime(v.Type, text)
		}
		if err != nil && text == "" && !hasChildren {
			return emptyValueError(err.Error())
		}
		if err != nil {
			return err
		}
		v.Value = parsed
	case "int":
		var data int
		if err := decodeNumberOrBool(d, &start, v.Type+" value", &data); err != nil {
			return err
		}
		v.Value = data
	case "long":
		var data int64
		if err := decodeNumberOrBool(d, &start, v.Type+" value", &data); err != nil {
			return err
		}
		v.Value = data
	case "unsignedLong", "unsignedInt":
		var data uint64
		if err := decodeNumberOrBool(d, &start, v.Type+" value", &data); err != nil {
			return err
		}
		v.Value = data
	case "short", "byte":
		var data int16
		if err := decodeNumberOrBool(d, &start, v.Type+" value", &data); err != nil {
			return err
		}
		v.Value = data
	case "unsignedShort", "unsignedByte":
		var data uint16
		if err := decodeNumberOrBool(d, &start, v.Type+" value", &data); err != nil {
			return err
		}
		v.Value = data
	case "float":
		var data float32
		if err := decodeNumberOrBool(d, &start, v.Type+" value", &data); err != nil {
			return err
		}
		v.Value = data
	case "double", "decimal":
		var data float64
		if err := decodeNumberOrBool(d, &start, v.Type+" value", &data); err != nil {
			return err
		}
		v.Value = data
	case "OPCQuality": // used at GetProperties
		var data TQuality
		if err := d.DecodeElement(&data, &start); err != nil {
			return err
		}
		v.Value = data
	default:
		switch v.Type {
		case "ArrayOfString", "ArrayOfBoolean", "ArrayOfDateTime", "ArrayOfLong", "ArrayOfInt", "ArrayOfUnsignedLong", "ArrayOfUnsignedInt", "ArrayOfShort", "ArrayOfByte", "ArrayOfUnsignedShort", "ArrayOfUnsignedByte", "ArrayOfFloat", "ArrayOfDouble", "ArrayOfDecimal":
			return v.decodeArrayOf(d, &start)
		case "ArrayOfAnyType":
			return v.decodeArrayOfAnyType(d, &start, depth)
		default:
			return fmt.Errorf("unknown type: %s", v.Type)
		}
	}
	return nil
}

// resultValue decodes the <Value> of an item or property into value. If failed is set, i.e.
// the item has an error code, an empty number, boolean, dateTime, date or time and an empty
// <Value> without a type are no value, like xsi:nil="true", instead of an error: the server
// has already said that there is no usable one. It is only used while decoding, so that
// TValue needs no field for this.
type resultValue struct {
	value  *TValue
	failed bool
}

func (r *resultValue) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	err := r.value.UnmarshalXML(d, start)
	var empty emptyValueError
	// An array with an empty element does have content, so it stays an error.
	if r.failed && errors.As(err, &empty) && !strings.HasPrefix(r.value.Type, "ArrayOf") {
		r.value.Value = nil
		return nil
	}
	return err
}

// hasErrorCode reports whether attrs, those of an item or property, hold a ResultID that
// ItemResult.Failed takes for an error code. An empty ResultID counts as none, as in
// ItemResults. If there are several, the last one counts, as for encoding/xml.
func hasErrorCode(attrs []xml.Attr) bool {
	resultID := ""
	for _, attr := range attrs {
		if attr.Name.Local == "ResultID" {
			resultID = attr.Value
		}
	}
	return resultID != "" && ItemResult{ResultID: resultID}.Failed()
}

// Helper function to decode array values into a TValue struct.
func (v *TValue) decodeArrayOf(d *xml.Decoder, start *xml.StartElement) error {
	var tempSlice []interface{}
	for {
		t, err := d.Token()
		if err != nil {
			return fmt.Errorf("gopcxmlda: error decoding %s: %w", v.Type, err)
		}

		switch se := t.(type) {
		case xml.StartElement:
			var value interface{}

			switch v.Type {
			case "ArrayOfString", "ArrayOfQName":
				var s string
				err := d.DecodeElement(&s, &se)
				if err != nil {
					return err
				}
				value = s
			case "ArrayOfBoolean":
				var b bool
				err := decodeNumberOrBool(d, &se, v.Type+" element", &b)
				if err != nil {
					return err
				}
				value = b
			case "ArrayOfDateTime":
				var t xsdDateTime
				err := d.DecodeElement(&t, &se)
				if err != nil {
					return err
				}
				value = time.Time(t)
			case "ArrayOfLong":
				var l int64
				err := decodeNumberOrBool(d, &se, v.Type+" element", &l)
				if err != nil {
					return err
				}
				value = l
			case "ArrayOfInt":
				var i int
				err := decodeNumberOrBool(d, &se, v.Type+" element", &i)
				if err != nil {
					return err
				}
				value = i
			case "ArrayOfUnsignedLong":
				var l uint64
				err := decodeNumberOrBool(d, &se, v.Type+" element", &l)
				if err != nil {
					return err
				}
				value = l
			case "ArrayOfUnsignedInt":
				var i uint
				err := decodeNumberOrBool(d, &se, v.Type+" element", &i)
				if err != nil {
					return err
				}
				value = i
			case "ArrayOfShort":
				var s int16
				err := decodeNumberOrBool(d, &se, v.Type+" element", &s)
				if err != nil {
					return err
				}
				value = s
			case "ArrayOfByte":
				var b int8
				err := decodeNumberOrBool(d, &se, v.Type+" element", &b)
				if err != nil {
					return err
				}
				value = b
			case "ArrayOfUnsignedShort":
				var s uint16
				err := decodeNumberOrBool(d, &se, v.Type+" element", &s)
				if err != nil {
					return err
				}
				value = s
			case "ArrayOfUnsignedByte":
				var b uint8
				err := decodeNumberOrBool(d, &se, v.Type+" element", &b)
				if err != nil {
					return err
				}
				value = b
			case "ArrayOfFloat":
				var f float32
				err := decodeNumberOrBool(d, &se, v.Type+" element", &f)
				if err != nil {
					return err
				}
				value = f
			case "ArrayOfDouble":
				var db float64
				err := decodeNumberOrBool(d, &se, v.Type+" element", &db)
				if err != nil {
					return err
				}
				value = db
			case "ArrayOfDecimal":
				var dc float64
				err := decodeNumberOrBool(d, &se, v.Type+" element", &dc)
				if err != nil {
					return err
				}
				value = dc
			default:
				return fmt.Errorf("unknown type: %s", v.Type)
			}
			tempSlice = append(tempSlice, value)
		case xml.EndElement:
			if se == start.End() {
				v.Value = tempSlice
				return nil
			}
		}
	}
}

// emptyValueError is the error for a value without any content that needs some, see
// resultValue. It holds the message.
type emptyValueError string

func (e emptyValueError) Error() string { return string(e) }

// decodeText reads the element start and returns its text without surrounding whitespace,
// and whether it has child elements, whose content is not part of the text.
func decodeText(d *xml.Decoder, start *xml.StartElement) (text string, hasChildren bool, err error) {
	var content struct {
		Text     string     `xml:",chardata"`
		Children []struct{} `xml:",any"`
	}
	err = d.DecodeElement(&content, start)
	return strings.TrimSpace(content.Text), len(content.Children) > 0, err
}

// decodeNumberOrBool decodes the element start into dst, a pointer to a bool, an integer
// or a float, like encoding/xml does, except that empty content is an error: it is in the
// lexical space of none of these types, and encoding/xml would turn it into 0 or false.
// what names the value in that error, which is an emptyValueError unless the element has
// child elements.
func decodeNumberOrBool(d *xml.Decoder, start *xml.StartElement, what string, dst interface{}) error {
	text, hasChildren, err := decodeText(d, start)
	if err != nil {
		return err
	}
	if text == "" && hasChildren {
		return fmt.Errorf("gopcxmlda: empty %s with child elements", what)
	}
	if text == "" {
		return emptyValueError("gopcxmlda: empty " + what)
	}
	target := reflect.ValueOf(dst).Elem()
	switch target.Kind() {
	case reflect.Bool:
		parsed, err := strconv.ParseBool(text)
		target.SetBool(parsed)
		return err
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		parsed, err := strconv.ParseInt(text, 10, target.Type().Bits())
		target.SetInt(parsed)
		return err
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		parsed, err := strconv.ParseUint(text, 10, target.Type().Bits())
		target.SetUint(parsed)
		return err
	case reflect.Float32, reflect.Float64:
		parsed, err := strconv.ParseFloat(text, target.Type().Bits())
		target.SetFloat(parsed)
		return err
	}
	return fmt.Errorf("gopcxmlda: can't decode %s into %T", what, dst)
}

// decodeArrayOfAnyType decodes an ArrayOfAnyType, whose elements each carry their own
// xsi:type and may be of different simple types or arrays themselves, e.g.
//
//	<Value xsi:type="ArrayOfAnyType">
//	  <anyType xsi:type="xsd:byte">127</anyType>
//	  <anyType xsi:type="ArrayOfInt"><int>1</int></anyType>
//	</Value>
//
// Each element is decoded like a <Value> of its own, so Value becomes a []interface{}
// holding the elements' decoded values - a nested array as a nested []interface{}, a
// null element (xsi:nil="true") as nil.
// depth is the array's own nesting level, see maxValueDepth.
func (v *TValue) decodeArrayOfAnyType(d *xml.Decoder, start *xml.StartElement, depth int) error {
	var values []interface{}
	for {
		t, err := d.Token()
		if err != nil {
			return fmt.Errorf("gopcxmlda: error decoding %s: %w", v.Type, err)
		}
		switch se := t.(type) {
		case xml.StartElement:
			var elem TValue
			if err := elem.unmarshalAtDepth(d, se, depth+1); err != nil {
				return err
			}
			values = append(values, elem.Value)
		case xml.EndElement:
			if se == start.End() {
				v.Value = values
				return nil
			}
		}
	}
}

// xsdDateTime decodes an xsd:dateTime. Unlike time.Time's own text decoding (strict RFC
// 3339), it also accepts the timezone-less form XML Schema allows
// ("2026-09-25T15:38:06.5"), which is interpreted as UTC, and the form for the end of a day
// ("2026-09-25T24:00:00"), which is the first instant of the following day. An offset is
// limited to the range of XML Schema, see validZone.
type xsdDateTime time.Time

func (t *xsdDateTime) UnmarshalText(text []byte) error {
	parsed, err := parseXsdDateTime(string(text))
	if err != nil {
		return err
	}
	*t = xsdDateTime(parsed)
	return nil
}

// endOfDay matches a dateTime or time with the time of day 24:00:00, which XML Schema Part
// 2 allows next to 00:00:00 if everything after the hour is zero. The groups are what
// comes before it, up to the T, and the zone designator.
var endOfDay = regexp.MustCompile(`^(.*T)?24:00:00(?:\.0+)?(Z|[+-][0-9]{2}:[0-9]{2})?$`)

// validZone matches a text that ends with a zone designator XML Schema Part 2 (section
// 3.2.7.3) allows: Z or an offset from -14:00 to +14:00 with minutes up to 59. time.Parse
// accepts larger offsets, and how large depends on the Go version. Match only a text that
// time.Parse has read with a zone, as the end of a plain date or time isn't one.
var validZone = regexp.MustCompile(`(?:Z|[+-](?:(?:0[0-9]|1[0-3]):[0-5][0-9]|14:00))$`)

// parseXsdDateTime decodes an xsd:dateTime in the forms described at xsdDateTime.
func parseXsdDateTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if m := endOfDay.FindStringSubmatch(value); m != nil {
		midnight, err := parseXsdDateTime(m[1] + "00:00:00" + m[2])
		if err != nil {
			return time.Time{}, fmt.Errorf("gopcxmlda: %q is not a valid xsd:dateTime", value)
		}
		next := midnight.Add(24 * time.Hour)
		// time.Parse may have set time.Local, whose offset can differ a day later. Keep
		// the one that was sent, as time.Parse does.
		_, sent := midnight.Zone()
		if _, offset := next.Zone(); offset != sent {
			next = next.In(time.FixedZone("", sent))
		}
		return next, nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil && validZone.MatchString(value) {
		return parsed, nil
	}
	// Without a zone designator, time.Parse returns the time in UTC.
	parsed, err := time.Parse("2006-01-02T15:04:05.999999999", value)
	if err != nil {
		return time.Time{}, fmt.Errorf("gopcxmlda: %q is not a valid xsd:dateTime", value)
	}
	return parsed, nil
}

// parseXsdDateOrTime decodes an xsd:date ("2026-09-25", midnight) or an xsd:time
// ("15:38:06.5", on January 1st of year 0) into a time.Time, the way the specification
// maps both to VT_DATE. The zone designator is optional; without one, UTC applies (as
// for xsd:dateTime), and its offset is limited as described at validZone. The time 24:00:00
// is the same as 00:00:00, also on January 1st: a time recurs every day, so there is no
// following day to move on to.
func parseXsdDateOrTime(typ, value string) (time.Time, error) {
	layout := "2006-01-02"
	if typ == "time" {
		layout = "15:04:05.999999999"
	}
	value = strings.TrimSpace(value)
	text := value
	if m := endOfDay.FindStringSubmatch(value); m != nil && typ == "time" {
		text = m[1] + "00:00:00" + m[2]
	}
	if parsed, err := time.Parse(layout+"Z07:00", text); err == nil && validZone.MatchString(text) {
		return parsed, nil
	}
	parsed, err := time.Parse(layout, text)
	if err != nil {
		return time.Time{}, fmt.Errorf("gopcxmlda: %q is not a valid xsd:%s", value, typ)
	}
	return parsed, nil
}

// decodeBase64Binary decodes an xsd:base64Binary. XML Schema allows whitespace (e.g.
// line breaks in long values) inside the encoding, so it is removed first.
func decodeBase64Binary(value string) ([]byte, error) {
	compact := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\r':
			return -1
		}
		return r
	}, value)
	decoded, err := base64.StdEncoding.DecodeString(compact)
	if err != nil {
		return nil, fmt.Errorf("gopcxmlda: invalid xsd:base64Binary value: %w", err)
	}
	return decoded, nil
}

// UnmarshalXML decodes a TQuality, filling in the schema defaults for the attributes the
// element leaves out.
func (q *TQuality) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	type plainQuality TQuality // same fields, without this method - avoids infinite recursion
	aux := plainQuality{VendorField: "0", LimitField: "none", QualityField: "good"}
	if err := d.DecodeElement(&aux, &start); err != nil {
		return err
	}
	*q = TQuality(aux)
	return nil
}

// UnmarshalXML decodes a TStatus, collecting all SupportedLocaleIDs and
// SupportedInterfaceVersions elements and setting the string fields to the last one of each.
func (st *TStatus) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	type plainStatus TStatus // same fields, without this method - avoids infinite recursion
	aux := struct {
		*plainStatus
		Locales  []string `xml:"SupportedLocaleIDs"`         // shadows plainStatus.SupportedLocaleIDs
		Versions []string `xml:"SupportedInterfaceVersions"` // shadows plainStatus.SupportedInterfaceVersions
	}{plainStatus: (*plainStatus)(st)}
	if err := d.DecodeElement(&aux, &start); err != nil {
		return err
	}
	st.SupportedLocaleIDList, st.SupportedInterfaceVersionList = aux.Locales, aux.Versions
	if n := len(aux.Locales); n > 0 {
		st.SupportedLocaleIDs = aux.Locales[n-1]
	}
	if n := len(aux.Versions); n > 0 {
		st.SupportedInterfaceVersions = aux.Versions[n-1]
	}
	return nil
}

// UnmarshalXML decodes a TItem, reading its Timestamp attribute as an xsd:dateTime
// (see xsdDateTime) instead of as strict RFC 3339, and its Value depending on its ResultID
// (see resultValue). All other fields decode as declared on TItem; the request-only fields
// are declared xml:"-" and therefore never set. An error names the item, so that it can be
// found in a large response.
func (i *TItem) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	type plainItem TItem // same fields, without this method - avoids infinite recursion
	aux := struct {
		*plainItem
		Timestamp xsdDateTime `xml:"Timestamp,attr"` // shadows plainItem.Timestamp
		Value     resultValue `xml:"Value"`          // shadows plainItem.Value
	}{plainItem: (*plainItem)(i), Value: resultValue{&i.Value, hasErrorCode(start.Attr)}}
	if err := d.DecodeElement(&aux, &start); err != nil {
		return fmt.Errorf("gopcxmlda: %s: %w", describeItem(start.Attr), err)
	}
	i.Timestamp = time.Time(aux.Timestamp)
	return nil
}

// UnmarshalXML decodes a TProperties, its Value depending on its ResultID (see resultValue).
func (p *TProperties) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	type plainProperties TProperties // same fields, without this method - avoids infinite recursion
	aux := struct {
		*plainProperties
		Value resultValue `xml:"Value"` // shadows plainProperties.Value
	}{(*plainProperties)(p), resultValue{&p.Value, hasErrorCode(start.Attr)}}
	return d.DecodeElement(&aux, &start)
}

// describeItem names the item with the attributes attrs for an error message. It reads the
// attributes itself, as decoding may have failed before it got to the name.
func describeItem(attrs []xml.Attr) string {
	values := map[string]string{}
	for _, attr := range attrs {
		values[attr.Name.Local] = attr.Value
	}
	switch name, path, handle := values["ItemName"], values["ItemPath"], values["ClientItemHandle"]; {
	case name != "" && path != "":
		return fmt.Sprintf("item %q (ItemPath %q)", name, path)
	case name != "":
		return fmt.Sprintf("item %q", name)
	case handle != "":
		return fmt.Sprintf("item with ClientItemHandle %q", handle)
	}
	return "item with neither ItemName nor ClientItemHandle"
}

// UnmarshalXML decodes a TBaseResult, reading ReplyTime and RcvTime as xsd:dateTime
// (see xsdDateTime) instead of as strict RFC 3339.
func (r *TBaseResult) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	type plainResult TBaseResult
	aux := struct {
		*plainResult
		ReplyTime   xsdDateTime `xml:"ReplyTime,attr"`
		ReceiveTime xsdDateTime `xml:"RcvTime,attr"`
	}{plainResult: (*plainResult)(r)}
	if err := d.DecodeElement(&aux, &start); err != nil {
		return err
	}
	r.ReplyTime = time.Time(aux.ReplyTime)
	r.ReceiveTime = time.Time(aux.ReceiveTime)
	return nil
}

// UnmarshalXML decodes a TSoapError without the whitespace around the faultcode and the
// faultstring. The specification's fault example puts both on lines of their own (p. 21,
// section 2.6), and that layout is not part of the QName or the message. A faultcode of
// only whitespace is kept as sent.
func (f *TSoapError) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	type plainError TSoapError
	aux := (*plainError)(f)
	if err := d.DecodeElement(aux, &start); err != nil {
		return err
	}
	if code := strings.TrimSpace(f.FaultCode); code != "" {
		f.FaultCode = code
	}
	f.FaultString = strings.TrimSpace(f.FaultString)
	return nil
}

func valueIsArrayOrSlice(value interface{}) bool {
	if value == nil {
		return false
	}
	valueType := reflect.TypeOf(value)

	if valueType.Kind() == reflect.Slice || valueType.Kind() == reflect.Array {
		return true
	} else {
		return false
	}
}

// setOpcXmlDaTypes returns a copy of items in which the OPC-XML-DA wire type
// (Value.Type) is inferred for every item whose Value.Type isn't already set. The
// caller's items stay unmodified: an inferred type left in them would count as set
// explicitly in the next Write, even if the value has changed since. It returns an error -
// rather than silently leaving Value.Type empty - for any such item whose Value.Value is of
// an unsupported Go type, since building a Write payload from it would otherwise fail deep
// inside XML marshalling with a much less useful error. A nil Value.Value is an error
// even if Value.Type is set: a Write always has to supply a value, and there is none. So is
// a value that can't be rendered as the set Value.Type at all, and a number that doesn't fit
// its type, see checkValueKind.
//
// The inferred types of Go integers are: int8 byte, uint8 unsignedByte, int16 short,
// uint16 unsignedShort, int and int32 int, uint and uint32 unsignedInt, int64 long, uint64
// unsignedLong; a slice gets the matching ArrayOf* type, except []uint8 and named
// types of it, which are base64Binary. int and unsignedInt are 32-bit, so an int or uint that needs more is an
// error: pass it as int64 or uint64.
func setOpcXmlDaTypes(items []TItem) ([]TItem, error) {
	items = append([]TItem(nil), items...)
	for i := range items {
		if items[i].Value.Type == "" || items[i].Value.Value == nil {
			// Only set the type if it is not already set; a nil value is always an error
			item, err := getOpcXmlDaType(items[i].Value.Value)
			if err != nil {
				return nil, fmt.Errorf("gopcxmlda: item %d (%q): %w", i, items[i].ItemName, err)
			}
			items[i].Value.Type = item
		}
		if err := checkValueKind(items[i].Value.Type, items[i].Value.Value, 1); err != nil {
			return nil, fmt.Errorf("gopcxmlda: item %d (%q): %w", i, items[i].ItemName, err)
		}
	}
	return items, nil
}

// checkValueKind returns an error if value can't be rendered as typ at all, such as a
// pointer or a slice as an int, or a single value as an array, or if a number in it doesn't
// fit its type, see checkNumberFits. It deliberately doesn't check whether the Go type
// matches typ any further: setting Value.Type is how callers force a type, e.g. to send an
// int as double.
// depth is the value's own nesting level; a value deeper than maxValueDepth is an error.
func checkValueKind(typ string, value interface{}, depth int) error {
	if !strings.HasPrefix(typ, "ArrayOf") {
		if err := checkScalarKind(typ, value); err != nil {
			return err
		}
		return checkNumberFits(typ, value)
	}
	if !valueIsArrayOrSlice(value) {
		return fmt.Errorf("a value of type %T can't be written as %s, which takes a slice", value, typ)
	}
	rv := reflect.ValueOf(value)
	if typ == "ArrayOfAnyType" && rv.Len() > 0 && depth >= maxValueDepth {
		return fmt.Errorf("the value nests more than %d levels deep", maxValueDepth)
	}
	for i := 0; i < rv.Len(); i++ {
		elem := rv.Index(i).Interface()
		// The element's type as xmlWriteValue determines it.
		elemType, declared := arrayElementTypes[typ]
		if !declared {
			if _, nested := elem.([]interface{}); nested {
				elemType = "ArrayOfAnyType"
			} else {
				var err error
				if elemType, err = getOpcXmlDaType(elem); err != nil {
					continue // reported when the element is marshalled
				}
			}
		}
		var err error
		if strings.HasPrefix(elemType, "ArrayOf") {
			err = checkValueKind(elemType, elem, depth+1)
		} else if err = checkScalarKind(elemType, elem); err == nil {
			// Only now, as it formats elem with fmt, see hasOwnText.
			err = checkNumberFits(elemType, elem)
		}
		if err != nil {
			return fmt.Errorf("element %d: %w", i, err)
		}
	}
	return nil
}

// checkNumberFits returns an error if value is a number that typ, one of the integer types or
// float, doesn't have (p. 23, section 2.7.1): an integer out of range, for an integer type also
// a fraction, an infinity or NaN, and for float a finite number that rounds to an infinity. A
// string is the caller's own text and isn't checked.
func checkNumberFits(typ string, value interface{}) error {
	rv := reflect.ValueOf(value)
	if typ == "float" && rv.CanFloat() {
		if f := rv.Float(); !math.IsInf(f, 0) && math.IsInf(float64(float32(f)), 0) {
			return fmt.Errorf("%v is out of range for float (at most %v in either direction); pass it without setting Value.Type "+
				"to send it as double", f, float32(math.MaxFloat32))
		}
	}
	var lowest int64
	var highest uint64
	hint := ""
	switch typ {
	case "byte":
		lowest, highest = math.MinInt8, math.MaxInt8
	case "unsignedByte":
		highest = math.MaxUint8
	case "short":
		lowest, highest = math.MinInt16, math.MaxInt16
	case "unsignedShort":
		highest = math.MaxUint16
	case "int":
		lowest, highest = math.MinInt32, math.MaxInt32
	case "unsignedInt":
		highest = math.MaxUint32
	case "long":
		lowest, highest = math.MinInt64, math.MaxInt64
	case "unsignedLong":
		highest = math.MaxUint64
	default:
		return nil
	}
	if rv.Kind() == reflect.String {
		return nil
	}
	text, err := formatXsdScalar(typ, value)
	if err != nil {
		return nil // reported when the value is marshalled
	}
	number, ok := new(big.Int).SetString(text, 10)
	if !ok {
		switch value.(type) {
		case *big.Float, *big.Rat:
		default:
			if !rv.CanFloat() {
				return nil // not a number, so nothing is known about its text
			}
		}
		return fmt.Errorf("a value of type %T can't be written as %s: its text %q is not an integer literal", value, typ, text)
	}
	if number.Cmp(big.NewInt(lowest)) >= 0 && number.Cmp(new(big.Int).SetUint64(highest)) <= 0 {
		return nil
	}
	// A Go int or uint is inferred as int or unsignedInt, although it may hold more.
	if typ == "int" || typ == "unsignedInt" {
		hint = fmt.Sprintf("; pass it as int64 or uint64, which are sent as long and unsignedLong, "+
			"without setting Value.Type to %s", typ)
	}
	return fmt.Errorf("%s is out of range for %s (%d to %d)%s", text, typ, lowest, highest, hint)
}

// hasOwnText reports whether value defines its own text form, e.g. a *big.Int, which fmt then
// uses. fmt walks any other slice, array, map, struct or pointer to one by itself, without a
// limit: one that contains itself, or is nested very deep, overflows the goroutine stack, a
// fatal error that no caller can recover from. So such a value must not get to fmt.
func hasOwnText(value interface{}) bool {
	switch value.(type) {
	case fmt.Formatter, fmt.Stringer, error:
		return true
	}
	return false
}

// checkScalarKind is checkValueKind for a single value, i.e. for a typ other than ArrayOf*
// or for an array element. The acceptance of types with their own text form only takes
// effect for a typ other than ArrayOf*: array elements must have a type that
// getOpcXmlDaType knows, and a slice type with a String method, like net.IP, is a slice.
// Only base64Binary takes a slice, a []byte or a named type of it.
func checkScalarKind(typ string, value interface{}) error {
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		if _, ok := asBytes(value); ok && typ == "base64Binary" {
			return nil
		}
	case reflect.Ptr, reflect.Map, reflect.Struct, reflect.Chan, reflect.Func, reflect.UnsafePointer:
		if rv.Kind() == reflect.Ptr && rv.IsNil() {
			break
		}
		switch value.(type) {
		case time.Time:
			return nil
		case *time.Time:
			// Its String method doesn't return an XML Schema form.
		default:
			if hasOwnText(value) {
				return nil
			}
		}
	default:
		return nil
	}
	return fmt.Errorf("a value of type %T can't be written as %s", value, typ)
}

// asBytes returns value as a []byte if it is one or of a named type of it, like
// json.RawMessage.
func asBytes(value interface{}) ([]byte, bool) {
	rv := reflect.ValueOf(value)
	if rv.Kind() != reflect.Slice || rv.Type().Elem() != reflect.TypeOf(byte(0)) {
		return nil, false
	}
	return rv.Bytes(), true
}

func getOpcXmlDaType(value interface{}) (string, error) {
	if value == nil {
		return "", fmt.Errorf("Value.Value and its elements must not be nil - set them before calling Write, even if Value.Type is set")
	}
	// A []byte is sent as a single base64Binary value: the specification explicitly
	// excludes ArrayOfUnsignedByte, as base64 is the more efficient encoding for bytes.
	if _, ok := asBytes(value); ok {
		return "base64Binary", nil
	}
	var arrayType bool
	var elemType reflect.Type
	vo := reflect.ValueOf(value)
	if vo.Kind() == reflect.Slice && vo.Len() > 0 {
		elemType = vo.Index(0).Type()
		arrayType = true
	} else if vo.Kind() == reflect.Slice {
		elemType = vo.Type().Elem()
		arrayType = true
	} else {
		elemType = vo.Type()
		arrayType = false
	}
	switch elemType {
	case reflect.TypeOf(true):
		if arrayType {
			return "ArrayOfBoolean", nil
		} else {
			return "boolean", nil
		}
	case reflect.TypeOf(""):
		if arrayType {
			return "ArrayOfString", nil
		} else {
			return "string", nil
		}
	case reflect.TypeOf(float32(0.0)):
		if arrayType {
			return "ArrayOfFloat", nil
		} else {
			return "float", nil
		}
	case reflect.TypeOf(float64(0.0)):
		if arrayType {
			return "ArrayOfDouble", nil
		} else {
			return "double", nil
		}
	case reflect.TypeOf(time.Time{}):
		if arrayType {
			return "ArrayOfDateTime", nil
		} else {
			return "dateTime", nil
		}
	case reflect.TypeOf(int8(0)):
		if arrayType {
			return "ArrayOfByte", nil
		} else {
			return "byte", nil
		}
	case reflect.TypeOf(uint8(0)):
		if arrayType {
			return "ArrayOfUnsignedByte", nil
		} else {
			return "unsignedByte", nil
		}
	case reflect.TypeOf(int16(0)):
		if arrayType {
			return "ArrayOfShort", nil
		} else {
			return "short", nil
		}
	case reflect.TypeOf(uint16(0)):
		if arrayType {
			return "ArrayOfUnsignedShort", nil
		} else {
			return "unsignedShort", nil
		}
	case reflect.TypeOf(int64(0)):
		if arrayType {
			return "ArrayOfLong", nil
		} else {
			return "long", nil
		}
	case reflect.TypeOf(uint64(0)):
		if arrayType {
			return "ArrayOfUnsignedLong", nil
		} else {
			return "unsignedLong", nil
		}
	case reflect.TypeOf(int(0)), reflect.TypeOf(int32(0)):
		if arrayType {
			return "ArrayOfInt", nil
		} else {
			return "int", nil
		}
	case reflect.TypeOf(uint(0)), reflect.TypeOf(uint32(0)):
		if arrayType {
			return "ArrayOfUnsignedInt", nil
		} else {
			return "unsignedInt", nil
		}
	default:
		return "", fmt.Errorf("unknown type: %v", reflect.TypeOf(value))
	}
}
