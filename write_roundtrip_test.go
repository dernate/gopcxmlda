package gopcxmlda

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"log"
	"math"
	"math/big"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The tests in this file check one property: what Write sends as a <Value> is something the
// library's own decoder reads back as the value the README promises. promised holds that
// promise as rules, so the tests fail if either side moves away from the documentation.

// scalarTypes are the types a single value can be declared as in these tests.
var scalarTypes = []string{"string", "boolean", "float", "double", "decimal",
	"byte", "short", "int", "long", "unsignedByte", "unsignedShort", "unsignedInt", "unsignedLong",
	"dateTime", "date", "time", "duration", "QName", "base64Binary"}

// arrayTypes are the array types the specification defines.
var arrayTypes = []string{"ArrayOfString", "ArrayOfBoolean", "ArrayOfFloat", "ArrayOfDouble", "ArrayOfDecimal",
	"ArrayOfByte", "ArrayOfShort", "ArrayOfInt", "ArrayOfLong",
	"ArrayOfUnsignedShort", "ArrayOfUnsignedInt", "ArrayOfUnsignedLong", "ArrayOfDateTime", "ArrayOfAnyType"}

// inferredScalarTypes are the types Write infers, see setOpcXmlDaTypes.
var inferredScalarTypes = map[reflect.Type]string{
	reflect.TypeOf(""): "string", reflect.TypeOf(true): "boolean", reflect.TypeOf(time.Time{}): "dateTime",
	reflect.TypeOf(float32(0)): "float", reflect.TypeOf(float64(0)): "double",
	reflect.TypeOf(int8(0)): "byte", reflect.TypeOf(uint8(0)): "unsignedByte",
	reflect.TypeOf(int16(0)): "short", reflect.TypeOf(uint16(0)): "unsignedShort",
	reflect.TypeOf(int(0)): "int", reflect.TypeOf(int32(0)): "int",
	reflect.TypeOf(uint(0)): "unsignedInt", reflect.TypeOf(uint32(0)): "unsignedInt",
	reflect.TypeOf(int64(0)): "long", reflect.TypeOf(uint64(0)): "unsignedLong",
}

// integerLimits are the ranges the README gives for the integer types.
var integerLimits = map[string][2]*big.Int{
	"byte":  {big.NewInt(math.MinInt8), big.NewInt(math.MaxInt8)},
	"short": {big.NewInt(math.MinInt16), big.NewInt(math.MaxInt16)},
	"int":   {big.NewInt(math.MinInt32), big.NewInt(math.MaxInt32)},
	"long":  {big.NewInt(math.MinInt64), big.NewInt(math.MaxInt64)},

	"unsignedByte":  {new(big.Int), big.NewInt(math.MaxUint8)},
	"unsignedShort": {new(big.Int), big.NewInt(math.MaxUint16)},
	"unsignedInt":   {new(big.Int), big.NewInt(math.MaxUint32)},
	"unsignedLong":  {new(big.Int), new(big.Int).SetUint64(math.MaxUint64)},
}

// readInteger returns n as the Go type a single integer value is read as, or an array
// element. These are the two tables in the documentation of TValue, which differ for byte,
// unsignedByte and unsignedInt.
func readInteger(typ string, n *big.Int, element bool) interface{} {
	switch typ {
	case "byte":
		if element {
			return int8(n.Int64())
		}
		return int16(n.Int64())
	case "short":
		return int16(n.Int64())
	case "int":
		return int(n.Int64())
	case "long":
		return n.Int64()
	case "unsignedByte", "unsignedShort":
		return uint16(n.Uint64())
	case "unsignedInt":
		if element {
			return uint(n.Uint64())
		}
	}
	return n.Uint64()
}

type promise int

const (
	outOfScope promise = iota // the type can't hold the value, so nothing is promised
	arrives                   // the value is read back as the one returned by promised
	refused                   // Write returns an error and sends nothing
)

// promised returns the type value is sent as, given its declared type (empty to infer it),
// and what the README promises to be read back.
func promised(typ string, value interface{}) (sentAs string, want interface{}, p promise) {
	rv := reflect.ValueOf(value)
	_, isBytes := value.([]byte)
	isSlice := rv.Kind() == reflect.Slice
	if typ == "" {
		var known bool
		switch {
		case isBytes:
			typ, known = "base64Binary", true
		case isSlice:
			typ, known = inferredScalarTypes[rv.Type().Elem()]
			typ = "ArrayOf" + strings.ToUpper(typ[:min(1, len(typ))]) + typ[min(1, len(typ)):]
		case value != nil:
			typ, known = inferredScalarTypes[rv.Type()]
		}
		if !known {
			return "", nil, refused // nil, or a []interface{} without the type ArrayOfAnyType
		}
	}

	if !strings.HasPrefix(typ, "ArrayOf") {
		if isSlice && !(isBytes && typ == "base64Binary") {
			return typ, nil, refused
		}
		want, p = promisedScalar(typ, value, false)
		return typ, want, p
	}
	if !isSlice {
		return typ, nil, refused
	}
	var elements []interface{} // an array without elements is read as an empty, nil slice
	p = arrives
	for i := 0; i < rv.Len(); i++ {
		elem := rv.Index(i).Interface()
		var got interface{}
		var elemPromise promise
		if typ == "ArrayOfAnyType" {
			// Each element is sent in the type inferred from its Go type, and read like a
			// single value of that type: an int8 comes back as an int16.
			elemType := ""
			if _, nested := elem.([]interface{}); nested {
				elemType = "ArrayOfAnyType"
			}
			_, got, elemPromise = promised(elemType, elem)
		} else {
			elemType := strings.TrimPrefix(typ, "ArrayOf")
			got, elemPromise = promisedScalar(strings.ToLower(elemType[:1])+elemType[1:], elem, true)
		}
		switch {
		case elemPromise == outOfScope:
			return typ, nil, outOfScope
		case elemPromise == refused:
			p = refused
		}
		elements = append(elements, got)
	}
	return typ, elements, p
}

// promisedScalar is promised for a single value or, if element is set, for the element of a
// typed array.
func promisedScalar(typ string, value interface{}, element bool) (interface{}, promise) {
	rv := reflect.ValueOf(value)
	if element && rv.Kind() == reflect.Slice {
		return nil, refused // only an ArrayOfAnyType takes slices as elements
	}
	switch v := value.(type) {
	case nil:
		return nil, refused
	case []byte:
		if typ == "base64Binary" {
			return append([]byte{}, v...), arrives
		}
	case bool:
		switch typ {
		case "boolean":
			return v, arrives
		case "string":
			return strconv.FormatBool(v), arrives
		}
	case string:
		// Sent as given or not at all. Text for other types is in
		// TestWriteStringsForOtherTypesRoundTrip.
		if typ == "string" || typ == "QName" {
			if !xmlCanCarry(v) {
				return nil, refused
			}
			return v, arrives
		}
	case time.Time:
		_, offset := v.Zone()
		if offset < -14*3600 || offset > 14*3600 {
			return nil, refused
		}
		if offset%60 != 0 && typ != "date" { // sent in UTC
			v, offset = v.UTC(), 0
		}
		if typ != "time" && (v.Year() < 0 || v.Year() > 9999) {
			return nil, refused
		}
		zone := time.FixedZone("", offset/60*60)
		switch typ {
		case "dateTime":
			return v, arrives
		case "string":
			return v.Format(time.RFC3339Nano), arrives
		case "date": // the midnight of the date, in the zone of the time
			return time.Date(v.Year(), v.Month(), v.Day(), 0, 0, 0, 0, zone), arrives
		case "time": // on January 1st of year 0
			return time.Date(0, 1, 1, v.Hour(), v.Minute(), v.Second(), v.Nanosecond(), zone), arrives
		}
	case float32:
		return promisedFloat(typ, float64(v), 32, element)
	case float64:
		return promisedFloat(typ, v, 64, element)
	default:
		n := new(big.Int)
		if rv.CanInt() {
			n.SetInt64(rv.Int())
		} else {
			n.SetUint64(rv.Uint())
		}
		switch typ {
		case "string":
			return n.String(), arrives
		case "boolean": // XML Schema writes a boolean as 0 or 1, too
			if n.IsUint64() && n.Uint64() <= 1 {
				return n.Uint64() == 1, arrives
			}
		case "float":
			f, _ := new(big.Float).SetInt(n).Float32()
			return f, arrives
		case "double", "decimal":
			f, _ := new(big.Float).SetInt(n).Float64()
			return f, arrives
		}
		return promisedInteger(typ, n, element)
	}
	return nil, outOfScope
}

func promisedInteger(typ string, n *big.Int, element bool) (interface{}, promise) {
	limits, ok := integerLimits[typ]
	switch {
	case !ok:
		return nil, outOfScope
	case n.Cmp(limits[0]) < 0 || n.Cmp(limits[1]) > 0:
		return nil, refused
	}
	return readInteger(typ, n, element), arrives
}

// promisedFloat is promisedScalar for a float32 (bitSize 32) or float64 f. Except as an
// integer, a float is sent with the fewest digits that identify it among the floats of its
// size: float32(0.1) declared as double is 0.1, not 0.10000000149011612.
func promisedFloat(typ string, f float64, bitSize int, element bool) (interface{}, promise) {
	special := math.IsNaN(f) || math.IsInf(f, 0)
	digits := strconv.FormatFloat(f, 'g', -1, bitSize)
	switch typ {
	case "string":
		if special {
			digits = strings.ToUpper(strings.TrimPrefix(digits, "+")) // INF, as xsd:double writes it
			digits = strings.Replace(digits, "NAN", "NaN", 1)
		}
		return digits, arrives
	case "float":
		if !special && math.IsInf(float64(float32(f)), 0) {
			return nil, refused
		}
		nearest, err := strconv.ParseFloat(digits, 32)
		if err != nil {
			panic(err)
		}
		return float32(nearest), arrives
	case "decimal":
		if special {
			return nil, refused
		}
		fallthrough
	case "double":
		wide, err := strconv.ParseFloat(digits, 64)
		if err != nil {
			panic(err)
		}
		return wide, arrives
	}
	if _, ok := integerLimits[typ]; !ok {
		return nil, outOfScope
	}
	// The integer types have neither fractions nor infinities. A negative zero is read as 0.
	if special || f != math.Trunc(f) {
		return nil, refused
	}
	n, _ := new(big.Float).SetFloat64(f).Int(nil)
	return promisedInteger(typ, n, element)
}

// xmlCanCarry says whether the README allows text in a request.
func xmlCanCarry(text string) bool {
	return utf8.ValidString(text) && !strings.ContainsFunc(text, func(r rune) bool {
		return r < 0x20 && !strings.ContainsRune("\t\n\r", r) || r == 0xFFFE || r == 0xFFFF
	})
}

type (
	comparableTime  string
	comparableFloat struct {
		bits uint64
		size int
	}
)

// asComparable returns value in a form reflect.DeepEqual can compare: a time as its text,
// which is its instant and its offset, but not the name of its zone, and a float as its
// bits, so that NaN equals itself and 0 is not -0.
func asComparable(value interface{}) interface{} {
	switch v := value.(type) {
	case time.Time:
		return comparableTime(v.Format(time.RFC3339Nano))
	case float32:
		if v != v {
			return comparableFloat{size: -32}
		}
		return comparableFloat{uint64(math.Float32bits(v)), 32}
	case float64:
		if v != v {
			return comparableFloat{size: -64}
		}
		return comparableFloat{math.Float64bits(v), 64}
	case []interface{}:
		if v == nil {
			return v
		}
		elements := make([]interface{}, len(v))
		for i := range v {
			elements[i] = asComparable(v[i])
		}
		return elements
	}
	return value
}

// discardLog drops what the library logs until the test ends, for tests with very many errors.
func discardLog(t testing.TB) {
	out := log.Writer()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(out) })
}

// writeRecorder is a server that accepts every Write and keeps the last request.
type writeRecorder struct {
	server   *Server
	request  []byte
	requests int
}

func newWriteRecorder(t testing.TB) *writeRecorder {
	t.Helper()
	r := &writeRecorder{}
	s, ts := newTestServer(t, func(w http.ResponseWriter, req *http.Request) {
		r.request, _ = io.ReadAll(req.Body)
		r.requests++
		_, _ = w.Write([]byte(soapEnvelope(`<WriteResponse/>`)))
	})
	t.Cleanup(ts.Close)
	r.server = s
	return r
}

// send writes one item per value and says whether the values were sent: Write either returns
// an error before it contacts the server or sends a well-formed request.
func (r *writeRecorder) send(t *testing.T, values ...TValue) error {
	t.Helper()
	r.requests = 0
	crh := "crh1"
	items, handles := make([]TItem, len(values)), make([]string, len(values))
	for i, value := range values {
		items[i] = TItem{ItemName: "Plant/A" + strconv.Itoa(i), Value: value}
		handles[i] = "h" + strconv.Itoa(i)
	}
	if _, err := r.server.Write(context.Background(), items, &crh, &handles, "ns1", nil); err != nil {
		if r.requests != 0 {
			t.Fatalf("%v: error after contacting the server: %v", values, err)
		}
		return err
	}
	if r.requests != 1 {
		t.Fatalf("%v: expected 1 request, got %d", values, r.requests)
	}
	for d := xml.NewDecoder(bytes.NewReader(r.request)); ; {
		if _, err := d.Token(); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			t.Fatalf("%v: the request is not well-formed: %v\n%s", values, err, r.request)
		}
	}
}

// roundTrip sends values and returns what the library's own decoder reads from the request.
func (r *writeRecorder) roundTrip(t *testing.T, values []TValue) []TValue {
	t.Helper()
	if err := r.send(t, values...); err != nil {
		t.Fatalf("expected the values to be sent: %v", err)
	}
	var request struct {
		Values []TValue `xml:"Body>Write>ItemList>Items>Value"`
	}
	if err := xml.Unmarshal(r.request, &request); err != nil || len(request.Values) != len(values) {
		t.Fatalf("%v: expected %d readable values, got %d, %v", values, len(values), len(request.Values), err)
	}
	return request.Values
}

// checkRead sends values and checks that they are read back as want. The read values can be
// written back, too, and keep their type then.
func (r *writeRecorder) checkRead(t *testing.T, values, want []TValue) {
	t.Helper()
	read := r.roundTrip(t, values)
	again := r.roundTrip(t, read)
	for i, value := range values {
		if read[i].Type != want[i].Type || !reflect.DeepEqual(asComparable(read[i].Value), asComparable(want[i].Value)) {
			t.Errorf("%T(%v) as %q: expected %s %#v, got %s %#v", value.Value, value.Value, value.Type,
				want[i].Type, want[i].Value, read[i].Type, read[i].Value)
			continue
		}
		wantAgain := want[i].Value
		if want[i].Type == "ArrayOfAnyType" {
			// Only the Go values of its elements are kept, not their types.
			_, wantAgain, _ = promised("ArrayOfAnyType", read[i].Value)
		}
		if again[i].Type != want[i].Type || !reflect.DeepEqual(asComparable(again[i].Value), asComparable(wantAgain)) {
			t.Errorf("%T(%v) as %q: expected %s %#v after writing the read value back, got %s %#v", value.Value, value.Value,
				value.Type, want[i].Type, wantAgain, again[i].Type, again[i].Value)
		}
	}
}

// checkPromises checks what is promised for values and returns those that arrive.
func (r *writeRecorder) checkPromises(t *testing.T, values ...TValue) []TValue {
	t.Helper()
	var arriving, want []TValue
	for _, value := range values {
		switch sentAs, read, p := promised(value.Type, value.Value); p {
		case arrives:
			arriving = append(arriving, value)
			want = append(want, TValue{Type: sentAs, Value: read})
		case refused:
			if r.send(t, value) == nil {
				t.Errorf("%T(%v) as %q: expected an error, but it was sent", value.Value, value.Value, value.Type)
			}
		}
	}
	if len(arriving) > 0 {
		r.checkRead(t, arriving, want)
	}
	return arriving
}

// integerAs returns n as a value of the integer type typ, the zero Value if it doesn't fit.
func integerAs(typ reflect.Type, n *big.Int) reflect.Value {
	v := reflect.New(typ).Elem()
	switch {
	case v.CanInt() && n.IsInt64() && !v.OverflowInt(n.Int64()):
		v.SetInt(n.Int64())
	case v.CanUint() && n.IsUint64() && !v.OverflowUint(n.Uint64()):
		v.SetUint(n.Uint64())
	default:
		return reflect.Value{}
	}
	return v
}

// roundTripValues are representative values of every Go type Write knows.
func roundTripValues() []interface{} {
	utc := time.Date(2026, 9, 25, 15, 38, 6, 0, time.UTC)
	fraction := time.Date(2026, 9, 25, 23, 59, 59, 123456789, time.FixedZone("", 5*3600+45*60))
	west := time.Date(2024, 2, 29, 0, 0, 0, 5e8, time.FixedZone("", -(3*3600+30*60)))
	localMean := time.Date(1890, 1, 1, 0, 0, 0, 0, time.FixedZone("", 53*60+28))
	localMeanWest := time.Date(1890, 1, 1, 23, 59, 59, 1, time.FixedZone("", -(44*60+30)))
	tooFarEast := time.Date(2026, 9, 25, 15, 38, 6, 0, time.FixedZone("", 14*3600+60))
	year10000 := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	wide := uint64(math.MaxUint32) + 1 // more than an unsignedInt, if uint has 64 bits
	values := []interface{}{
		false, true,
		"", "text", " padded\t", "a < b && c > \"d\" 'e' ]]>", "line\nbreak\r\n", "Größe 20 °C 温度 😀", "\uFFFD",
		"\x00", "bell \a", "\uFFFE", "\xff",
		[]byte(nil), []byte{}, []byte{0}, []byte{0, 127, 128, 255},
		utc, fraction, west, localMean, localMeanWest, tooFarEast, year10000, year10000.AddDate(-10000, 0, 0),
		year10000.AddDate(-10001, 0, 0), time.Time{}, time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC),
		float32(0), float32(math.Copysign(0, -1)), float32(1.5), float32(-0.1), float32(16777216), float32(math.MaxFloat32),
		float32(math.SmallestNonzeroFloat32), float32(math.Inf(1)), float32(math.Inf(-1)), float32(math.NaN()),
		0.0, math.Copysign(0, -1), 2.25, -0.1, 1e6, 1e21, float64(1 << 60), math.MaxFloat32, 3.4028236e38, math.MaxFloat64, math.SmallestNonzeroFloat64,
		math.Inf(1), math.Inf(-1), math.NaN(),

		[]bool{}, []bool{true, false}, []string{}, []string{"", "a<b", "温度"}, []string{"ok", "\x01"},
		[]time.Time{}, []time.Time{utc, fraction, west, localMean}, []time.Time{utc, year10000}, []interface{}{[]time.Time{tooFarEast}},
		[]float32{}, []float32{0, -0.1, math.MaxFloat32}, []float32{float32(math.Inf(-1)), float32(math.NaN())},
		[]float64{}, []float64{1, -2}, []float64{0, -0.1, math.MaxFloat64}, []float64{math.Inf(1), math.NaN()},

		nil, []interface{}(nil), []interface{}{}, []interface{}{nil}, []interface{}{1, nil}, []interface{}{true, false},
		[]interface{}{1, int64(2), uint8(3)}, []interface{}{0.5, float32(2.5)}, []interface{}{"a", "b"}, []interface{}{utc, west},
		[]interface{}{int8(-1), uint8(2), int16(-3), uint16(4), -5, uint(6), int32(-7), uint32(8), int64(-9), uint64(10),
			float32(0.1), 0.1, true, "x<y", fraction, []byte{1, 2}},
		[]interface{}{[]int{1, 2}, []uint8{3}, []int8{-4}, []uint{5}, []string{}, []interface{}{}, []interface{}{"y", []interface{}{int8(1)}}},
		[]interface{}{[]uint{uint(wide)}}, []interface{}{[]interface{}{1, nil}}, []interface{}{[]interface{}{"\x02"}},
	}
	// Every integer type with its own limits, and the 64-bit ones and int with those of every
	// XML Schema type and the numbers next to them.
	for typ, sent := range inferredScalarTypes {
		if k := typ.Kind(); k < reflect.Int || k > reflect.Uint64 {
			continue
		}
		limits := []*big.Int{big.NewInt(0), big.NewInt(1), integerLimits[sent][0], integerLimits[sent][1]}
		slice := reflect.MakeSlice(reflect.SliceOf(typ), 0, 3)
		values = append(values, slice.Interface(), reflect.Append(slice, integerAs(typ, limits[0]), integerAs(typ, limits[2]),
			integerAs(typ, limits[3])).Interface())
		if sent == "long" || sent == "unsignedLong" || typ.Kind() == reflect.Int {
			for _, r := range integerLimits {
				limits = append(limits, r[0], r[1], new(big.Int).Sub(r[0], big.NewInt(1)), new(big.Int).Add(r[1], big.NewInt(1)))
			}
		}
		seen := map[string]bool{}
		for _, n := range limits {
			if v := integerAs(typ, n); v.IsValid() && !seen[n.String()] {
				seen[n.String()] = true
				values = append(values, v.Interface())
			}
		}
	}
	return values
}

// TestWrittenValuesAreReadBackAsDocumented writes every representative value without a type
// and with every type there is.
func TestWrittenValuesAreReadBackAsDocumented(t *testing.T) {
	discardLog(t)
	r := newWriteRecorder(t)
	values := roundTripValues()
	for _, typ := range append(append([]string{""}, scalarTypes...), arrayTypes...) {
		name := typ
		if typ == "" {
			name = "inferred"
		}
		t.Run(name, func(t *testing.T) {
			arrived := map[string]bool{}
			typed := make([]TValue, len(values))
			for i, value := range values {
				typed[i] = TValue{Type: typ, Value: value}
			}
			for _, value := range r.checkPromises(t, typed...) {
				arrived[reflect.TypeOf(value.Value).String()] = true
			}
			// The expectations must not be empty: without a type, every Go type arrives.
			want := 1
			switch typ {
			case "":
				want = 2 * len(inferredScalarTypes) // each as a single value and as a slice
			case "duration":
				want = 0 // only from a string, see TestWriteStringsForOtherTypesRoundTrip
			}
			if len(arrived) < want {
				t.Errorf("expected values of at least %d Go types to arrive, got %v", want, arrived)
			}
		})
	}
}

// TestWriteStringsForOtherTypesRoundTrip checks strings declared as another type: they are
// sent as given, so they are read back as what the text means in that type.
func TestWriteStringsForOtherTypesRoundTrip(t *testing.T) {
	var values, want []TValue
	utc := time.Date(2026, 9, 25, 15, 38, 6, 5e8, time.UTC)
	for _, tc := range []struct {
		typ, text       string
		scalar, element interface{} // element is nil if there is no array type
	}{
		{"boolean", "true", true, true},
		{"boolean", "0", false, false},
		{"byte", "-128", int16(-128), int8(-128)},
		{"short", "32767", int16(32767), int16(32767)},
		{"int", " -5 ", -5, -5},
		{"long", "9223372036854775807", int64(math.MaxInt64), int64(math.MaxInt64)},
		{"unsignedByte", "255", uint16(255), nil},
		{"unsignedShort", "65535", uint16(65535), uint16(65535)},
		{"unsignedInt", "4294967295", uint64(math.MaxUint32), uint(math.MaxUint32)},
		{"unsignedLong", "18446744073709551615", uint64(math.MaxUint64), uint64(math.MaxUint64)},
		{"float", "1.5e3", float32(1500), float32(1500)},
		{"double", "-INF", math.Inf(-1), math.Inf(-1)},
		{"double", "NaN", math.NaN(), math.NaN()},
		{"decimal", ".5", 0.5, 0.5},
		{"decimal", "\t+5.\n", 5.0, 5.0},
		// A decimal is held as a float64.
		{"decimal", "922337203685477.5807", 922337203685477.6, 922337203685477.6},
		// Without a zone, UTC applies.
		{"dateTime", "2026-09-25T15:38:06.5", utc, utc},
		{"dateTime", "2026-09-25T17:38:06.5+02:00", utc.In(time.FixedZone("", 7200)), utc.In(time.FixedZone("", 7200))},
		{"date", "2026-09-25", time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC), nil},
		{"time", "15:38:06.5", time.Date(0, 1, 1, 15, 38, 6, 5e8, time.UTC), nil},
		{"duration", " P1DT2H\n", "P1DT2H", nil}, // without the whitespace around it
		{"QName", "xsd:int", "xsd:int", nil},
		{"base64Binary", "AP8=", []byte{0, 255}, nil},
	} {
		values = append(values, TValue{Type: tc.typ, Value: tc.text})
		want = append(want, TValue{Type: tc.typ, Value: tc.scalar})
		if tc.element != nil {
			arrayType := "ArrayOf" + strings.ToUpper(tc.typ[:1]) + tc.typ[1:]
			values = append(values, TValue{Type: arrayType, Value: []string{tc.text, tc.text}})
			want = append(want, TValue{Type: arrayType, Value: []interface{}{tc.element, tc.element}})
		}
	}
	newWriteRecorder(t).checkRead(t, values, want)
}

// fuzzedInput are the raw values FuzzWriteRoundTrip makes its values of.
type fuzzedInput struct {
	i int64
	u uint64
	f float64
	s string
	b []byte
}

// time returns a time in the years -1000 to 11000 and a zone of up to 15 hours, in every
// other case of whole minutes.
func (in fuzzedInput) time() time.Time {
	first := time.Date(-1000, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	last := time.Date(11000, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	seconds := first + int64(uint64(in.i)%uint64(last-first))
	offset := int(int64(in.u/1e9%1801)-900) * 60
	if in.u/1e9/1801%2 == 1 {
		offset = offset * 59 / 60
	}
	return time.Unix(seconds, int64(in.u%1e9)).In(time.FixedZone("", offset))
}

// fuzzedShapes are the Go types FuzzWriteRoundTrip writes, with the types it declares.
var fuzzedShapes = func() []struct {
	value func(in fuzzedInput) interface{}
	types []string
} {
	numbers := append([]string{""}, scalarTypes[:13]...)
	arrays := append([]string{""}, arrayTypes...)
	texts := []string{"", "string", "QName"}
	times := []string{"", "dateTime", "date", "time", "string"}
	return []struct {
		value func(in fuzzedInput) interface{}
		types []string
	}{
		{func(in fuzzedInput) interface{} { return int8(in.i) }, numbers},
		{func(in fuzzedInput) interface{} { return int16(in.i) }, numbers},
		{func(in fuzzedInput) interface{} { return int32(in.i) }, numbers},
		{func(in fuzzedInput) interface{} { return int64(in.i) }, numbers},
		{func(in fuzzedInput) interface{} { return int(in.i) }, numbers},
		{func(in fuzzedInput) interface{} { return uint8(in.u) }, numbers},
		{func(in fuzzedInput) interface{} { return uint16(in.u) }, numbers},
		{func(in fuzzedInput) interface{} { return uint32(in.u) }, numbers},
		{func(in fuzzedInput) interface{} { return uint64(in.u) }, numbers},
		{func(in fuzzedInput) interface{} { return uint(in.u) }, numbers},
		{func(in fuzzedInput) interface{} { return float32(in.f) }, numbers},
		{func(in fuzzedInput) interface{} { return in.f }, numbers},
		{func(in fuzzedInput) interface{} { return in.i&1 == 1 }, []string{"", "boolean", "string"}},
		{func(in fuzzedInput) interface{} { return in.s }, texts},
		{func(in fuzzedInput) interface{} { return in.b }, []string{"", "base64Binary", "ArrayOfAnyType", "ArrayOfByte"}},
		{func(in fuzzedInput) interface{} { return in.time() }, times},
		{func(in fuzzedInput) interface{} { return []int64{in.i, 0} }, arrays},
		{func(in fuzzedInput) interface{} { return []uint64{in.u, 0} }, arrays},
		{func(in fuzzedInput) interface{} { return []float32{float32(in.f)} }, arrays},
		{func(in fuzzedInput) interface{} { return []float64{in.f, 1} }, arrays},
		{func(in fuzzedInput) interface{} { return []string{in.s, ""} }, []string{"", "ArrayOfString", "ArrayOfAnyType"}},
		{func(in fuzzedInput) interface{} { return []time.Time{in.time()} }, []string{"", "ArrayOfDateTime", "ArrayOfAnyType", "ArrayOfString"}},
		{func(in fuzzedInput) interface{} {
			return []interface{}{int8(in.i), uint8(in.u), in.i, in.u, float32(in.f), in.f, in.s, in.b, in.time(),
				[]string{in.s}, []interface{}{in.f, []int8{int8(in.i)}}, []interface{}{}}
		}, []string{"ArrayOfAnyType"}},
	}
}()

// shapeOf returns the index in fuzzedShapes of the shape that writes values of the Go type of
// sample, so that a seed doesn't depend on the order of the shapes.
func shapeOf(f *testing.F, sample interface{}) byte {
	f.Helper()
	for i, shape := range fuzzedShapes {
		if reflect.TypeOf(shape.value(fuzzedInput{})) == reflect.TypeOf(sample) {
			return byte(i)
		}
	}
	f.Fatalf("no shape writes a %T", sample)
	return 0
}

// FuzzWriteRoundTrip checks the property of TestWrittenValuesAreReadBackAsDocumented for
// generated values: Write either returns an error without contacting the server, or sends a
// well-formed request whose value is read back as documented. The seeds cover every Go type
// and every declared type.
func FuzzWriteRoundTrip(f *testing.F) {
	discardLog(f)
	seeded := map[string]bool{}
	for goType, shape := range fuzzedShapes {
		for declared, typ := range shape.types {
			if declared == 0 || !seeded[typ] {
				seeded[typ] = true
				f.Add(byte(goType), byte(declared), int64(-3), uint64(5), 1.5, "a < b ]]> °\r\n", []byte{0, 255})
			}
		}
	}
	f.Add(shapeOf(f, ""), byte(0), int64(0), uint64(0), 0.0, "\xff", []byte(nil))
	f.Add(shapeOf(f, []string{}), byte(1), int64(math.MinInt64), uint64(math.MaxUint64), math.Inf(1), "\uFFFF", []byte{})
	f.Add(shapeOf(f, []interface{}{}), byte(0), int64(math.MaxInt64), uint64(math.MaxUint64), math.NaN(), "", []byte("x"))

	r := newWriteRecorder(f)
	f.Fuzz(func(t *testing.T, goType, declared byte, i int64, u uint64, fl float64, s string, b []byte) {
		shape := fuzzedShapes[int(goType)%len(fuzzedShapes)]
		value := TValue{
			Type:  shape.types[int(declared)%len(shape.types)],
			Value: shape.value(fuzzedInput{i, u, fl, s, b}),
		}
		r.checkPromises(t, value)
		if _, _, p := promised(value.Type, value.Value); p == outOfScope {
			_ = r.send(t, value) // still well-formed or not sent at all
		}
	})
}
