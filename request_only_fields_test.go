package gopcxmlda

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// requestOnlyFields returns the names of TItem's fields that are declared xml:"-": those
// that have no counterpart in a response. A field without any xml tag would be filled from
// an element of its name, so there must be none.
func requestOnlyFields(t *testing.T) []string {
	t.Helper()
	var names []string
	for typ, i := reflect.TypeOf(TItem{}), 0; i < typ.NumField(); i++ {
		switch field := typ.Field(i); field.Tag.Get("xml") {
		case "":
			t.Fatalf("TItem.%s has no xml tag: a response could set it", field.Name)
		case "-":
			names = append(names, field.Name)
		}
	}
	want := []string{"RequestedSamplingRate", "EnableBuffering", "DeadBand", "MaxAge"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("expected the fields declared xml:\"-\" to be %v, got %v", want, names)
	}
	return names
}

// TestResponseDoesNotSetRequestOnlyFields pins down that a server can't fill the fields
// of an item that only requests use. A caller that sends returned items in a later
// request would otherwise send values the server chose. Such elements are ignored like
// any unknown element, whatever they contain; everything next to them is still decoded.
func TestResponseDoesNotSetRequestOnlyFields(t *testing.T) {
	want := TItem{
		Timestamp:          time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		ClientItemHandle:   "h1",
		ItemName:           "Level",
		ItemPath:           "Demo/Tank1/",
		Value:              TValue{Type: "string", Namespace: "xsd", Value: "P1D"},
		Quality:            TQuality{VendorField: "7", LimitField: "low", QualityField: "uncertain"},
		Error:              "S_CLAMP",
		ValueTypeQualifier: "xsd:duration",
	}
	for _, content := range []string{"1", "true", "not a number", `<Value xsi:type="xsd:int">1</Value>`} {
		var elements, attributes strings.Builder
		for _, name := range requestOnlyFields(t) {
			fmt.Fprintf(&elements, `<%[1]s a="1">%[2]s</%[1]s><%[1]s>%[2]s</%[1]s>`, name, content)
			fmt.Fprintf(&attributes, ` %s="1"`, name)
		}
		item := func(element string) string {
			return `<` + element + ` ` + valueNamespaces + ` Timestamp="2026-01-02T03:04:05Z" ClientItemHandle="h1" ItemName="Level"` +
				` ItemPath="Demo/Tank1/" ResultID="S_CLAMP" ValueTypeQualifier="xsd:duration"` + attributes.String() + `>` + elements.String() +
				`<Value xsi:type="xsd:string">P1D</Value><Quality VendorField="7" LimitField="low" QualityField="uncertain"/>` +
				elements.String() + `</` + element + `>`
		}
		for operation, call := range map[string]func() ([]TItem, error){
			"Read": func() ([]TItem, error) {
				result, err := callRead(bodyServer(t, `<ReadResponse><RItemList>`+item("Items")+`</RItemList></ReadResponse>`))
				return result.Response.ItemList.Items, err
			},
			"Write": func() ([]TItem, error) {
				result, err := callWrite(bodyServer(t, `<WriteResponse><RItemList>`+item("Items")+`</RItemList></WriteResponse>`))
				return result.Response.ItemList.Items, err
			},
			"Subscribe": func() ([]TItem, error) {
				s := bodyServer(t, `<SubscribeResponse><RItemList RevisedSamplingRate="100"><Items RevisedSamplingRate="200">`+
					item("ItemValue")+`</Items></RItemList></SubscribeResponse>`)
				crh, cih := "", []string(nil)
				result, err := s.Subscribe(context.Background(), []TItem{{ItemName: "Demo/Tank1/Level"}}, &crh, &cih, "", true, 0, nil)
				var items []TItem
				for _, item := range result.Response.ItemList.Items {
					items = append(items, item.ItemValue)
					if list := result.Response.ItemList; list.RevisedSamplingRate != 100 || item.RevisedSamplingRate != 200 {
						t.Errorf("expected the revised sampling rates 100 and 200, got %d and %d", list.RevisedSamplingRate, item.RevisedSamplingRate)
					}
				}
				return items, err
			},
			"SubscriptionPolledRefresh": func() ([]TItem, error) {
				s := bodyServer(t, `<SubscriptionPolledRefreshResponse><RItemList>`+item("Items")+`</RItemList></SubscriptionPolledRefreshResponse>`)
				crh := ""
				result, err := s.SubscriptionPolledRefresh(context.Background(), "demo-handle", 0, "", &crh, nil, TServerTime{UseClientTime: true})
				return result.Response.ItemList.Items, err
			},
		} {
			t.Run(operation+"/"+content, func(t *testing.T) {
				items, err := call()
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(items, []TItem{want}) {
					t.Errorf("expected %+v\ngot %+v", want, items)
				}
			})
		}
	}
}
