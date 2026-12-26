package gopcxmlda

import (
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
