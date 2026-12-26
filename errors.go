package gopcxmlda

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// SoapFaultError represents a SOAP-level fault (<SOAP-ENV:Fault>) returned by the
// server. Use errors.As to detect it in an error returned by a Server method. FaultCode
// and FaultString come without the whitespace that may surround them in the response,
// except for a faultcode of only whitespace, which is kept as sent.
type SoapFaultError struct {
	FaultCode   string
	FaultString string
	Detail      string
}

func (e *SoapFaultError) Error() string {
	return fmt.Sprintf("Faultcode: %s, Faultstring: %s, Detail: %s", e.FaultCode, e.FaultString, e.Detail)
}

// Bounds on the text of an OpcResponseError. Its parts are chosen by the server, and the
// items of a response repeat the texts they share, so without bounds a small response
// could produce a text of many gigabytes. Together they keep it below 10 KiB.
const (
	maxErrorTextBytes   = 256     // of a single name, ID or text
	maxErrorListEntries = 20      // of a single list (texts, errors, items)
	maxErrorListBytes   = 3 << 10 // of a single list, not counting the note on what is left out
)

// OpcResponseError represents an OPC-XML-DA level error reported in a response's
// <Errors> element (as opposed to a SOAP fault). Use errors.As to detect it in an
// error returned by a Server method. The response itself is still returned alongside
// it.
//
// Currently it is returned whenever the response has an <Errors> element with an ID.
// That includes success codes such as S_CLAMP, S_UNSUPPORTEDRATE or
// S_DATAQUEUEOVERFLOW, with which the response is usable; ItemResult.Failed tells
// error codes from success codes. Conversely, ResultIDs on items or properties without
// an <Errors> element (e.g. with ReturnErrorText false, as Browse and GetProperties send
// unless it is set) produce no error, so check the response's ItemResults.
type OpcResponseError struct {
	Id   string   // ID of the first <Errors> element
	Text []string // texts of all <Errors> elements, in order
	Type string

	// Errors holds every <Errors> element with its own ID and text.
	Errors []OpcError
	// Items holds every item of the response that carries a ResultID, each paired
	// with its text - i.e. which items failed, and why.
	Items []ItemResult
}

// Error keeps the "Id: ..., Text: ..., Type: ..." form of earlier versions and appends
// the individual errors (when there is more than one) and the affected items. Long texts
// and long lists are shortened, which the result says; the fields of e hold the full data.
func (e *OpcResponseError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Id: %s, Text: [", shorten(e.Id))
	writeList(&b, " ", len(e.Text), func(i int) string { return shorten(e.Text[i]) })
	fmt.Fprintf(&b, "], Type: %s", shorten(e.Type))
	if len(e.Errors) > 1 {
		b.WriteString("; errors: ")
		writeList(&b, ", ", len(e.Errors), func(i int) string {
			return fmt.Sprintf("%s (%s)", shorten(e.Errors[i].ID), shorten(e.Errors[i].Text))
		})
	}
	if len(e.Items) > 0 {
		b.WriteString("; items: ")
		writeList(&b, ", ", len(e.Items), func(i int) string {
			item := e.Items[i]
			text := shorten(item.ItemPath) + shorten(item.ItemName)
			if item.Property != "" {
				text += " property " + shorten(item.Property)
			}
			text += ": " + shorten(item.ResultID)
			if item.Text != "" {
				text += " (" + shorten(item.Text) + ")"
			}
			return text
		})
	}
	return b.String()
}

// shorten cuts s to maxErrorTextBytes, never inside a character.
func shorten(s string) string {
	if len(s) <= maxErrorTextBytes {
		return s
	}
	return cutAtRune(s, maxErrorTextBytes) + "… (truncated)"
}

// cutAtRune returns the first max bytes of the longer string s, or up to three less in
// order not to cut inside a character.
func cutAtRune(s string, max int) string {
	for cut := max; cut > max-utf8.UTFMax && cut > 0; cut-- {
		if utf8.RuneStart(s[cut]) {
			return s[:cut]
		}
	}
	return s[:max] // not UTF-8
}

// writeList writes n entries separated by separator. Beyond maxErrorListEntries or
// maxErrorListBytes it only writes how many entries are left out.
func writeList(b *strings.Builder, separator string, n int, entry func(i int) string) {
	start := b.Len()
	for i := 0; i < n; i++ {
		text := ""
		if i > 0 {
			text = separator
		}
		if i < maxErrorListEntries {
			text += entry(i)
		}
		if i == maxErrorListEntries || b.Len()-start+len(text) > maxErrorListBytes {
			fmt.Fprintf(b, "%s… and %d more (%d in total)", separator, n-i, n)
			return
		}
		b.WriteString(text)
	}
}

// InvalidServerSubHandlesError is returned by SubscriptionPolledRefresh when the
// server reports one or more subscription handles it no longer recognizes. Use
// errors.As to detect it in an error returned by SubscriptionPolledRefresh. The
// subscription of such a handle is gone; a SoapFaultError whose FaultCode is
// E_NOSUBSCRIPTION (compare with SameResultID) means the same.
type InvalidServerSubHandlesError struct {
	Handles []string
}

func (e *InvalidServerSubHandlesError) Error() string {
	return fmt.Sprintf("InvalidServerSubHandles: %v", e.Handles)
}
