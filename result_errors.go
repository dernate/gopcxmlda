package gopcxmlda

import (
	"encoding/xml"
	"strings"
)

// OpcError is a single <Errors> element of a response: the verbose text the server
// sent for one ResultID.
type OpcError struct {
	// ID is the ResultID as sent. It is a QName that servers qualify differently -
	// unprefixed ("E_UNKNOWNITEMNAME") or with a prefix that may differ on every
	// element ("ns3:E_INVALIDITEMPATH") - so compare it with SameResultID.
	ID   string
	Text string
}

// ItemResult is an item of a response that the server marked with a ResultID - an
// error code (E_...) or a success code (S_..., e.g. S_CLAMP) - together with the
// verbose text for that ResultID, if the response contained one.
type ItemResult struct {
	ItemName         string
	ItemPath         string
	ClientItemHandle string // empty for GetProperties and Browse, whose results carry no handle
	// Property is the name of the item property the ResultID refers to, for results of
	// a single property (GetProperties, Browse); empty when it refers to the item.
	Property string
	ResultID string // as sent, see OpcError.ID
	Text     string // empty if the server sent no text (e.g. ReturnErrorText off)
}

// Failed reports whether the item's ResultID is an error code rather than a success
// code (success codes start with "S_").
func (r ItemResult) Failed() bool {
	return !strings.HasPrefix(resultIDLocalName(r.ResultID), "S_")
}

// SameResultID reports whether two ResultIDs denote the same code, comparing their
// local names: "E_FAIL", "ns1:E_FAIL" and "ns7:E_FAIL" are all the same ResultID.
// Surrounding whitespace is ignored.
func SameResultID(a, b string) bool {
	return resultIDLocalName(a) == resultIDLocalName(b)
}

// resultIDLocalName returns the part of a ResultID after the prefix, ignoring surrounding
// whitespace: the WSDL declares ResultID as an xsd:QName (p. 86), whose whitespace facet in
// XML Schema Part 2 is "collapse".
func resultIDLocalName(resultID string) string {
	resultID = strings.Trim(resultID, xmlWhitespace)
	if _, local, ok := strings.Cut(resultID, ":"); ok {
		return local
	}
	return resultID
}

// UnmarshalXML decodes one <Errors> element. encoding/xml calls it once per element on
// the same OpcErrors, so repeated elements are collected in Entries instead of
// overwriting each other (which previously left the last ID paired with the texts of
// all elements).
func (e *OpcErrors) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var element struct {
		ID   string   `xml:"ID,attr"`
		Type string   `xml:"type,attr"`
		Text []string `xml:"Text"`
	}
	if err := d.DecodeElement(&element, &start); err != nil {
		return err
	}
	if len(e.Entries) == 0 {
		e.Id = element.ID
		e.Type = element.Type
	}
	e.Text = append(e.Text, element.Text...)
	e.Entries = append(e.Entries, OpcError{ID: element.ID, Text: strings.Join(element.Text, "\n")})
	return nil
}

// TextFor returns the text sent for resultID, matching IDs with SameResultID.
func (e OpcErrors) TextFor(resultID string) (string, bool) {
	for _, entry := range e.Entries {
		if SameResultID(entry.ID, resultID) {
			return entry.Text, true
		}
	}
	return "", false
}

// textsByLocalName maps the local name of every entry's ID to its text. Like TextFor, it
// takes the first of several entries with the same local name, even if that one has no
// text. Pairing many items with their texts must use it instead of TextFor: both numbers
// are chosen by the server, so a search through all entries per item could take hours.
func (e OpcErrors) textsByLocalName() map[string]string {
	texts := make(map[string]string)
	for _, entry := range e.Entries {
		name := resultIDLocalName(entry.ID)
		if _, exists := texts[name]; !exists {
			texts[name] = entry.Text
		}
	}
	return texts
}

// firstErrorCode returns the ID of the first <Errors> element that names an error code
// rather than a success code, otherwise the ResultID of the first failed item, or "" if
// there is neither. The items count on their own because a server leaves out <Errors> if
// no texts were requested (ReturnErrorText).
func firstErrorCode(errs OpcErrors, items []ItemResult) string {
	for _, entry := range errs.Entries {
		if entry.ID != "" && (ItemResult{ResultID: entry.ID}).Failed() {
			return entry.ID
		}
	}
	for _, item := range items {
		if item.Failed() {
			return item.ResultID
		}
	}
	return ""
}

func itemResultsOf(items []TItem, errs OpcErrors) []ItemResult {
	var results []ItemResult
	texts := errs.textsByLocalName()
	for _, item := range items {
		if item.Error == "" {
			continue
		}
		results = append(results, ItemResult{
			ItemName:         item.ItemName,
			ItemPath:         item.ItemPath,
			ClientItemHandle: item.ClientItemHandle,
			ResultID:         item.Error,
			Text:             texts[resultIDLocalName(item.Error)],
		})
	}
	return results
}

// ItemResults returns every item of the response that carries a ResultID, paired with
// its text from the response's <Errors>. If one of them is an error code, the call also
// returned an *OpcResponseError with the same list; success codes alone produce no error
// and are only found here. A server that isn't asked for error texts (ReturnErrorText)
// may send no <Errors> at all; Text is then empty.
func (t TRead) ItemResults() []ItemResult {
	return itemResultsOf(t.Response.ItemList.Items, t.Response.Errors)
}

// ItemResults: see TRead.ItemResults.
func (t TWrite) ItemResults() []ItemResult {
	return itemResultsOf(t.Response.ItemList.Items, t.Response.Errors)
}

// ItemResults: see TRead.ItemResults.
func (t TSubscribe) ItemResults() []ItemResult {
	items := make([]TItem, len(t.Response.ItemList.Items))
	for i, item := range t.Response.ItemList.Items {
		items[i] = item.ItemValue
	}
	return itemResultsOf(items, t.Response.Errors)
}

// ItemResults: see TRead.ItemResults.
func (t TSubscriptionPolledRefresh) ItemResults() []ItemResult {
	return itemResultsOf(t.Response.ItemList.Items, t.Response.Errors)
}

// ItemResults returns every property list and every single property of the response
// that carries a ResultID, paired with its text; see TRead.ItemResults.
func (t TGetProperties) ItemResults() []ItemResult {
	var results []ItemResult
	texts := t.Response.Errors.textsByLocalName()
	for _, list := range t.Response.PropertyList {
		if list.ResultId != "" {
			results = append(results, ItemResult{
				ItemName: list.ItemName,
				ItemPath: list.ItemPath,
				ResultID: list.ResultId,
				Text:     texts[resultIDLocalName(list.ResultId)],
			})
		}
		results = append(results, propertyResultsOf(list.ItemName, list.ItemPath, list.Properties, texts)...)
	}
	return results
}

// ItemResults returns every property of the browsed elements that carries a
// ResultID, paired with its text; see TRead.ItemResults.
func (t TBrowse) ItemResults() []ItemResult {
	var results []ItemResult
	texts := t.Response.Errors.textsByLocalName()
	for _, element := range t.Response.Elements {
		results = append(results, propertyResultsOf(element.ItemName, element.ItemPath, element.Properties, texts)...)
	}
	return results
}

// propertyResultsOf takes the texts as returned by textsByLocalName, because it is called
// once per element or property list of a response.
func propertyResultsOf(itemName, itemPath string, properties []TProperties, texts map[string]string) []ItemResult {
	var results []ItemResult
	for _, property := range properties {
		if property.ResultId == "" {
			continue
		}
		results = append(results, ItemResult{
			ItemName: itemName,
			ItemPath: itemPath,
			Property: property.Name,
			ResultID: property.ResultId,
			Text:     texts[resultIDLocalName(property.ResultId)],
		})
	}
	return results
}

func (t TRead) itemResults() []ItemResult                      { return t.ItemResults() }
func (t TWrite) itemResults() []ItemResult                     { return t.ItemResults() }
func (t TSubscribe) itemResults() []ItemResult                 { return t.ItemResults() }
func (t TSubscriptionPolledRefresh) itemResults() []ItemResult { return t.ItemResults() }
func (t TGetProperties) itemResults() []ItemResult             { return t.ItemResults() }
func (t TGetStatus) itemResults() []ItemResult                 { return nil }
func (t TBrowse) itemResults() []ItemResult                    { return t.ItemResults() }
func (t TSubscriptionCancel) itemResults() []ItemResult        { return nil }
