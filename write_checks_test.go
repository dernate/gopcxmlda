package gopcxmlda

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// zoneOf returns a zone with the given offset from UTC.
func zoneOf(hours, minutes, seconds int) *time.Location {
	return time.FixedZone("", hours*3600+minutes*60+seconds)
}

// TestTimeWithSecondsInItsOffsetIsSentInUTC pins down that a time whose zone offset is not a
// whole number of minutes, such as a historical local mean time, is sent as the same instant
// in UTC: the zone designator of XML Schema Part 2 (section 3.2.7.3) has no seconds. All
// others keep their zone. A date is no instant and keeps its day instead.
func TestTimeWithSecondsInItsOffsetIsSentInUTC(t *testing.T) {
	east := time.Date(1890, 1, 1, 0, 30, 0, 0, zoneOf(0, 53, 28))
	west := time.Date(1890, 1, 1, 23, 30, 0, 5e8, zoneOf(0, -44, -30))
	whole := time.Date(2026, 9, 25, 15, 38, 6, 0, zoneOf(5, 45, 0))
	r := newWriteRecorder(t)
	for _, tc := range []struct {
		value TValue
		want  string
	}{
		{TValue{Value: east}, `:dateTime">1889-12-31T23:36:32Z<`},
		{TValue{Value: west}, `:dateTime">1890-01-02T00:14:30.5Z<`},
		{TValue{Type: "time", Value: east}, `:time">23:36:32Z<`},
		{TValue{Type: "string", Value: east}, `:string">1889-12-31T23:36:32Z<`},
		{TValue{Value: []time.Time{whole, east}}, `<ns1:dateTime>2026-09-25T15:38:06+05:45</ns1:dateTime><ns1:dateTime>1889-12-31T23:36:32Z<`},
		{TValue{Type: "ArrayOfAnyType", Value: []interface{}{east}}, `:dateTime">1889-12-31T23:36:32Z<`},
		{TValue{Type: "date", Value: east}, `:date">1890-01-01+00:53<`},
		{TValue{Type: "date", Value: west}, `:date">1890-01-01-00:44<`},

		{TValue{Value: whole}, `:dateTime">2026-09-25T15:38:06+05:45<`},
		{TValue{Type: "time", Value: whole}, `:time">15:38:06+05:45<`},
		{TValue{Type: "date", Value: whole}, `:date">2026-09-25+05:45<`},
	} {
		if err := r.send(t, tc.value); err != nil {
			t.Errorf("%v as %q: %v", tc.value.Value, tc.value.Type, err)
		} else if !strings.Contains(string(r.request), tc.want) {
			t.Errorf("%v as %q: expected %s in %s", tc.value.Value, tc.value.Type, tc.want, r.request)
		}
	}

	holdTime, err := calcHoldTime(500, TServerTime{ServerTime: east})
	if want := "1889-12-31T23:36:32.5Z"; err != nil || holdTime != want {
		t.Errorf("expected HoldTime %s, got %q, %v", want, holdTime, err)
	}
}

// TestTimeXMLSchemaCannotExpressIsAnError pins down that nothing is sent for a time whose
// year has not four digits or whose offset exceeds 14:00, which the library couldn't read
// back either. A time of day has no year, so only its offset counts.
func TestTimeXMLSchemaCannotExpressIsAnError(t *testing.T) {
	discardLog(t)
	r := newWriteRecorder(t)
	at := func(year int, zone *time.Location) time.Time { return time.Date(year, 6, 1, 12, 0, 0, 0, zone) }
	eastmost, westmost := zoneOf(14, 0, 0), zoneOf(-14, 0, 0)
	for name, tc := range map[string]struct {
		time     time.Time
		ok       bool   // as a dateTime or date
		okAsTime bool   // as a time
		want     string // in the error
	}{
		"year 0":                       {at(0, time.UTC), true, true, ""},
		"year 9999":                    {at(9999, time.UTC), true, true, ""},
		"+14:00":                       {at(2026, eastmost), true, true, ""},
		"-14:00":                       {at(2026, westmost), true, true, ""},
		"year 0 in its own zone":       {time.Date(0, 1, 1, 0, 0, 0, 0, eastmost), true, true, ""},
		"last instant in its own zone": {time.Date(9999, 12, 31, 23, 59, 59, 999999999, westmost), true, true, ""},
		"year -1":                      {at(-1, time.UTC), false, true, "year"},
		"year 10000":                   {at(10000, time.UTC), false, true, "year"},
		"far future":                   {time.Unix(1<<62, 0), false, true, "year"},
		"+14:01":                       {at(2026, zoneOf(14, 1, 0)), false, false, "14:00"},
		"-14:01":                       {at(2026, zoneOf(-14, -1, 0)), false, false, "14:00"},
		"+14:00:01":                    {at(2026, zoneOf(14, 0, 1)), false, false, "14:00"},
		"-14:00:01":                    {at(2026, zoneOf(-14, 0, -1)), false, false, "14:00"},
		"+99:00":                       {at(2026, zoneOf(99, 0, 0)), false, false, "14:00"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, value := range []TValue{
				{Value: tc.time},
				{Type: "date", Value: tc.time},
				{Type: "time", Value: tc.time},
				{Value: []time.Time{tc.time}},
				{Type: "ArrayOfAnyType", Value: []interface{}{tc.time}},
			} {
				ok := tc.ok
				if value.Type == "time" {
					ok = tc.okAsTime
				}
				err := r.send(t, value)
				if ok && err != nil {
					t.Errorf("as %q: %v", value.Type, err)
				}
				if !ok && (err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "Plant/A0")) {
					t.Errorf("as %q: expected an error naming the item and %q, got %v", value.Type, tc.want, err)
				}
			}
			holdTime, err := calcHoldTime(0, TServerTime{ServerTime: tc.time})
			if ok := err == nil; ok != tc.ok {
				t.Errorf("HoldTime: got %q, %v", holdTime, err)
			}
		})
	}

	// Only in UTC is the year of this one outside the range.
	if err := r.send(t, TValue{Value: time.Date(9999, 12, 31, 23, 59, 59, 0, zoneOf(0, -1, -15))}); err == nil {
		t.Error("expected an error for a time in year 10000 in UTC")
	}
}

// TestTimeOptionOutsideTheYearsIsAnError applies the same rule to a time.Time option, for
// every method with options. It is sent in UTC, so its offset can't be too large.
func TestTimeOptionOutsideTheYearsIsAnError(t *testing.T) {
	r := newWriteRecorder(t)
	ctx, items := context.Background(), []TItem{{ItemName: "Plant/A", Value: TValue{Value: 1}}}
	for name, call := range map[string]func(options map[string]interface{}) error{
		"Read": func(options map[string]interface{}) error {
			_, err := buildReadPayload(r.server, new(string), &[]string{"h0"}, "ns1", items, options)
			return err
		},
		"Write": func(options map[string]interface{}) error {
			_, err := r.server.Write(ctx, items, new(string), &[]string{"h0"}, "ns1", options)
			return err
		},
		"Subscribe": func(options map[string]interface{}) error {
			_, err := buildSubscribePayload("ns1", items, new(string), &[]string{"h0"}, false, 0, options)
			return err
		},
		"SubscriptionPolledRefresh": func(options map[string]interface{}) error {
			_, err := buildSubscriptionPolledRefreshPayload("sub1", "ns1", new(string), 0, options, TServerTime{})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, deadline := range []time.Time{
				time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC),
				time.Date(-1, 12, 31, 0, 0, 0, 0, time.UTC),
				time.Date(9999, 12, 31, 23, 0, 0, 0, zoneOf(-2, 0, 0)), // year 10000 in UTC
			} {
				r.requests = 0
				err := call(map[string]interface{}{"RequestDeadline": deadline})
				if err == nil || !strings.Contains(err.Error(), "RequestDeadline") || r.requests != 0 {
					t.Errorf("%v: expected an error naming the option and no request, got %v, %d requests", deadline, err, r.requests)
				}
			}
			for _, deadline := range []time.Time{
				time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC),
				time.Date(2026, 6, 1, 0, 0, 0, 0, zoneOf(15, 0, 0)),
			} {
				if err := call(map[string]interface{}{"RequestDeadline": deadline}); err != nil {
					t.Errorf("%v: %v", deadline, err)
				}
			}
		})
	}
}

// checkSent sends value and checks its text: want is what stands between the tags of a single
// value or of the last array element, or empty if value has to be refused.
func (r *writeRecorder) checkSent(t *testing.T, value TValue, want string) {
	t.Helper()
	err := r.send(t, value)
	switch {
	case want == "" && err == nil:
		t.Errorf("%T(%v) as %q: expected an error, but it was sent: %s", value.Value, value.Value, value.Type, r.request)
	case want == "" && !strings.Contains(err.Error(), "Plant/A0"):
		t.Errorf("%T(%v) as %q: expected the error to name the item: %v", value.Value, value.Value, value.Type, err)
	case want != "" && err != nil:
		t.Errorf("%T(%v) as %q: %v", value.Value, value.Value, value.Type, err)
	case want != "" && !strings.Contains(string(r.request), ">"+want+"</"):
		t.Errorf("%T(%v) as %q: expected %s in %s", value.Value, value.Value, value.Type, want, r.request)
	}
}

// TestWriteNumbersThatDoNotFitTheirType pins down which numbers are sent as float and as the
// integer types (p. 23, section 2.7.1): a float holds what rounds to a finite float32, and
// INF and NaN, and the integer types have neither fractions, INF nor NaN, and the unsigned
// ones no negative zero. Text of the caller's own is not checked.
func TestWriteNumbersThatDoNotFitTheirType(t *testing.T) {
	discardLog(t)
	type level float64
	type ratio float32
	negativeZero := math.Copysign(0, -1)
	r := newWriteRecorder(t)
	for _, tc := range []struct {
		typ   string
		value interface{}
		want  string // empty if it is an error
	}{
		{"float", math.MaxFloat32, "3.4028234663852886e+38"},
		{"float", -math.MaxFloat32, "-3.4028234663852886e+38"},
		{"float", 3.4028235e38, "3.4028235e+38"}, // rounds to math.MaxFloat32
		{"float", 3.4028236e38, ""},
		{"float", -3.4028236e38, ""},
		{"float", 1e39, ""},
		{"float", math.MaxFloat64, ""},
		{"float", level(1e39), ""},
		{"float", level(1.5), "1.5"},
		{"float", 1e-300, "1e-300"}, // rounds to 0
		{"float", math.Inf(1), "INF"},
		{"float", math.Inf(-1), "-INF"},
		{"float", math.NaN(), "NaN"},
		{"float", float32(math.MaxFloat32), "3.4028235e+38"},
		{"float", "1e39", "1e39"},
		{"double", 1e39, "1e+39"},
		{"double", math.Inf(1), "INF"},
		{"double", math.NaN(), "NaN"},
	} {
		r.checkSent(t, TValue{Type: tc.typ, Value: tc.value}, tc.want)
		array := "ArrayOf" + strings.ToUpper(tc.typ[:1]) + tc.typ[1:]
		if _, named := tc.value.(level); !named { // elements must be of the basic types
			r.checkSent(t, TValue{Type: array, Value: []interface{}{1.5, tc.value}}, tc.want)
		}
	}

	for typ := range integerTypes {
		zero := "-0"
		if strings.HasPrefix(typ, "unsigned") {
			zero = "0"
		}
		for _, tc := range []struct {
			value interface{}
			want  string
		}{
			{1.5, ""}, {-0.5, ""}, {float32(0.1), ""}, {math.SmallestNonzeroFloat64, ""},
			{math.Inf(1), ""}, {math.Inf(-1), ""}, {math.NaN(), ""}, {float32(math.Inf(1)), ""}, {float32(math.NaN()), ""},
			{level(1.5), ""}, {ratio(math.NaN()), ""}, {big.NewFloat(1.5), ""}, {big.NewRat(1, 4), ""},
			{level(1e6), ""}, // its text is 1e+06, as for a decimal
			{100.0, "100"}, {float32(100), "100"}, {level(100), "100"}, {big.NewFloat(100), "100"},
			{negativeZero, zero}, {float32(negativeZero), zero}, {level(negativeZero), zero},
			{"1.5", "1.5"}, {"NaN", "NaN"}, {"-0", "-0"}, {" 5 ", " 5 "},
		} {
			r.checkSent(t, TValue{Type: typ, Value: tc.value}, tc.want)
			switch tc.value.(type) {
			case float64, float32, string:
				if typ != "unsignedByte" { // there is no array of it
					array := "ArrayOf" + strings.ToUpper(typ[:1]) + typ[1:]
					r.checkSent(t, TValue{Type: array, Value: []interface{}{1, tc.value}}, tc.want)
				}
			}
		}
	}
}

// TestNamedByteSliceIsSentAsBase64Binary pins down that a named type of []byte is sent like a
// []byte: OPC XML-DA has no ArrayOfUnsignedByte (p. 25, section 2.7.3).
func TestNamedByteSliceIsSentAsBase64Binary(t *testing.T) {
	type raw []byte
	r := newWriteRecorder(t)
	var values, want []TValue
	for _, value := range []interface{}{raw{0, 255}, json.RawMessage{0, 255}, net.IP{0, 255}} {
		values = append(values, TValue{Value: value}, TValue{Type: "base64Binary", Value: value},
			TValue{Type: "ArrayOfAnyType", Value: []interface{}{value}})
		single := TValue{Type: "base64Binary", Value: []byte{0, 255}}
		want = append(want, single, single, TValue{Type: "ArrayOfAnyType", Value: []interface{}{[]byte{0, 255}}})
	}
	values = append(values, TValue{Value: raw(nil)}, TValue{Value: raw{}})
	want = append(want, TValue{Type: "base64Binary", Value: []byte{}}, TValue{Type: "base64Binary", Value: []byte{}})
	r.checkRead(t, values, want)

	// As with a []byte, another type set by the caller still applies.
	r.checkSent(t, TValue{Type: "ArrayOfByte", Value: raw{1, 2}}, "2")
	r.checkSent(t, TValue{Type: "string", Value: net.IP{192, 0, 2, 1}}, "")
}

// TestNamedSlicesOfOtherElements pins down how other named slices and arrays are inferred: a
// slice by the type of its elements, like an unnamed one, an array not at all.
func TestNamedSlicesOfOtherElements(t *testing.T) {
	discardLog(t)
	type ints []int
	type four [4]byte
	r := newWriteRecorder(t)
	r.checkRead(t, []TValue{{Value: ints{1, 2}}, {Value: ints{}}},
		[]TValue{{Type: "ArrayOfInt", Value: []interface{}{1, 2}}, {Type: "ArrayOfInt", Value: []interface{}(nil)}})
	for _, value := range []interface{}{four{}, [4]byte{}, [2]int{}} {
		r.checkSent(t, TValue{Value: value}, "")
	}
}

// nestedSlices returns content inside the given number of []interface{} levels.
func nestedSlices(levels int, content ...interface{}) []interface{} {
	value := content
	for i := 1; i < levels; i++ {
		value = []interface{}{value}
	}
	return value
}

// TestWriteDepthIsTheOneThatCanBeRead pins down that a value nests at most 64 levels, the
// limit for reading (see TestValueDepthIsTheDocumentedOne): the value is the first level, and
// the elements of an ArrayOfAnyType are one level below it, whatever they are.
func TestWriteDepthIsTheOneThatCanBeRead(t *testing.T) {
	discardLog(t)
	r := newWriteRecorder(t)
	for name, tc := range map[string]struct {
		content, read []interface{} // of the innermost array
		levels        int           // of arrays that are allowed
	}{
		"empty array": {nil, nil, 64},
		"scalar":      {[]interface{}{7}, []interface{}{7}, 63},
		"typed array": {[]interface{}{[]int{7}}, []interface{}{[]interface{}{7}}, 63},
		"bytes":       {[]interface{}{[]byte{7}}, []interface{}{[]byte{7}}, 63},
	} {
		t.Run(name, func(t *testing.T) {
			// Not checkRead: the typed array is read as a []interface{}, whose elements need a
			// level of their own when it is written back.
			read := r.roundTrip(t, []TValue{{Type: "ArrayOfAnyType", Value: nestedSlices(tc.levels, tc.content...)}})
			if want := nestedSlices(tc.levels, tc.read...); !reflect.DeepEqual(read[0].Value, interface{}(want)) {
				t.Errorf("expected %v, got %v", want, read[0].Value)
			}

			for _, levels := range []int{tc.levels + 1, 3000} {
				err := r.send(t, TValue{Type: "ArrayOfAnyType", Value: nestedSlices(levels, tc.content...)})
				if err == nil || !strings.Contains(err.Error(), "more than 64 levels") || !strings.Contains(err.Error(), "Plant/A0") {
					t.Errorf("%d levels: expected an error naming the item and the limit, got %v", levels, err)
				}
			}
		})
	}

	// Without a limit, a slice that contains itself would never end.
	loop := []interface{}{1, nil}
	loop[1] = loop
	if err := r.send(t, TValue{Type: "ArrayOfAnyType", Value: loop}); err == nil {
		t.Error("expected an error for a slice that contains itself")
	}

	// Arrays next to each other don't add up.
	siblings := make([]interface{}, 65)
	for i := range siblings {
		siblings[i] = []interface{}{7}
	}
	r.checkRead(t, []TValue{{Type: "ArrayOfAnyType", Value: siblings}}, []TValue{{Type: "ArrayOfAnyType", Value: siblings}})
}

// TestHoldTimeOutsideTheYearsIsAnError pins down that a hold offset whose HoldTime a dateTime
// can't express is an error, and that every other one is added without an overflow: 300 years
// are more than a time.Duration holds.
func TestHoldTimeOutsideTheYearsIsAnError(t *testing.T) {
	var request []byte // nil if there was none
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		request, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(soapEnvelope(`<SubscriptionPolledRefreshResponse/>`)))
	})
	defer ts.Close()
	refresh := func(holdOffset uint, serverTime TServerTime) (string, error) {
		request = nil
		_, err := s.SubscriptionPolledRefresh(context.Background(), "sub1", holdOffset, "ns1", new(string), nil, serverTime)
		_, rest, _ := strings.Cut(string(request), `HoldTime="`)
		holdTime, _, _ := strings.Cut(rest, `"`)
		return holdTime, err
	}
	serverTime := TServerTime{ServerTime: time.Date(2026, 9, 25, 12, 0, 0, 750_000_000, zoneOf(1, 0, 0))}
	tooLarge := []uint{math.MaxUint}
	if math.MaxUint > math.MaxUint32 {
		// Variables, so that the conversions to uint compile on 32-bit platforms.
		end := time.Date(9999, 12, 31, 23, 59, 59, 999_000_000, zoneOf(1, 0, 0))
		last := (end.Unix()-serverTime.ServerTime.Unix())*1000 + 249
		millisecondsIn300Years := time.Date(2326, 9, 25, 12, 0, 0, 0, time.UTC).Unix()*1000 -
			time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC).Unix()*1000
		overflow := uint64(math.MaxUint64)
		for holdOffset, want := range map[uint]string{
			uint(last):                   "9999-12-31T23:59:59.999+01:00",
			uint(millisecondsIn300Years): "2326-09-25T12:00:00.75+01:00",
		} {
			if got, err := refresh(holdOffset, serverTime); err != nil || got != want {
				t.Errorf("%d ms: expected HoldTime %s, got %q, %v", holdOffset, want, got, err)
			}
		}
		tooLarge = append(tooLarge, uint(last)+1, uint(overflow/1000), uint(overflow/2))
	} else {
		// 50 days, all a uint holds here, only matter at the end of the last year.
		serverTime.ServerTime = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	}
	for _, holdOffset := range tooLarge {
		got, err := refresh(holdOffset, serverTime)
		if err == nil || !strings.Contains(err.Error(), "HoldTime") || request != nil {
			t.Errorf("%d ms: expected an error naming the HoldTime and no request, got %q, %v", holdOffset, got, err)
		}
	}
	if math.MaxUint > math.MaxUint32 {
		if got, err := refresh(math.MaxUint, TServerTime{UseClientTime: true}); err == nil || request != nil {
			t.Errorf("expected an error with the client's clock too, got %q", got)
		}
	}
}

// TestErrorForANumberInAnotherTextForm pins down what the error says for a number refused
// because of its text: that the text is no integer literal, not that the number isn't whole,
// and the type of the value. A nil pointer is reported by its type.
func TestErrorForANumberInAnotherTextForm(t *testing.T) {
	discardLog(t)
	type level float64
	r := newWriteRecorder(t)
	for _, tc := range []struct {
		value TValue
		want  []string
	}{
		{TValue{Type: "int", Value: 1.5}, []string{"float64", "int", `"1.5" is not an integer literal`}},
		{TValue{Type: "int", Value: big.NewFloat(1e6)}, []string{"*big.Float", "int", `"1e+06" is not an integer literal`}},
		{TValue{Type: "long", Value: big.NewFloat(123456789)}, []string{"*big.Float", "long", `"1.23456789e+08" is not an integer literal`}},
		{TValue{Type: "int", Value: big.NewRat(4, 1)}, []string{"*big.Rat", "int", `"4/1" is not an integer literal`}},
		{TValue{Type: "short", Value: level(1e6)}, []string{"gopcxmlda.level", "short", `"1e+06" is not an integer literal`}},
		{TValue{Type: "ArrayOfInt", Value: []interface{}{1, math.NaN()}}, []string{"element 1", "float64", `"NaN" is not an integer literal`}},
		{TValue{Type: "ArrayOfInt", Value: []*big.Float{nil}}, []string{"element 0", "*big.Float"}},
		{TValue{Type: "ArrayOfInt", Value: []interface{}{1, (*big.Rat)(nil)}}, []string{"element 1", "*big.Rat"}},
		{TValue{Type: "int", Value: (*big.Float)(nil)}, []string{"*big.Float"}},
	} {
		err := r.send(t, tc.value)
		if err == nil {
			t.Errorf("%T(%v): expected an error", tc.value.Value, tc.value.Value)
			continue
		}
		for _, want := range append(tc.want, "Plant/A0") {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%T(%v): expected %q in the error, got: %v", tc.value.Value, tc.value.Value, want, err)
			}
		}
		for _, misleading := range []string{"whole number", "<nil>"} {
			if strings.Contains(err.Error(), misleading) {
				t.Errorf("%T(%v): unexpected %q in the error: %v", tc.value.Value, tc.value.Value, misleading, err)
			}
		}
	}
}

// TestYearIsCheckedBeyond32Bits checks a year that is 1904 when it is cut to the 32 bits an int
// has on some platforms: Time.Year returns an int, so only there it would pass as valid.
func TestYearIsCheckedBeyond32Bits(t *testing.T) {
	const secondsIn400Years = 146097 * 24 * 60 * 60
	year4294969200 := time.Unix(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Unix()+10737418*secondsIn400Years, 0).UTC()
	if year := int32(year4294969200.Year()); year != 1904 {
		t.Fatalf("expected the year to be 1904 in 32 bits, got %d", year)
	}
	for _, typ := range []string{"dateTime", "date"} {
		if text, err := formatXsdTime(typ, year4294969200); err == nil {
			t.Errorf("%s: expected an error, got %s", typ, text)
		}
	}
}

// TestHoldTimeIgnoresTheServerTimeWithUseClientTime pins down that the client's clock counts
// even if a ServerTime is set, as documented at TServerTime.
func TestHoldTimeIgnoresTheServerTimeWithUseClientTime(t *testing.T) {
	before := time.Now().Round(0)
	got, err := calcHoldTime(1000, TServerTime{UseClientTime: true, ServerTime: time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)})
	after := time.Now().Round(0)
	if err != nil {
		t.Fatal(err)
	}
	holdTime, err := time.Parse(time.RFC3339Nano, got)
	if err != nil || holdTime.Before(before.Add(time.Second)) || holdTime.After(after.Add(time.Second)) {
		t.Errorf("expected a HoldTime one second after %v, got %s, %v", before, got, err)
	}
}

// TestValuesThatAreNoNumbersAreSentAsIntegersUnchecked pins down that a value of another kind
// declared as an integer type is sent in its text form: Write doesn't check that the Go type
// matches the declared one, see the README.
func TestValuesThatAreNoNumbersAreSentAsIntegersUnchecked(t *testing.T) {
	r := newWriteRecorder(t)
	for typ := range integerTypes {
		r.checkSent(t, TValue{Type: typ, Value: true}, "true")
		r.checkSent(t, TValue{Type: typ, Value: time.Date(2026, 9, 25, 15, 38, 6, 0, time.UTC)}, "2026-09-25T15:38:06Z")
		r.checkSent(t, TValue{Type: typ, Value: 90 * time.Second}, "1m30s")
	}
	r.checkSent(t, TValue{Type: "ArrayOfInt", Value: []bool{false, true}}, "true")
}

// TestGoDurationIsSentAsXsdDuration pins down that a time.Duration declared as a duration is
// sent in the lexical form of XML Schema, PnYnMnDTnHnMnS (p. 23, section 2.7.1), not in Go's.
// A string is sent as given, and without a Value.Type a time.Duration has no type.
func TestGoDurationIsSentAsXsdDuration(t *testing.T) {
	discardLog(t)
	r := newWriteRecorder(t)
	pointed := 90 * time.Minute
	for _, tc := range []struct {
		value interface{}
		want  string
	}{
		{time.Duration(0), "PT0S"},
		{90 * time.Minute, "PT1H30M"},
		{time.Hour, "PT1H"},
		{time.Hour + time.Second, "PT1H1S"},
		{10 * time.Second, "PT10S"},
		{36 * time.Hour, "PT36H"},
		{1500 * time.Millisecond, "PT1.5S"},
		{time.Minute + 50*time.Millisecond, "PT1M0.05S"},
		{time.Nanosecond, "PT0.000000001S"},
		{-2 * time.Second, "-PT2S"},
		{-90*time.Minute - 500*time.Millisecond, "-PT1H30M0.5S"},
		{time.Duration(math.MaxInt64), "PT2562047H47M16.854775807S"},
		{time.Duration(math.MinInt64), "-PT2562047H47M16.854775808S"},
		{"P1DT2H", "P1DT2H"},
		{&pointed, "PT1H30M"},
		{new(time.Duration), "PT0S"},
	} {
		r.checkSent(t, TValue{Type: "duration", Value: tc.value}, tc.want)
	}
	r.checkSent(t, TValue{Value: time.Second}, "")
	// Under any other type it keeps Go's form, which is no decimal literal.
	r.checkSent(t, TValue{Type: "double", Value: 90 * time.Minute}, "1h30m0s")
	r.checkSent(t, TValue{Type: "decimal", Value: 90 * time.Minute}, "")
}

// TestSliceOfANamedByteTypeIsNoByteSlice pins down that only the elements' own type byte makes
// a slice base64Binary: like every other slice of a named type, one of a named byte type has no
// type that could be inferred.
func TestSliceOfANamedByteTypeIsNoByteSlice(t *testing.T) {
	discardLog(t)
	type namedByte byte
	r := newWriteRecorder(t)
	for _, value := range []TValue{
		{Value: []namedByte{1, 2}},
		{Value: []namedByte{}},
		{Type: "ArrayOfAnyType", Value: []interface{}{[]namedByte{1, 2}}},
	} {
		if err := r.send(t, value); err == nil || !strings.Contains(err.Error(), "unknown type") {
			t.Errorf("%T as %q: expected an error for an unknown type, got %v", value.Value, value.Type, err)
		}
	}
}
