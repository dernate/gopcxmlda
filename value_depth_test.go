package gopcxmlda

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// nestedArrays returns a <Value> of the given number of ArrayOfAnyType levels, each the
// only element of the one around it, with content inside the innermost.
func nestedArrays(levels int, content string) string {
	return `<Value ` + valueNamespaces + ` xsi:type="ns1:ArrayOfAnyType">` +
		strings.Repeat(`<a xsi:type="ns1:ArrayOfAnyType">`, levels-1) + content +
		strings.Repeat(`</a>`, levels-1) + `</Value>`
}

const intElement = `<a xsi:type="xsd:int">7</a>`

// TestValueDepthLimit pins down that values nest at most maxValueDepth levels, the
// <Value> itself being the first and a scalar inside an array counting as one.
func TestValueDepthLimit(t *testing.T) {
	v, err := decodeValue(t, nestedArrays(maxValueDepth-1, intElement))
	if err != nil {
		t.Fatalf("expected a value at the limit to decode, got: %v", err)
	}
	var want interface{} = 7
	for i := 0; i < maxValueDepth-1; i++ {
		want = []interface{}{want}
	}
	if !reflect.DeepEqual(v.Value, want) {
		t.Fatalf("expected %v, got %v", want, v.Value)
	}

	for name, doc := range map[string]string{
		"scalar one level too deep": nestedArrays(maxValueDepth, intElement),
		"array one level too deep":  nestedArrays(maxValueDepth+1, ""),
		"thousands of levels":       nestedArrays(3000, intElement),
		"never closed":              strings.SplitN(nestedArrays(3000, "|"), "|", 2)[0],
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeValue(t, doc)
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("more than %d levels", maxValueDepth)) {
				t.Fatalf("expected an error naming the limit, got: %v", err)
			}
		})
	}
}

// TestValueDepthIsTheDocumentedOne pins down the number itself, which the README and the
// documentation of TValue promise: 64 levels decode, 65 don't.
func TestValueDepthIsTheDocumentedOne(t *testing.T) {
	if _, err := decodeValue(t, nestedArrays(64, "")); err != nil {
		t.Errorf("expected 64 levels to decode, got: %v", err)
	}
	if _, err := decodeValue(t, nestedArrays(65, "")); err == nil {
		t.Error("expected an error for 65 levels")
	}
}

// TestValueDepthIgnoresSiblings pins down that arrays next to each other don't add up.
func TestValueDepthIgnoresSiblings(t *testing.T) {
	sibling := `<a xsi:type="ns1:ArrayOfAnyType">` + intElement + `</a>`
	v, err := decodeValue(t, nestedArrays(1, strings.Repeat(sibling, 64)))
	if err != nil {
		t.Fatal(err)
	}
	var want []interface{}
	for i := 0; i < 64; i++ {
		want = append(want, []interface{}{7})
	}
	if !reflect.DeepEqual(v.Value, want) {
		t.Fatalf("expected 64 arrays side by side, got %v", v.Value)
	}
}

// TestValueDepthLimitAppliesToEveryResponse covers every response type that carries
// values: a value at the limit is accepted, one that is too deep discards the response.
func TestValueDepthLimitAppliesToEveryResponse(t *testing.T) {
	ctx := context.Background()
	operations := map[string]struct {
		body string // of the response, with %s for the <Value>
		call func(s *Server, crh *string) (result, zero interface{}, err error)
	}{
		"Read": {
			`<ReadResponse><RItemList><Items>%s</Items></RItemList></ReadResponse>`,
			func(s *Server, crh *string) (interface{}, interface{}, error) {
				result, err := callRead(s)
				return result, TRead{}, err
			},
		},
		"Write": {
			`<WriteResponse><RItemList><Items>%s</Items></RItemList></WriteResponse>`,
			func(s *Server, crh *string) (interface{}, interface{}, error) {
				result, err := callWrite(s)
				return result, TWrite{}, err
			},
		},
		"Subscribe": {
			`<SubscribeResponse><RItemList><Items><ItemValue>%s</ItemValue></Items></RItemList></SubscribeResponse>`,
			func(s *Server, crh *string) (interface{}, interface{}, error) {
				var cih []string
				result, err := s.Subscribe(ctx, []TItem{{ItemName: "Demo/Tank1/Level"}}, crh, &cih, "", true, 0, nil)
				return result, TSubscribe{}, err
			},
		},
		"SubscriptionPolledRefresh": {
			`<SubscriptionPolledRefreshResponse><RItemList><Items>%s</Items></RItemList></SubscriptionPolledRefreshResponse>`,
			func(s *Server, crh *string) (interface{}, interface{}, error) {
				result, err := s.SubscriptionPolledRefresh(ctx, "demo-handle", 0, "", crh, nil, TServerTime{UseClientTime: true})
				return result, TSubscriptionPolledRefresh{}, err
			},
		},
		"Browse": {
			`<BrowseResponse><Elements><Properties>%s</Properties></Elements></BrowseResponse>`,
			func(s *Server, crh *string) (interface{}, interface{}, error) {
				result, err := s.Browse(ctx, "Demo", crh, "", TBrowseOptions{})
				return result, TBrowse{}, err
			},
		},
		"GetProperties": {
			`<GetPropertiesResponse><PropertyLists><Properties>%s</Properties></PropertyLists></GetPropertiesResponse>`,
			func(s *Server, crh *string) (interface{}, interface{}, error) {
				result, err := s.GetProperties(ctx, []TItem{{ItemName: "Demo/Tank1/Level"}}, TPropertyOptions{}, crh, "")
				return result, TGetProperties{}, err
			},
		},
	}
	for name, op := range operations {
		t.Run(name, func(t *testing.T) {
			crh := ""
			result, zero, err := op.call(bodyServer(t, fmt.Sprintf(op.body, nestedArrays(maxValueDepth, ""))), &crh)
			if err != nil {
				t.Fatalf("expected a value at the limit to decode, got: %v", err)
			}
			if reflect.DeepEqual(result, zero) {
				t.Fatal("expected the response to be decoded, got a zero result")
			}

			result, zero, err = op.call(bodyServer(t, fmt.Sprintf(op.body, nestedArrays(maxValueDepth+1, ""))), &crh)
			if err == nil || !strings.Contains(err.Error(), "levels") {
				t.Fatalf("expected an error naming the limit, got: %v", err)
			}
			if !reflect.DeepEqual(result, zero) {
				t.Errorf("expected a zero result, got %+v", result)
			}
		})
	}
}

// TestValueDepthLimitAppliesToEveryElement goes through the kinds of elements an
// ArrayOfAnyType can hold: each decodes on the last level, and each is an error below it,
// even a null element, which is not decoded.
func TestValueDepthLimitAppliesToEveryElement(t *testing.T) {
	for name, tc := range map[string]struct {
		element string
		want    interface{}
	}{
		"scalar":         {intElement, 7},
		"typed array":    {`<a xsi:type="ns1:ArrayOfInt"><int>7</int></a>`, []interface{}{7}},
		"empty array":    {`<a xsi:type="ns1:ArrayOfAnyType"/>`, []interface{}(nil)},
		"null":           {`<a xsi:nil="true"/>`, nil},
		"null of a type": {`<a xsi:type="ns1:ArrayOfAnyType" xsi:nil="true"/>`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			v, err := decodeValue(t, nestedArrays(maxValueDepth-1, tc.element))
			if err != nil {
				t.Fatalf("expected an element at the limit to decode, got: %v", err)
			}
			got := v.Value
			for i := 0; i < maxValueDepth-1; i++ {
				list, ok := got.([]interface{})
				if !ok || len(list) != 1 {
					t.Fatalf("level %d: expected an array of one element, got %v", i+1, got)
				}
				got = list[0]
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("expected %#v, got %#v", tc.want, got)
			}

			_, err = decodeValue(t, nestedArrays(maxValueDepth, tc.element))
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("more than %d levels", maxValueDepth)) {
				t.Errorf("expected an error naming the limit, got: %v", err)
			}
		})
	}
}

// TestValueDepthLimitAppliesToFailedItems pins down that the error code of an item or
// property, which makes an empty value acceptable, doesn't do so for one that is too deep.
func TestValueDepthLimitAppliesToFailedItems(t *testing.T) {
	for name, element := range map[string]string{
		"array":                `<a xsi:type="ns1:ArrayOfAnyType"/>`,
		"empty number":         `<a xsi:type="xsd:int"/>`,
		"empty without a type": `<a/>`,
	} {
		value := nestedArrays(maxValueDepth, element)
		t.Run(name, func(t *testing.T) {
			check := func(operation string, err error, zero bool) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("more than %d levels", maxValueDepth)) {
					t.Errorf("%s: expected an error naming the limit, got: %v", operation, err)
				}
				if !zero {
					t.Errorf("%s: expected a zero result", operation)
				}
			}
			read, err := callRead(bodyServer(t, `<ReadResponse><RItemList><Items ResultID="E_FAIL">`+value+`</Items></RItemList></ReadResponse>`))
			check("Read", err, reflect.DeepEqual(read, TRead{}))
			crh := ""
			s := bodyServer(t, `<GetPropertiesResponse><PropertyLists><Properties ResultID="E_FAIL">`+value+`</Properties></PropertyLists></GetPropertiesResponse>`)
			properties, err := s.GetProperties(context.Background(), []TItem{{ItemName: "Demo/Tank1/Level"}}, TPropertyOptions{}, &crh, "")
			check("GetProperties", err, reflect.DeepEqual(properties, TGetProperties{}))
		})
	}
}
