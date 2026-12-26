package gopcxmlda

import (
	"context"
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
