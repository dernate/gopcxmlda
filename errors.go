package gopcxmlda

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// SoapFaultError represents a SOAP-level fault (<SOAP-ENV:Fault>) returned by the
// server. Use errors.As to detect it in an error returned by a Server method. FaultCode
// and FaultString come without the whitespace that may surround them in the response,
// except for a faultcode of only whitespace, which is kept as sent. FaultCode is empty if
// the server sent a fault without a faultcode. Detail is only the text directly inside
// <detail>: child elements are dropped together with their text. The <faultactor> of a
// fault is not returned.
type SoapFaultError struct {
	FaultCode   string
	FaultString string
	Detail      string
}

// Error renders the three fields, or says that they are all empty.
func (e *SoapFaultError) Error() string {
	if *e == (SoapFaultError{}) {
		return "the server returned a SOAP fault without faultcode and faultstring"
	}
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

// OpcResponseError represents an OPC-XML-DA level error (as opposed to a SOAP fault),
// reported by the result codes of a response. Use errors.As to detect it in an error
// returned by a Server method. The response itself is still returned alongside it.
//
// It is returned if and only if the response has at least one error code, either as the
// ResultID of an item, property list or property or as the ID of an <Errors> element.
// An error code is every ResultID whose local name does not start with "S_"
// (case-sensitive, surrounding whitespace ignored). The error doesn't depend on
// ReturnErrorText: with it false a server sends no <Errors>. One failed item among many is
// enough: the others are still valid.
// Success codes such as S_CLAMP, S_UNSUPPORTEDRATE or S_DATAQUEUEOVERFLOW, with
// which the response is usable, are no error on their own; the response's ItemResults
// lists them. If there is an error code as well, Errors and Items hold both kinds;
// ItemResult.Failed tells them apart.
type OpcResponseError struct {
	// Id is the ID of the first <Errors> element with an error code or, if there is no
	// such element, the ResultID of the first failed item.
	Id   string
	Text []string // texts of all <Errors> elements, in order; empty without <Errors>
	Type string   // xsi:type of the first <Errors> element

	// Errors holds every <Errors> element with its own ID and text.
	Errors []OpcError
	// Items holds every item of the response that carries a ResultID, success codes
	// included, each paired with its text; ItemResult.Failed tells which items failed.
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
// E_NOSUBSCRIPTION (compare with SameResultID) means the same. An empty or null
// <InvalidServerSubHandles> element names no handle: it is ignored, and on its own no
// error.
type InvalidServerSubHandlesError struct {
	Handles []string
}

func (e *InvalidServerSubHandlesError) Error() string {
	return fmt.Sprintf("InvalidServerSubHandles: %v", e.Handles)
}
