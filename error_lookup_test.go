package gopcxmlda

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// TestItemTextLookupRules pins down which <Errors> text an item is paired with: that of
// the first entry with the same ID, or if there is none, of the first entry with the same
// local name, whatever the prefixes. Whitespace around the IDs doesn't count, and an entry
// counts even if it has no text. ItemResults and TextFor agree on it.
func TestItemTextLookupRules(t *testing.T) {
	errs := OpcErrors{Entries: []OpcError{
		{ID: "E_FAIL", Text: "first"},
		{ID: "E_FAIL", Text: "same ID again"},
		{ID: "ns1:E_FAIL", Text: "same local name again"},
		{ID: "ns1:E_BUSY", Text: "prefixed first"},
		{ID: "E_BUSY", Text: "unprefixed second"},
		{ID: "E_SILENT"},
		{ID: "E_SILENT", Text: "after an entry without text"},
		{ID: "", Text: "no ID"},
		{ID: "ns1:", Text: "empty local name"},
		{ID: "a:b:E_FAIL", Text: "two colons"},
		{ID: " E_FAIL", Text: "leading space"},
		{ID: "\tns2:E_BUSY\n", Text: "whitespace around the ID"},
		{ID: "ns1:E_MUTE", Text: "with text"},
		{ID: "ns2:E_MUTE"},
	}}
	for _, tc := range []struct {
		resultID, want string
		found          bool
	}{
		{"E_FAIL", "first", true},
		{"ns9:E_FAIL", "first", true},
		{":E_FAIL", "first", true},
		// The same ID wins over an earlier entry with the same local name only.
		{"ns1:E_FAIL", "same local name again", true},
		{"E_BUSY", "unprefixed second", true},
		{"ns1:E_BUSY", "prefixed first", true},
		{"ns2:E_BUSY", "whitespace around the ID", true},
		{" ns2:E_BUSY\r\n", "whitespace around the ID", true},
		{"ns2:E_MUTE", "", true},
		// Without the same ID the first one with the same local name is taken.
		{"ns9:E_BUSY", "prefixed first", true},
		{"\tns9:E_BUSY ", "prefixed first", true},
		{"E_MUTE", "with text", true},
		{"E_SILENT", "", true},
		{"ns1:", "empty local name", true},
		{"ns9:", "no ID", true}, // an empty local name matches an entry without ID
		{"x:b:E_FAIL", "two colons", true},
		{" E_FAIL", "first", true}, // whitespace around a ResultID is not part of it
		{"e_fail", "", false},
		{"E_UNKNOWN", "", false},
	} {
		t.Run(tc.resultID, func(t *testing.T) {
			if text, found := errs.TextFor(tc.resultID); text != tc.want || found != tc.found {
				t.Errorf("TextFor: expected %q, %v, got %q, %v", tc.want, tc.found, text, found)
			}
			for name, results := range resultsOfEveryKind(tc.resultID, 1, errs) {
				got := results()
				if len(got) != 1 || got[0].Text != tc.want || got[0].ResultID != tc.resultID {
					t.Errorf("%s: expected text %q, got %+v", name, tc.want, got)
				}
			}
		})
	}

	// An item without a ResultID is no result, even if an entry has no ID either.
	for name, results := range resultsOfEveryKind("", 1, errs) {
		if got := results(); got != nil {
			t.Errorf("%s: expected no result for an empty ResultID, got %+v", name, got)
		}
	}
	// Without any <Errors> the results have no text.
	for name, results := range resultsOfEveryKind("E_FAIL", 1, OpcErrors{}) {
		if got := results(); len(got) != 1 || got[0].Text != "" {
			t.Errorf("%s: expected a result without text, got %+v", name, got)
		}
	}
}

// TestItemsGetTheTextOfTheirOwnResultID checks a response with a standard and a vendor code
// (p. 22, section 2.6) that differ in the prefix only: "QNames are equal only if the name and
// the namespace are equal" (p. 24, section 2.7.1), so neither item may get the text of the
// other one.
func TestItemsGetTheTextOfTheirOwnResultID(t *testing.T) {
	s := bodyServer(t, `<ReadResponse xmlns:da="http://opcfoundation.org/webservices/XMLDA/1.0/" xmlns:v="http://vendor.example/codes">`+
		`<RItemList><Items ItemName="A" ResultID="da:E_RANGE"/><Items ItemName="B" ResultID="v:E_RANGE"/></RItemList>`+
		`<Errors ID="da:E_RANGE"><Text>The value was out of range.</Text></Errors>`+
		`<Errors ID="v:E_RANGE"><Text>Radio range exceeded.</Text></Errors></ReadResponse>`)
	crh, cih := "", []string(nil)
	_, err := s.Read(context.Background(), []TItem{{ItemName: "A"}, {ItemName: "B"}}, &crh, &cih, "", nil)
	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got: %v", err)
	}
	want := []ItemResult{
		{ItemName: "A", ResultID: "da:E_RANGE", Text: "The value was out of range."},
		{ItemName: "B", ResultID: "v:E_RANGE", Text: "Radio range exceeded."},
	}
	if !reflect.DeepEqual(opcErr.Items, want) {
		t.Errorf("expected %+v, got %+v", want, opcErr.Items)
	}
}

// resultsOfEveryKind returns ItemResults of each response type for a response with n
// items - or n elements or property lists with one property each, or n property lists -
// that all carry resultID.
func resultsOfEveryKind(resultID string, n int, errs OpcErrors) map[string]func() []ItemResult {
	items := make([]TItem, n)
	subscribed := make([]TSubscribeItemValue, n)
	elements := make([]TBrowseElement, n)
	lists := make([]TPropertyList, n)
	properties := make([]TPropertyList, n)
	property := []TProperties{{Name: "euType", ResultId: resultID}}
	for i := 0; i < n; i++ {
		items[i].Error = resultID
		subscribed[i].ItemValue.Error = resultID
		elements[i].Properties = property
		lists[i].ResultId = resultID
		properties[i].Properties = property
	}
	return map[string]func() []ItemResult{
		"Read":                      TRead{Response: TReadResponseR{ItemList: TItemList{Items: items}, Errors: errs}}.ItemResults,
		"Write":                     TWrite{Response: TWriteResponse{ItemList: TItemList{Items: items}, Errors: errs}}.ItemResults,
		"Subscribe":                 TSubscribe{Response: TSubscribeResponse{ItemList: TItemListS{Items: subscribed}, Errors: errs}}.ItemResults,
		"SubscriptionPolledRefresh": TSubscriptionPolledRefresh{Response: TResponseSPR{ItemList: TItemListSPR{Items: items}, Errors: errs}}.ItemResults,
		"Browse":                    TBrowse{Response: TBrowseResponse{Elements: elements, Errors: errs}}.ItemResults,
		"GetProperties, item":       TGetProperties{Response: TGetPropertiesResponse{PropertyList: lists, Errors: errs}}.ItemResults,
		"GetProperties, property":   TGetProperties{Response: TGetPropertiesResponse{PropertyList: properties, Errors: errs}}.ItemResults,
	}
}

// TestItemResultsOfManyItemsAndErrors pins down that pairing items with texts doesn't
// take a search through all <Errors> per item. The sizes make the pairing a matter of
// milliseconds, but of far more than the deadline with one search per item. It has to hold
// for an entry with the same ID as well as for one with the same local name only.
func TestItemResultsOfManyItemsAndErrors(t *testing.T) {
	const items, entries, deadline = 30000, 50000, 10 * time.Second
	var errs OpcErrors
	for i := 0; i < entries; i++ {
		errs.Entries = append(errs.Entries, OpcError{ID: fmt.Sprintf("ns1:E_%d", i)})
	}
	last := &errs.Entries[entries-1]
	last.Text = "last"

	// One deadline for all kinds together: they run one after the other, and the test
	// stops at the first one that doesn't finish.
	timeout := time.After(deadline)
	for _, resultID := range []string{last.ID, "ns2:" + resultIDLocalName(last.ID)} {
		for name, results := range resultsOfEveryKind(resultID, items, errs) {
			done := make(chan []ItemResult, 1)
			go func() { done <- results() }()
			select {
			case got := <-done:
				if len(got) != items || !reflect.DeepEqual(got[items-1], ItemResult{ResultID: resultID, Text: "last", Property: got[0].Property}) {
					t.Errorf("%s, %s: expected %d results with the last text, got %d", name, resultID, items, len(got))
				}
			case <-timeout:
				t.Fatalf("%s, %s: not finished after %v", name, resultID, deadline)
			}
		}
	}
}
