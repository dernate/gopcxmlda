package gopcxmlda

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// checkHandleCount returns an error if the caller-supplied ClientItemHandles doesn't
// have exactly one handle per item. Without this check, a mismatched slice (e.g.
// reused from a previous, differently-sized batch) causes an index-out-of-range
// panic deep inside payload construction instead of a clear error.
func checkHandleCount(itemCount int, clientItemHandles []string) error {
	if len(clientItemHandles) != itemCount {
		return fmt.Errorf("gopcxmlda: got %d ClientItemHandles for %d items, lengths must match",
			len(clientItemHandles), itemCount)
	}
	return nil
}

// checkHasItems returns an error if there are no items. The schema allows an empty item list
// only for code generation tools, the text of the specification does not (sections 3.3.1,
// 3.4.1 and 3.5.1).
func checkHasItems(operation string, items []TItem) error {
	if len(items) == 0 {
		return fmt.Errorf("gopcxmlda: %s needs at least one item", operation)
	}
	return nil
}

// marshalPayload marshals body via encoding/xml and wraps the result in the SOAP
// envelope for namespace. Using encoding/xml for the body (instead of hand-built
// strings) guarantees that all element/attribute content is properly XML-escaped. Text that
// XML can't carry is an error, see checkRequestText; namespace is checked on its own, as it
// is written as it is, see checkNamespacePrefix.
func marshalPayload(namespace string, body interface{}) (string, error) {
	if err := checkNamespacePrefix(namespace); err != nil {
		return "", err
	}
	if err := checkRequestText(reflect.ValueOf(body), ""); err != nil {
		return "", err
	}
	bodyXML, err := xml.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("gopcxmlda: failed to marshal request body: %w", err)
	}

	var payload strings.Builder
	payload.WriteString(XmlVersion)
	buildHeader(&payload, namespace)
	payload.Write(bodyXML)
	payload.WriteString(Footer)

	return payload.String(), nil
}

// normalizeOptionKeys returns options with the XML whitespace around each key trimmed, and
// without keys that are empty then. It is applied before any key is looked at, so that e.g.
// " LocaleID" is the LocaleID option. Two keys that are equal after trimming are an error,
// as they would name one attribute twice. The caller's map is never modified.
func normalizeOptionKeys(options map[string]interface{}) (map[string]interface{}, error) {
	keys := make([]string, 0, len(options))
	for key := range options {
		keys = append(keys, key)
	}
	sort.Strings(keys) // for the same error every time
	normalized := make(map[string]interface{}, len(options))
	original := make(map[string]string, len(options))
	for _, key := range keys {
		name := strings.Trim(key, xmlWhitespace)
		if name == "" {
			continue
		}
		if other, ok := original[name]; ok {
			return nil, fmt.Errorf("gopcxmlda: option keys %q and %q both name the attribute %q", other, key, name)
		}
		original[name] = key
		normalized[name] = options[key]
	}
	return normalized, nil
}

// xmlOptions renders a <namespace:Options .../> element with an arbitrary, caller-
// supplied set of attributes (the OPC-XML-DA "Options" element differs per call).
type xmlOptions struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
}

// newXmlOptions returns nil (and therefore renders nothing) when options is empty,
// matching the previous behavior of only emitting the Options element when needed.
func newXmlOptions(namespace, elementName string, options map[string]interface{}) (*xmlOptions, error) {
	if len(options) == 0 {
		return nil, nil
	}
	attrs, err := optionAttrs(options)
	if err != nil {
		return nil, err
	}
	return &xmlOptions{
		XMLName: xml.Name{Local: namespace + ":" + elementName},
		Attrs:   attrs,
	}, nil
}

// optionAttrs renders options as attributes. A time.Time or a pointer to one, e.g. a
// RequestDeadline, is written as an xsd:dateTime in UTC instead of in Go's default format; one that has no such
// form is an error, see formatXsdTime. So is a slice, map, struct or pointer (or a channel or
// function) without a text form of its own: no attribute takes one, and see hasOwnText. Nil and
// a nil pointer, slice, map, channel or function are an error even with one: there is no value
// to write, and fmt would make "<nil>" of some.
func optionAttrs(options map[string]interface{}) ([]xml.Attr, error) {
	attrs := make([]xml.Attr, 0, len(options))
	for key, value := range options {
		if isNil(value) {
			return nil, fmt.Errorf("gopcxmlda: option %q: nil can't be written as an attribute, leave the key out instead", key)
		}
		if t, ok := value.(*time.Time); ok {
			value = *t
		}
		if t, ok := value.(time.Time); ok {
			text, err := formatXsdTime("dateTime", t.UTC())
			if err != nil {
				return nil, fmt.Errorf("gopcxmlda: option %q: %w", key, err)
			}
			value = text
		}
		switch reflect.ValueOf(value).Kind() {
		case reflect.Slice, reflect.Array, reflect.Map, reflect.Struct, reflect.Ptr, reflect.Chan, reflect.Func, reflect.UnsafePointer:
			if !hasOwnText(value) {
				return nil, fmt.Errorf("gopcxmlda: option %q: a value of type %T can't be written as an attribute", key, value)
			}
		}
		attrs = append(attrs, xml.Attr{Name: xml.Name{Local: key}, Value: fmt.Sprintf("%v", value)})
	}
	return attrs, nil
}

// isNil reports whether value is nil or holds nil.
func isNil(value interface{}) bool {
	switch rv := reflect.ValueOf(value); rv.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Ptr, reflect.Slice, reflect.Map, reflect.Chan, reflect.Func, reflect.UnsafePointer:
		return rv.IsNil()
	}
	return false
}

// mergeOptions returns a new map containing options plus extra, without mutating
// either input map.
func mergeOptions(options map[string]interface{}, extra map[string]interface{}) map[string]interface{} {
	merged := make(map[string]interface{}, len(options)+len(extra))
	for k, v := range options {
		merged[k] = v
	}
	for k, v := range extra {
		merged[k] = v
	}
	return merged
}

type xmlGetStatusRequest struct {
	XMLName             xml.Name
	LocaleID            string `xml:"LocaleID,attr,omitempty"`
	ClientRequestHandle string `xml:"ClientRequestHandle,attr"`
}

func buildGetStatusPayload(s *Server, namespace string, ClientRequestHandle *string) (string, error) {
	body := xmlGetStatusRequest{
		XMLName:             xml.Name{Local: namespace + ":GetStatus"},
		LocaleID:            s.localeID(),
		ClientRequestHandle: *ClientRequestHandle,
	}
	return marshalPayload(namespace, body)
}

// xmlReadItem renders a ReadRequestItem. MaxAge is a *int rather than an int because 0
// is a meaningful value for this attribute (it requests a device read), so it must be
// distinguishable from "not set" - which `omitempty` on a plain int could not do, as it
// would drop exactly that value.
type xmlReadItem struct {
	XMLName          xml.Name
	ItemName         string `xml:"ItemName,attr,omitempty"`
	ItemPath         string `xml:"ItemPath,attr,omitempty"`
	ClientItemHandle string `xml:"ClientItemHandle,attr"`
	MaxAge           *int   `xml:"MaxAge,attr,omitempty"`
}

// xmlItemList renders a ReadRequestItemList. Its MaxAge is the list-level default that
// applies to every item without a MaxAge of its own; see xmlReadItem on why it is a
// pointer.
type xmlItemList struct {
	XMLName xml.Name
	MaxAge  *int `xml:"MaxAge,attr,omitempty"`
	Items   []xmlReadItem
}

// xmlReadRequest renders a Read request. Per the specification's WSDL, the <Read>
// element itself carries no attributes at all - only an Options and an ItemList child
// element - so LocaleID and ClientRequestHandle have to be merged into Options
// (RequestOptions has both) rather than set directly on <Read>.
type xmlReadRequest struct {
	XMLName  xml.Name
	Options  *xmlOptions
	ItemList xmlItemList
}

func buildReadPayload(s *Server, ClientRequestHandle *string, ClientItemHandles *[]string, namespace string,
	items []TItem, options map[string]interface{}) (string, error) {
	if err := checkHandleCount(len(items), *ClientItemHandles); err != nil {
		return "", err
	}
	if err := checkHasItems("Read", items); err != nil {
		return "", err
	}
	// MaxAge belongs on the item list, not in <Options>, so it is taken out of the
	// options map before the rest is rendered as RequestOptions attributes.
	listMaxAge, options, err := splitMaxAgeOption(options)
	if err != nil {
		return "", err
	}
	readItems := make([]xmlReadItem, len(items))
	for i, item := range items {
		if err := validateMaxAge(item.MaxAge, fmt.Sprintf("item %q", item.ItemName)); err != nil {
			return "", err
		}
		readItems[i] = xmlReadItem{
			XMLName:          xml.Name{Local: namespace + ":Items"},
			ItemName:         item.ItemName,
			ItemPath:         item.ItemPath,
			ClientItemHandle: (*ClientItemHandles)[i],
			MaxAge:           copyMaxAge(item.MaxAge),
		}
	}

	// ClientRequestHandle/LocaleID are options of the Read request itself; merge them
	// into a copy so the caller-supplied options map is never mutated as a side effect.
	mergedOpts := mergeOptions(s.withLocaleID(options), map[string]interface{}{
		"ClientRequestHandle": *ClientRequestHandle,
	})
	xmlOpts, err := newXmlOptions(namespace, "Options", mergedOpts)
	if err != nil {
		return "", err
	}

	body := xmlReadRequest{
		XMLName: xml.Name{Local: namespace + ":Read"},
		Options: xmlOpts,
		ItemList: xmlItemList{
			XMLName: xml.Name{Local: namespace + ":ItemList"},
			MaxAge:  listMaxAge,
			Items:   readItems,
		},
	}
	return marshalPayload(namespace, body)
}

type xmlBrowseRequest struct {
	XMLName             xml.Name
	LocaleID            string `xml:"LocaleID,attr,omitempty"`
	ItemPath            string `xml:"ItemPath,attr"`
	ClientRequestHandle string `xml:"ClientRequestHandle,attr"`
	ItemName            string `xml:"ItemName,attr"`
	ContinuationPoint   string `xml:"ContinuationPoint,attr"`
	MaxElementsReturned int    `xml:"MaxElementsReturned,attr"`
	// BrowseFilter is an enumeration (all, branch, item) with default "all"; an empty
	// value is not valid and makes strict servers reject the whole request, so it is
	// omitted when unset and the server applies the default.
	BrowseFilter         string `xml:"BrowseFilter,attr,omitempty"`
	ElementNameFilter    string `xml:"ElementNameFilter,attr"`
	VendorFilter         string `xml:"VendorFilter,attr"`
	ReturnAllProperties  bool   `xml:"ReturnAllProperties,attr"`
	ReturnPropertyValues bool   `xml:"ReturnPropertyValues,attr"`
	ReturnErrorText      bool   `xml:"ReturnErrorText,attr"`
}

func buildBrowsePayload(s *Server, ClientRequestHandle *string, itemPath string, namespace string, options TBrowseOptions) (string, error) {
	// MaxElementsReturned is an xs:int, and a number of elements.
	if options.MaxElementsReturned < 0 || int64(options.MaxElementsReturned) > math.MaxInt32 {
		return "", fmt.Errorf("gopcxmlda: MaxElementsReturned %d is out of range, must be between 0 and %d",
			options.MaxElementsReturned, math.MaxInt32)
	}
	body := xmlBrowseRequest{
		XMLName:              xml.Name{Local: namespace + ":Browse"},
		LocaleID:             s.localeID(),
		ItemPath:             itemPath,
		ClientRequestHandle:  *ClientRequestHandle,
		ItemName:             options.ItemName,
		ContinuationPoint:    options.ContinuationPoint,
		MaxElementsReturned:  options.MaxElementsReturned,
		BrowseFilter:         options.BrowseFilter,
		ElementNameFilter:    options.ElementNameFilter,
		VendorFilter:         options.VendorFilter,
		ReturnAllProperties:  options.ReturnAllProperties,
		ReturnPropertyValues: options.ReturnPropertyValues,
		ReturnErrorText:      options.ReturnErrorText,
	}
	payload, err := marshalPayload(namespace, body)
	if err != nil {
		return "", err
	}
	// Only now, so that text XML can't carry is reported as such.
	switch options.BrowseFilter {
	case "", "all", "branch", "item":
		return payload, nil
	}
	return "", fmt.Errorf("gopcxmlda: BrowseFilter %q is unknown, must be \"all\", \"branch\", \"item\" or empty",
		options.BrowseFilter)
}

// arrayElementTypes maps the array types of the specification's WSDL to the name of their
// elements, which is also the elements' XML Schema type. ArrayOfAnyType is missing because
// its elements each have a type of their own.
var arrayElementTypes = map[string]string{
	"ArrayOfByte":          "byte",
	"ArrayOfShort":         "short",
	"ArrayOfUnsignedShort": "unsignedShort",
	"ArrayOfInt":           "int",
	"ArrayOfUnsignedInt":   "unsignedInt",
	"ArrayOfLong":          "long",
	"ArrayOfUnsignedLong":  "unsignedLong",
	"ArrayOfFloat":         "float",
	"ArrayOfDecimal":       "decimal",
	"ArrayOfDouble":        "double",
	"ArrayOfBoolean":       "boolean",
	"ArrayOfString":        "string",
	"ArrayOfDateTime":      "dateTime",
}

// xmlWriteValue renders the <namespace:Value xsi:type="..."> element of a Write item,
// either as scalar text content or, for slice/array values, as one sub-element per entry,
// named by the array type (e.g. <namespace:int>1</namespace:int> in an ArrayOfInt).
// The elements of an ArrayOfAnyType are <namespace:anyType xsi:type="..."> instead, see
// encodeAnyType. Implementing xml.Marshaler here (instead of building the element by hand)
// ensures the value content is escaped.
type xmlWriteValue struct {
	XMLName   xml.Name
	Namespace string
	Type      string
	Value     interface{}
	at        string // names the value in errors
}

func (v xmlWriteValue) MarshalXML(e *xml.Encoder, start xml.StartElement) error {
	start.Name = v.XMLName
	start.Attr = []xml.Attr{{Name: xml.Name{Local: "xsi:type"}, Value: writeTypeQName(v.Namespace, v.Type)}}
	if err := e.EncodeToken(start); err != nil {
		return err
	}

	if strings.HasPrefix(v.Type, "ArrayOf") {
		rv := reflect.ValueOf(v.Value)
		for i := 0; i < rv.Len(); i++ {
			elem := rv.Index(i).Interface()
			if v.Type == "ArrayOfAnyType" {
				if err := v.encodeAnyType(e, elem, fmt.Sprintf("%s, element %d", v.at, i)); err != nil {
					return err
				}
				continue
			}
			elemType, err := getOpcXmlDaType(elem)
			if err != nil {
				return err
			}
			// Array elements are named by the declared array type in the OPC XML-DA
			// namespace, e.g. <ns0:int> inside an ns0:ArrayOfInt. Only for array types the
			// specification doesn't define, the Go type of the element has to do.
			if declared, ok := arrayElementTypes[v.Type]; ok {
				elemType = declared
			}
			elemStart := xml.StartElement{Name: xml.Name{Local: fmt.Sprintf("%s:%s", v.Namespace, elemType)}}
			if err := checkScalarKind(elemType, elem); err != nil {
				return err
			}
			text, err := writtenText(elemType, elem)
			if err != nil {
				return fmt.Errorf("%s, element %d: %w", v.at, i, err)
			}
			if err := e.EncodeElement(xml.CharData(text), elemStart); err != nil {
				return err
			}
		}
	} else {
		text, err := writtenText(v.Type, v.Value)
		if err != nil {
			return fmt.Errorf("%s: %w", v.at, err)
		}
		if err := e.EncodeToken(xml.CharData(text)); err != nil {
			return err
		}
	}

	return e.EncodeToken(start.End())
}

// encodeAnyType renders an element of an ArrayOfAnyType: like a <Value> of its own, with an
// xsi:type inferred from the element's Go type. A nested []interface{} - what decoding any
// nested array produces - becomes a nested ArrayOfAnyType.
func (v xmlWriteValue) encodeAnyType(e *xml.Encoder, elem interface{}, at string) error {
	elemType := "ArrayOfAnyType"
	if _, ok := elem.([]interface{}); !ok {
		var err error
		if elemType, err = getOpcXmlDaType(elem); err != nil {
			return err
		}
	}
	return e.Encode(xmlWriteValue{
		XMLName:   xml.Name{Local: v.Namespace + ":anyType"},
		Namespace: v.Namespace,
		Type:      elemType,
		Value:     elem,
		at:        at,
	})
}

// writtenText is formatXsdScalar for a value that is about to be written: text that XML
// can't carry is an error.
func writtenText(typ string, value interface{}) (string, error) {
	text, err := formatXsdScalar(typ, value)
	if err != nil {
		return "", err
	}
	return text, checkXMLText(text)
}

// writeTypeQName returns the xsi:type of a written value. Only the ArrayOf* types are
// defined in the OPC XML-DA namespace; scalar values are XML Schema built-in types and
// have to be qualified with the xsd prefix declared on the envelope - "ns0:int" would
// name a type that doesn't exist in the OPC XML-DA schema.
func writeTypeQName(namespace, typ string) string {
	if strings.HasPrefix(typ, "ArrayOf") {
		return namespace + ":" + typ
	}
	return "xsd:" + typ
}

// integerTypes are the integer types of XML Schema that OPC XML-DA uses.
var integerTypes = map[string]bool{
	"byte": true, "short": true, "int": true, "long": true,
	"unsignedByte": true, "unsignedShort": true, "unsignedInt": true, "unsignedLong": true,
}

// decimalLiteral matches the lexical form of xsd:decimal without surrounding whitespace: an
// optional sign and digits with an optional point, before or after which the digits may be
// missing.
var decimalLiteral = regexp.MustCompile(`^[+-]?([0-9]+(\.[0-9]*)?|\.[0-9]+)$`)

// xmlWhitespace are the characters XML Schema collapses around a decimal or a QName.
const xmlWhitespace = " \t\r\n"

// formatXsdScalar renders a single value in the lexical form of the XML Schema type typ.
// For decimal, a result that is no decimal literal, apart from surrounding XML whitespace,
// is an error, whatever the Go type: only float32 and float64 are converted to fixed-point
// notation, any other value has to come out as a decimal literal by itself. The text
// itself is returned unchanged, except that a negative zero loses its sign as an unsigned
// integer type unless it is a string.
func formatXsdScalar(typ string, value interface{}) (string, error) {
	text, err := formatXsdText(typ, value)
	if text == "-0" && integerTypes[typ] && strings.HasPrefix(typ, "unsigned") && reflect.ValueOf(value).Kind() != reflect.String {
		text = "0"
	}
	if err == nil && typ == "decimal" && !decimalLiteral.MatchString(strings.Trim(text, xmlWhitespace)) {
		return "", fmt.Errorf("%q can't be written as a decimal", text)
	}
	return text, err
}

// formatXsdText is formatXsdScalar without the check of the result.
// fmt's %v is right for most types but not for these: time.Time would come out as
// "2006-01-02 15:04:05 +0000 UTC" instead of an xsd:dateTime, xsd:date or xsd:time,
// infinities as "+Inf" instead of "INF", a time.Duration sent as a duration as "1h30m0s"
// instead of "PT1H30M", and a []byte (base64Binary) as a list of numbers.
func formatXsdText(typ string, value interface{}) (string, error) {
	switch v := value.(type) {
	case time.Time:
		return formatXsdTime(typ, v)
	case float32:
		return formatXsdFloat(typ, float64(v), 32)
	case float64:
		return formatXsdFloat(typ, v, 64)
	default:
		if typ == "duration" {
			if d, ok := value.(time.Duration); ok {
				return formatXsdDuration(d), nil
			}
			if d, ok := value.(*time.Duration); ok && d != nil {
				return formatXsdDuration(*d), nil
			}
		}
		if data, ok := asBytes(value); ok {
			return base64.StdEncoding.EncodeToString(data), nil
		}
		return fmt.Sprintf("%v", value), nil
	}
}

// maxZoneOffset is the largest offset from UTC of a zone designator in either direction, in
// seconds, see validZone.
const maxZoneOffset = 14 * 60 * 60

// formatXsdTime renders t as an xsd:date or xsd:time or, for any other typ, an xsd:dateTime,
// in its own zone. A zone designator has no seconds, so a time whose offset does (historical
// local mean times) is rendered as the same instant in UTC. A date is no instant: it keeps its
// day, and its offset loses the seconds.
// A zone offset beyond 14:00 is an error, as is a year outside 0 to 9999, except for a time,
// which has no year. XML Schema 1.0 has no year 0, but time.Parse and thus the decoder do.
func formatXsdTime(typ string, t time.Time) (string, error) {
	_, offset := t.Zone()
	if offset < -maxZoneOffset || offset > maxZoneOffset {
		return "", fmt.Errorf("a time with a zone offset of %v can't be written, XML Schema allows at most 14:00 in either direction",
			time.Duration(offset)*time.Second)
	}
	if offset%60 != 0 && typ != "date" {
		t = t.UTC()
	}
	if typ == "time" {
		return t.Format("15:04:05.999999999Z07:00"), nil
	}
	// Not by t.Year(), an int that can overflow on 32-bit platforms.
	if t.Before(time.Date(0, 1, 1, 0, 0, 0, 0, t.Location())) || !t.Before(time.Date(10000, 1, 1, 0, 0, 0, 0, t.Location())) {
		return "", fmt.Errorf("a time in year %d can't be written, the year must be between 0 and 9999", t.Year())
	}
	if typ == "date" {
		return t.Format("2006-01-02Z07:00"), nil
	}
	return t.Format(time.RFC3339Nano), nil
}

// formatXsdDuration renders d as an xsd:duration in hours, minutes and seconds, without those
// that are zero.
func formatXsdDuration(d time.Duration) string {
	sign, rest := "", uint64(d)
	if d < 0 {
		sign, rest = "-", -rest // unsigned, as -d overflows for math.MinInt64
	}
	hours, rest := rest/uint64(time.Hour), rest%uint64(time.Hour)
	minutes, rest := rest/uint64(time.Minute), rest%uint64(time.Minute)
	text := sign + "PT"
	if hours > 0 {
		text += fmt.Sprintf("%dH", hours)
	}
	if minutes > 0 {
		text += fmt.Sprintf("%dM", minutes)
	}
	if rest > 0 || d == 0 {
		seconds := fmt.Sprintf("%d.%09d", rest/uint64(time.Second), rest%uint64(time.Second))
		text += strings.TrimSuffix(strings.TrimRight(seconds, "0"), ".") + "S"
	}
	return text
}

func isWhole(f float64) bool {
	return !math.IsInf(f, 0) && f == math.Trunc(f)
}

// formatXsdFloat renders f with the fewest digits that read back as the same value, see
// below for integer types.
// xsd:decimal is a fixed-point type: unlike xsd:float and xsd:double, it has neither
// an exponent nor INF and NaN, which are therefore an error. A whole number forced to an
// integer type is the exception to the shortest form: an integer type carries an integer,
// so all digits of the exact value are written, e.g. 2147483520 for that float32, not
// 2147483500, which only reads back as the same float32.
func formatXsdFloat(typ string, f float64, bitSize int) (string, error) {
	if typ == "decimal" {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "", fmt.Errorf("%v can't be written as a decimal", f)
		}
		return strconv.FormatFloat(f, 'f', -1, bitSize), nil
	}
	switch {
	case math.IsNaN(f):
		return "NaN", nil
	case math.IsInf(f, 1):
		return "INF", nil
	case math.IsInf(f, -1):
		return "-INF", nil
	case integerTypes[typ] && isWhole(f):
		// Precision 0 is exact for a whole number; a float32 converts to f without loss.
		return strconv.FormatFloat(f, 'f', 0, 64), nil
	default:
		return strconv.FormatFloat(f, 'g', -1, bitSize), nil
	}
}

type xmlWriteItem struct {
	XMLName            xml.Name
	ItemName           string `xml:"ItemName,attr,omitempty"`
	ItemPath           string `xml:"ItemPath,attr,omitempty"`
	ClientItemHandle   string `xml:"ClientItemHandle,attr"`
	ValueTypeQualifier string `xml:"ValueTypeQualifier,attr,omitempty"`
	Value              xmlWriteValue
}

// writeTypeQualifier returns the ValueTypeQualifier to send for that of an item, empty for
// none. It is a QName, and one read from a response has a prefix the server chose, which the
// request may not declare: the local name decides, and is sent with the prefix xsd. Only the
// types that the specification has a qualifier for are sent (section 2.7.1). A server may set
// another one on a value of any other type, where it is to be ignored (section 3.1.5).
func writeTypeQualifier(qualifier string) string {
	local := strings.Trim(qualifier, xmlWhitespace)
	if _, name, found := strings.Cut(local, ":"); found {
		local = name
	}
	switch local {
	case "date", "time", "duration":
		return "xsd:" + local
	}
	return ""
}

// qualifiedDuration returns the text of an xsd:duration for a time.Duration, or a pointer to
// one, that is sent as a string under the qualifier duration, the form in which the
// specification transmits a duration (section 2.7.1). The qualifier calls the text a duration,
// which Go's form of it, e.g. "1h30m0s", is not. Any other value is returned as it is;
// qualifier is one that writeTypeQualifier returned.
func qualifiedDuration(typ, qualifier string, value interface{}) interface{} {
	if typ != "string" || qualifier != "xsd:duration" {
		return value
	}
	switch d := value.(type) {
	case time.Duration:
		return formatXsdDuration(d)
	case *time.Duration:
		if d != nil {
			return formatXsdDuration(*d)
		}
	}
	return value
}

type xmlWriteItemList struct {
	XMLName xml.Name
	Items   []xmlWriteItem
}

type xmlWriteRequest struct {
	XMLName             xml.Name
	ReturnValuesOnReply bool `xml:"ReturnValuesOnReply,attr"`
	Options             *xmlOptions
	ItemList            xmlWriteItemList
}

// returnValuesOnReplyOption is the key of Write's options map that sets the attribute of that
// name. RequestOptions has no such attribute, so it is taken out of the options.
const returnValuesOnReplyOption = "ReturnValuesOnReply"

// splitReturnValuesOnReplyOption separates ReturnValuesOnReply, which is true if the key is
// absent, from the options to render as <Options> attributes. The caller's map is left
// untouched.
func splitReturnValuesOnReplyOption(options map[string]interface{}) (bool, map[string]interface{}, error) {
	raw, ok := options[returnValuesOnReplyOption]
	if !ok {
		return true, options, nil
	}
	rest := mergeOptions(options, nil)
	delete(rest, returnValuesOnReplyOption)
	switch value := raw.(type) {
	case bool:
		return value, rest, nil
	case string:
		switch strings.Trim(value, xmlWhitespace) {
		case "true", "1":
			return true, rest, nil
		case "false", "0":
			return false, rest, nil
		}
		return false, nil, fmt.Errorf("gopcxmlda: option %q: %q is not a boolean, must be \"true\", \"false\", \"1\" or \"0\"",
			returnValuesOnReplyOption, value)
	}
	return false, nil, fmt.Errorf("gopcxmlda: option %q has unsupported type %T, want a bool", returnValuesOnReplyOption, raw)
}

func buildWritePayload(s *Server, namespace string, items []TItem, ClientRequestHandle *string,
	ClientItemHandles *[]string, options map[string]interface{}) (string, error) {
	if err := checkHandleCount(len(items), *ClientItemHandles); err != nil {
		return "", err
	}
	if err := checkHasItems("Write", items); err != nil {
		return "", err
	}
	returnValuesOnReply, options, err := splitReturnValuesOnReplyOption(options)
	if err != nil {
		return "", err
	}

	// make sure all items have a (correct) opc-xml-da type
	items, err = setOpcXmlDaTypes(items)
	if err != nil {
		return "", err
	}

	writeItems := make([]xmlWriteItem, len(items))
	for i, item := range items {
		qualifier := writeTypeQualifier(item.ValueTypeQualifier)
		writeItems[i] = xmlWriteItem{
			XMLName:            xml.Name{Local: namespace + ":Items"},
			ItemName:           item.ItemName,
			ItemPath:           item.ItemPath,
			ClientItemHandle:   (*ClientItemHandles)[i],
			ValueTypeQualifier: qualifier,
			Value: xmlWriteValue{
				XMLName:   xml.Name{Local: namespace + ":Value"},
				Namespace: namespace,
				Type:      item.Value.Type,
				Value:     qualifiedDuration(item.Value.Type, qualifier, item.Value.Value),
				at:        fmt.Sprintf("value of item %d (%q)", i, item.ItemName),
			},
		}
	}

	// ClientRequestHandle/LocaleID are options of the Write request itself; merge them
	// into a copy so the caller-supplied options map is never mutated as a side effect.
	mergedOpts := mergeOptions(s.withLocaleID(options), map[string]interface{}{
		"ClientRequestHandle": *ClientRequestHandle,
	})
	xmlOpts, err := newXmlOptions(namespace, "Options", mergedOpts)
	if err != nil {
		return "", err
	}

	body := xmlWriteRequest{
		XMLName:             xml.Name{Local: namespace + ":Write"},
		ReturnValuesOnReply: returnValuesOnReply,
		Options:             xmlOpts,
		ItemList: xmlWriteItemList{
			XMLName: xml.Name{Local: namespace + ":ItemList"},
			Items:   writeItems,
		},
	}
	return marshalPayload(namespace, body)
}

type xmlSubscribeItem struct {
	XMLName               xml.Name
	Type                  string `xml:"xsi:type,attr"`
	DeadBand              string `xml:"Deadband,attr"`
	RequestedSamplingRate uint   `xml:"RequestedSamplingRate,attr"`
	EnableBuffering       bool   `xml:"EnableBuffering,attr"`
	ItemName              string `xml:"ItemName,attr,omitempty"`
	ItemPath              string `xml:"ItemPath,attr,omitempty"`
	ClientItemHandle      string `xml:"ClientItemHandle,attr"`
}

type xmlSubscribeItemList struct {
	XMLName  xml.Name
	Type     string `xml:"xsi:type,attr"`
	ItemPath string `xml:"ItemPath,attr"`
	Items    []xmlSubscribeItem
}

// xmlSubscribeRequest renders a Subscribe request. Per the specification's WSDL, the
// <Subscribe> element's own attributes are only ReturnValuesOnReply and
// SubscriptionPingRate - ClientRequestHandle is not among them and has to be merged
// into Options (RequestOptions has it) instead of set directly on <Subscribe>.
type xmlSubscribeRequest struct {
	XMLName              xml.Name
	ReturnValuesOnReply  bool `xml:"ReturnValuesOnReply,attr"`
	SubscriptionPingRate uint `xml:"SubscriptionPingRate,attr"`
	Options              *xmlOptions
	ItemList             xmlSubscribeItemList
}

func buildSubscribePayload(namespace string, items []TItem, ClientRequestHandle *string, ClientItemHandles *[]string,
	returnValuesOnReply bool, subscriptionPingRate uint, options map[string]interface{}) (string, error) {
	if err := checkHandleCount(len(items), *ClientItemHandles); err != nil {
		return "", err
	}
	if err := checkHasItems("Subscribe", items); err != nil {
		return "", err
	}
	// SubscriptionPingRate and RequestedSamplingRate are an xs:int, and the deadband is a
	// percentage.
	if subscriptionPingRate > math.MaxInt32 {
		return "", fmt.Errorf("gopcxmlda: SubscriptionPingRate %d is out of range, must be at most %d milliseconds",
			subscriptionPingRate, math.MaxInt32)
	}
	subscribeItems := make([]xmlSubscribeItem, len(items))
	for i, item := range items {
		if item.RequestedSamplingRate > math.MaxInt32 {
			return "", fmt.Errorf("gopcxmlda: RequestedSamplingRate %d for item %q is out of range, must be at most %d milliseconds",
				item.RequestedSamplingRate, item.ItemName, math.MaxInt32)
		}
		// Written this way round, the condition also rejects NaN.
		if !(item.DeadBand >= 0 && item.DeadBand <= 100) {
			return "", fmt.Errorf("gopcxmlda: DeadBand %v for item %q is out of range, must be between 0 and 100 percent",
				item.DeadBand, item.ItemName)
		}
		subscribeItems[i] = xmlSubscribeItem{
			XMLName: xml.Name{Local: namespace + ":Items"},
			Type:    namespace + ":SubscribeRequestItem",
			// FormatFloat with precision -1 renders the minimal number of digits that
			// round-trips exactly (e.g. 2.5 -> "2.5"), unlike the previous "%.0f" which
			// truncated every DeadBand to a whole number (2.5 -> "2").
			DeadBand:              strconv.FormatFloat(item.DeadBand, 'f', -1, 64),
			RequestedSamplingRate: item.RequestedSamplingRate,
			EnableBuffering:       item.EnableBuffering,
			ItemName:              item.ItemName,
			ItemPath:              item.ItemPath,
			ClientItemHandle:      (*ClientItemHandles)[i],
		}
	}

	// ClientRequestHandle is an option of the Subscribe request itself; merge it into a
	// copy so the caller-supplied options map is never mutated as a side effect.
	mergedOpts := mergeOptions(options, map[string]interface{}{
		"ClientRequestHandle": *ClientRequestHandle,
	})
	xmlOpts, err := newXmlOptions(namespace, "Options", mergedOpts)
	if err != nil {
		return "", err
	}

	body := xmlSubscribeRequest{
		XMLName:              xml.Name{Local: namespace + ":Subscribe"},
		ReturnValuesOnReply:  returnValuesOnReply,
		SubscriptionPingRate: subscriptionPingRate,
		Options:              xmlOpts,
		ItemList: xmlSubscribeItemList{
			XMLName:  xml.Name{Local: namespace + ":ItemList"},
			Type:     namespace + ":SubscribeRequestItemList",
			ItemPath: "",
			Items:    subscribeItems,
		},
	}
	return marshalPayload(namespace, body)
}

type xmlSubscriptionCancelRequest struct {
	XMLName             xml.Name
	ServerSubHandle     string `xml:"ServerSubHandle,attr"`
	ClientRequestHandle string `xml:"ClientRequestHandle,attr"`
}

func buildSubscriptionCancelPayload(serverSubHandle string, namespace string, ClientRequestHandle *string) (string, error) {
	body := xmlSubscriptionCancelRequest{
		XMLName:             xml.Name{Local: namespace + ":SubscriptionCancel"},
		ServerSubHandle:     serverSubHandle,
		ClientRequestHandle: *ClientRequestHandle,
	}
	return marshalPayload(namespace, body)
}

type xmlServerSubHandles struct {
	XMLName xml.Name
	Value   string `xml:",chardata"`
}

type xmlSubscriptionPolledRefreshRequest struct {
	XMLName          xml.Name
	HoldTime         string `xml:"HoldTime,attr,omitempty"`
	ReturnAllItems   bool   `xml:"ReturnAllItems,attr"`
	WaitTime         int    `xml:"WaitTime,attr"`
	Options          *xmlOptions
	ServerSubHandles xmlServerSubHandles
}

func buildSubscriptionPolledRefreshPayload(serverSubHandle string, namespace string, ClientRequestHandle *string,
	SubscriptionPingRate uint, options map[string]interface{}, ServerTime TServerTime) (string, error) {
	// "at least one handle is required" (section 3.6.1), and an empty text is none.
	if serverSubHandle == "" {
		return "", errors.New("gopcxmlda: SubscriptionPolledRefresh needs a serverSubHandle")
	}
	holdTime, err := calcHoldTime(SubscriptionPingRate, ServerTime)
	if err != nil {
		return "", err
	}

	mergedOpts := mergeOptions(options, map[string]interface{}{
		"ClientRequestHandle": *ClientRequestHandle,
	})
	xmlOpts, err := newXmlOptions(namespace, "Options", mergedOpts)
	if err != nil {
		return "", err
	}

	body := xmlSubscriptionPolledRefreshRequest{
		XMLName:        xml.Name{Local: namespace + ":SubscriptionPolledRefresh"},
		HoldTime:       holdTime,
		ReturnAllItems: false,
		WaitTime:       500,
		Options:        xmlOpts,
		ServerSubHandles: xmlServerSubHandles{
			XMLName: xml.Name{Local: namespace + ":ServerSubHandles"},
			Value:   serverSubHandle,
		},
	}
	return marshalPayload(namespace, body)
}

// calcHoldTime returns the HoldTime of a SubscriptionPolledRefresh: subscriptionPingRate
// milliseconds after the server time, or after the client time if UseClientTime is set.
// It keeps fractional seconds, as the server waits for this absolute time. Without
// UseClientTime and with a zero server time there is nothing to compute it from: the
// result is empty, and the request carries no HoldTime. A HoldTime that an xsd:dateTime can't
// express is an error, see formatXsdTime.
func calcHoldTime(subscriptionPingRate uint, ServerTime TServerTime) (string, error) {
	start := ServerTime.ServerTime
	if ServerTime.UseClientTime {
		start = time.Now()
	} else if start.IsZero() {
		return "", nil
	}
	// Seconds and nanoseconds apart, as a time.Duration overflows after about 292 years.
	seconds, milliseconds := uint64(subscriptionPingRate)/1000, int64(subscriptionPingRate%1000)
	next := time.Unix(start.Unix()+int64(seconds), int64(start.Nanosecond())+milliseconds*int64(time.Millisecond))
	holdTime, err := formatXsdTime("dateTime", next.In(start.Location()))
	if err != nil {
		return "", fmt.Errorf("gopcxmlda: HoldTime, %d ms after the time given: %w", subscriptionPingRate, err)
	}
	return holdTime, nil
}

type xmlItemID struct {
	XMLName  xml.Name
	ItemName string `xml:"ItemName,attr"`
	ItemPath string `xml:"ItemPath,attr"`
}

// opcNamespace is the target namespace of the specification's WSDL.
const opcNamespace = "http://opcfoundation.org/webservices/XMLDA/1.0/"

// xmlPropertyName renders a <PropertyNames> element. Its content is a QName, so it
// declares the OPC XML-DA namespace as default namespace: without that, an unprefixed
// name such as "accessRights" would be in no namespace instead of naming the standard
// property.
type xmlPropertyName struct {
	XMLName xml.Name
	Xmlns   string `xml:"xmlns,attr"`
	Value   string `xml:",chardata"`
}

type xmlGetPropertiesRequest struct {
	XMLName              xml.Name
	LocaleID             string `xml:"LocaleID,attr,omitempty"`
	ClientRequestHandle  string `xml:"ClientRequestHandle,attr"`
	ReturnAllProperties  bool   `xml:"ReturnAllProperties,attr"`
	ReturnPropertyValues bool   `xml:"ReturnPropertyValues,attr"`
	ReturnErrorText      bool   `xml:"ReturnErrorText,attr"`
	ItemIDs              []xmlItemID
	PropertyNames        []xmlPropertyName
}

func buildGetPropertiesPayload(s *Server, ClientRequestHandle *string, namespace string, items []TItem,
	PropertyOptions TPropertyOptions) (string, error) {
	itemIDs := make([]xmlItemID, len(items))
	for i, item := range items {
		itemIDs[i] = xmlItemID{
			XMLName:  xml.Name{Local: namespace + ":ItemIDs"},
			ItemName: item.ItemName,
			ItemPath: item.ItemPath,
		}
	}

	propertyNames := make([]xmlPropertyName, len(PropertyOptions.PropertyNames))
	for i, name := range PropertyOptions.PropertyNames {
		propertyNames[i] = xmlPropertyName{
			XMLName: xml.Name{Local: namespace + ":PropertyNames"},
			Xmlns:   opcNamespace,
			Value:   name,
		}
	}

	body := xmlGetPropertiesRequest{
		XMLName:              xml.Name{Local: namespace + ":GetProperties"},
		LocaleID:             s.localeID(),
		ClientRequestHandle:  *ClientRequestHandle,
		ReturnAllProperties:  PropertyOptions.ReturnAllProperties,
		ReturnPropertyValues: PropertyOptions.ReturnPropertyValues,
		ReturnErrorText:      PropertyOptions.ReturnErrorText,
		ItemIDs:              itemIDs,
		PropertyNames:        propertyNames,
	}
	return marshalPayload(namespace, body)
}
