package gopcxmlda

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// maxOpcErrorLength is what the bounds on OpcResponseError.Error add up to at most.
const maxOpcErrorLength = 10 << 10

// TestOpcResponseErrorTextOfOrdinaryErrors pins down the complete text of errors of
// ordinary size: nothing of them is shortened.
func TestOpcResponseErrorTextOfOrdinaryErrors(t *testing.T) {
	read := func(s *Server) error { _, err := callRead(s); return err }
	subscribe := func(s *Server) error {
		crh, cih := "", []string(nil)
		_, err := s.Subscribe(context.Background(), []TItem{{ItemName: "Demo/Tank1/Level"}}, &crh, &cih, "", true, 0, nil)
		return err
	}
	getProperties := func(s *Server) error {
		crh := ""
		_, err := s.GetProperties(context.Background(), []TItem{{ItemName: "Demo/Tank1/Level"}}, TPropertyOptions{}, &crh, "")
		return err
	}
	for _, tc := range []struct {
		fixture string
		call    func(s *Server) error
		want    string
	}{
		{"gsoap/read.xml", read, "Id: E_UNKNOWNITEMNAME, Text: [The item name is no longer available in the server address space], Type: ns1:OPCError; items: Does/Not/Exist: E_UNKNOWNITEMNAME (The item name is no longer available in the server address space)"},
		{"gsoap/read_errors.xml", read, "Id: E_UNKNOWNITEMNAME, Text: [The item name is no longer available in the server address space The value was accepted but clamped The item is not readable], Type: ns1:OPCError; errors: E_UNKNOWNITEMNAME (The item name is no longer available in the server address space), S_CLAMP (The value was accepted but clamped), E_WRITEONLY (The item is not readable); items: Does/Not/Exist: E_UNKNOWNITEMNAME (The item name is no longer available in the server address space), Plant/Setpoint: S_CLAMP (The value was accepted but clamped), Plant/Secret: E_WRITEONLY (The item is not readable)"},
		{"axis/read.xml", read, "Id: ns3:E_INVALIDITEMPATH, Text: [Invalid node], Type: ; items: Plant/Missing: ns1:E_INVALIDITEMPATH (Invalid node), Plant/AlsoMissing: ns2:E_INVALIDITEMPATH (Invalid node)"},
		{"gsoap/subscribe.xml", subscribe, "Id: E_UNKNOWNITEMNAME, Text: [The item name is no longer available in the server address space], Type: ns1:OPCError; items: Does/Not/Exist: E_UNKNOWNITEMNAME (The item name is no longer available in the server address space)"},
		{"axis/getproperties.xml", getProperties, "Id: ns2:E_UNKNOWNITEMPATH, Text: [Unknown node], Type: ; items: Plant/Missing: ns1:E_UNKNOWNITEMPATH (Unknown node)"},
		{"axis/getproperties_pid.xml", getProperties, "Id: ns4:E_INVALIDPID, Text: [Invalid property for item], Type: ; items: Plant/Voltage property lowEU: ns2:E_INVALIDPID (Invalid property for item), Plant/Voltage property highEU: ns3:E_INVALIDPID (Invalid property for item)"},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			if err := tc.call(fixtureServer(t, http.StatusOK, tc.fixture)); err == nil || err.Error() != tc.want {
				t.Errorf("expected %q\ngot %v", tc.want, err)
			}
		})
	}

	longest := strings.Repeat("x", maxErrorTextBytes)
	for want, e := range map[string]*OpcResponseError{
		"Id: , Text: [], Type: ": {},
		"Id: E_FAIL, Text: [a b], Type: t; errors: E_FAIL (a), E_BUSY (b)": {
			Id: "E_FAIL", Text: []string{"a", "b"}, Type: "t", Errors: []OpcError{{"E_FAIL", "a"}, {"E_BUSY", "b"}}},
		"Id: E_FAIL, Text: [], Type: ; items: Demo/Level: E_FAIL": {
			Id: "E_FAIL", Items: []ItemResult{{ItemPath: "Demo/", ItemName: "Level", ResultID: "E_FAIL"}}},
		"Id: E_FAIL, Text: [" + longest + "], Type: ": {Id: "E_FAIL", Text: []string{longest}},
		"Id: E_FAIL, Text: [], Type: ; items: " + strings.TrimSuffix(strings.Repeat("Level: E_FAIL, ", maxErrorListEntries), ", "): {
			Id: "E_FAIL", Items: repeatItem(ItemResult{ItemName: "Level", ResultID: "E_FAIL"}, maxErrorListEntries)},
	} {
		if got := e.Error(); got != want {
			t.Errorf("expected %q\ngot %q", want, got)
		}
	}
}

func repeatItem(item ItemResult, n int) []ItemResult {
	items := make([]ItemResult, n)
	for i := range items {
		items[i] = item
	}
	return items
}

// TestManyItemsSharingALongTextGiveAShortError pins down that neither the error text nor
// the log grows with the number of items times the length of the text they share, while
// the fields of the error keep everything.
func TestManyItemsSharingALongTextGiveAShortError(t *testing.T) {
	const items = 500
	text := strings.Repeat("long text ", 1000)
	s := bodyServer(t, `<ReadResponse><RItemList>`+
		strings.Repeat(`<Items ItemName="Demo/Tank1/Level" ResultID="E_FAIL"/>`, items)+
		`</RItemList><Errors ID="E_FAIL"><Text>`+text+`</Text></Errors></ReadResponse>`)

	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	_, err := callRead(s)

	var opcErr *OpcResponseError
	if !errors.As(err, &opcErr) {
		t.Fatalf("expected an *OpcResponseError, got %T", err)
	}
	msg := err.Error()
	if len(msg) > maxOpcErrorLength {
		t.Errorf("expected at most %d bytes, got %d", maxOpcErrorLength, len(msg))
	}
	if logged.Len() > maxOpcErrorLength+100 {
		t.Errorf("expected a log entry of about the error's length, got %d bytes", logged.Len())
	}
	for _, want := range []string{"Id: E_FAIL, ", "Demo/Tank1/Level: E_FAIL (long text ", "… (truncated)", " more (500 in total)"} {
		if !strings.Contains(msg, want) {
			t.Errorf("expected the error to contain %q", want)
		}
	}
	if len(opcErr.Items) != items || opcErr.Items[items-1].Text != text || !reflect.DeepEqual(opcErr.Text, []string{text}) {
		t.Error("expected the fields of the error to keep all items and the full text")
	}
}

// TestOpcResponseErrorIsBoundedInEveryPart gives every field a long value and every list
// many entries. The texts consist of three-byte characters, shifted so that a cut at a
// fixed position would split one.
func TestOpcResponseErrorIsBoundedInEveryPart(t *testing.T) {
	const entries = 1000
	for shift := 0; shift < 3; shift++ {
		long := strings.Repeat("x", shift) + strings.Repeat("€", 1000)
		e := &OpcResponseError{Id: long, Type: long,
			Items: repeatItem(ItemResult{ItemName: long, ItemPath: long, Property: long, ResultID: long, Text: long}, entries)}
		for i := 0; i < entries; i++ {
			e.Text = append(e.Text, long)
			e.Errors = append(e.Errors, OpcError{ID: long, Text: long})
		}
		msg := e.Error()
		if len(msg) > maxOpcErrorLength {
			t.Errorf("shift %d: expected at most %d bytes, got %d", shift, maxOpcErrorLength, len(msg))
		}
		if !utf8.ValidString(msg) {
			t.Errorf("shift %d: expected valid UTF-8", shift)
		}
		if n := strings.Count(msg, "(1000 in total)"); n != 3 {
			t.Errorf("shift %d: expected all three lists to be summarised, got %d", shift, n)
		}
	}
}

// TestLongItemListIsSummarised pins down the exact form of the summary.
func TestLongItemListIsSummarised(t *testing.T) {
	e := &OpcResponseError{Id: "E_FAIL", Items: repeatItem(ItemResult{ItemName: "Level", ResultID: "E_FAIL"}, maxErrorListEntries+1)}
	want := "Id: E_FAIL, Text: [], Type: ; items: " + strings.Repeat("Level: E_FAIL, ", maxErrorListEntries) +
		fmt.Sprintf("… and 1 more (%d in total)", maxErrorListEntries+1)
	if got := e.Error(); got != want {
		t.Errorf("expected %q\ngot %q", want, got)
	}
}
