package gopcxmlda

import (
	"fmt"
	"strings"
)

// SoapFaultError represents a SOAP-level fault (<SOAP-ENV:Fault>) returned by the
// server. Use errors.As to detect it in an error returned by a Server method. FaultCode
// and FaultString come without the whitespace that may surround them in the response,
// except for a faultcode of only whitespace, which is kept as sent. FaultCode is empty if
// the server sent a fault without a faultcode. Detail is only the text directly inside
// <detail>: child elements are dropped together with their text.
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
// the individual errors (when there is more than one) and the affected items.
func (e *OpcResponseError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Id: %s, Text: %s, Type: %s", e.Id, e.Text, e.Type)
	if len(e.Errors) > 1 {
		b.WriteString("; errors:")
		for i, entry := range e.Errors {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, " %s (%s)", entry.ID, entry.Text)
		}
	}
	if len(e.Items) > 0 {
		b.WriteString("; items:")
		for i, item := range e.Items {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, " %s%s", item.ItemPath, item.ItemName)
			if item.Property != "" {
				fmt.Fprintf(&b, " property %s", item.Property)
			}
			fmt.Fprintf(&b, ": %s", item.ResultID)
			if item.Text != "" {
				fmt.Fprintf(&b, " (%s)", item.Text)
			}
		}
	}
	return b.String()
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
