package gopcxmlda

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"math/big"
	"net"
	"net/http"
	"path"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// stationName has its own text form, like any fmt.Stringer passed as a value.
type stationName struct{ name string }

func (n stationName) String() string { return n.name }

// textPosition is one place in a request that takes text of the caller.
type textPosition struct {
	name string
	part string // names the place in the error
	call func(s *Server, text string) error
}

// textPositions lists every place of every operation that takes text of the caller.
func textPositions() []textPosition {
	ctx := context.Background()
	str := func() *string { h := ""; return &h }
	strs := func() *[]string { var h []string; return &h }
	handle := func(text string) (*string, *[]string) { return str(), &[]string{text} }
	item := []TItem{{ItemName: "Plant/A", Value: TValue{Value: 1}}}
	var positions []textPosition
	add := func(name, part string, call func(s *Server, text string) error) {
		positions = append(positions, textPosition{name, part, call})
	}

	getStatus := func(s *Server, crh *string, namespace string) error {
		_, err := s.GetStatus(ctx, crh, namespace)
		return err
	}
	add("GetStatus/LocaleID", "LocaleID", func(s *Server, text string) error { s.LocaleID = text; return getStatus(s, str(), "") })
	add("GetStatus/ClientRequestHandle", "ClientRequestHandle", func(s *Server, text string) error { return getStatus(s, &text, "") })

	// The four operations with an options map.
	type optionCall func(s *Server, items []TItem, crh *string, cih *[]string, namespace string, options map[string]interface{}) error
	withOptions := map[string]optionCall{
		"Read": func(s *Server, items []TItem, crh *string, cih *[]string, namespace string, options map[string]interface{}) error {
			_, err := s.Read(ctx, items, crh, cih, namespace, options)
			return err
		},
		"Write": func(s *Server, items []TItem, crh *string, cih *[]string, namespace string, options map[string]interface{}) error {
			_, err := s.Write(ctx, items, crh, cih, namespace, options)
			return err
		},
		"Subscribe": func(s *Server, items []TItem, crh *string, cih *[]string, namespace string, options map[string]interface{}) error {
			_, err := s.Subscribe(ctx, items, crh, cih, namespace, false, 0, options)
			return err
		},
		"SubscriptionPolledRefresh": func(s *Server, _ []TItem, crh *string, _ *[]string, namespace string, options map[string]interface{}) error {
			_, err := s.SubscriptionPolledRefresh(ctx, "sub", 0, namespace, crh, options, TServerTime{})
			return err
		},
	}
	for operation, call := range withOptions {
		add(operation+"/Server.LocaleID", `"LocaleID"`, func(s *Server, text string) error {
			s.LocaleID = text
			return call(s, item, str(), strs(), "", nil)
		})
		add(operation+"/ClientRequestHandle", `"ClientRequestHandle"`, func(s *Server, text string) error {
			return call(s, item, &text, strs(), "", nil)
		})
		for _, key := range []string{"LocaleID", "ReturnItemName", "RequestDeadline"} {
			add(operation+"/option "+key, `"`+key+`"`, func(s *Server, text string) error {
				return call(s, item, str(), strs(), "", map[string]interface{}{key: text})
			})
		}
		add(operation+"/option with a text form", `"Vendor"`, func(s *Server, text string) error {
			return call(s, item, str(), strs(), "", map[string]interface{}{"Vendor": stationName{text}})
		})
		if operation == "SubscriptionPolledRefresh" {
			continue
		}
		add(operation+"/ItemName", "Items[1].ItemName", func(s *Server, text string) error {
			crh, cih := str(), strs()
			return call(s, []TItem{item[0], {ItemName: text, Value: TValue{Value: 1}}}, crh, cih, "", nil)
		})
		add(operation+"/ItemPath", "Items[0].ItemPath", func(s *Server, text string) error {
			return call(s, []TItem{{ItemName: "Plant/A", ItemPath: text, Value: TValue{Value: 1}}}, str(), strs(), "", nil)
		})
		add(operation+"/ClientItemHandle", "Items[0].ClientItemHandle", func(s *Server, text string) error {
			crh, cih := handle(text)
			return call(s, item, crh, cih, "", nil)
		})
	}

	// Written values.
	for name, v := range map[string]struct {
		part  string
		value func(text string) TValue
	}{
		"string":          {`value of item 1 ("Plant/B"):`, func(t string) TValue { return TValue{Value: t} }},
		"[]string":        {`value of item 1 ("Plant/B"), element 1:`, func(t string) TValue { return TValue{Value: []string{"ok", t}} }},
		"Stringer":        {`value of item 1 ("Plant/B"):`, func(t string) TValue { return TValue{Type: "string", Value: stationName{t}} }},
		"string as int":   {`value of item 1 ("Plant/B"):`, func(t string) TValue { return TValue{Type: "int", Value: t} }},
		"strings as ints": {`element 0:`, func(t string) TValue { return TValue{Type: "ArrayOfInt", Value: []string{t}} }},
		"anyType": {`value of item 1 ("Plant/B"), element 1:`, func(t string) TValue {
			return TValue{Type: "ArrayOfAnyType", Value: []interface{}{1, t}}
		}},
		"nested anyType": {`element 0, element 1:`, func(t string) TValue {
			return TValue{Type: "ArrayOfAnyType", Value: []interface{}{[]interface{}{1, t}}}
		}},
		"[]string in anyType": {`element 0, element 0:`, func(t string) TValue {
			return TValue{Type: "ArrayOfAnyType", Value: []interface{}{[]string{t}}}
		}},
	} {
		add("Write/value "+name, v.part, func(s *Server, text string) error {
			items := []TItem{item[0], {ItemName: "Plant/B", Value: v.value(text)}}
			_, err := s.Write(ctx, items, str(), strs(), "", nil)
			return err
		})
	}

	refresh := func(s *Server, sub string, crh *string) error {
		_, err := s.SubscriptionPolledRefresh(ctx, sub, 0, "", crh, nil, TServerTime{})
		return err
	}
	add("SubscriptionPolledRefresh/ServerSubHandle", "ServerSubHandles", func(s *Server, text string) error {
		return refresh(s, text, str())
	})

	cancel := func(s *Server, sub, namespace string, crh *string) error {
		_, err := s.SubscriptionCancel(ctx, sub, namespace, crh)
		return err
	}
	add("SubscriptionCancel/ServerSubHandle", "ServerSubHandle", func(s *Server, text string) error { return cancel(s, text, "", str()) })
	add("SubscriptionCancel/ClientRequestHandle", "ClientRequestHandle", func(s *Server, text string) error { return cancel(s, "sub", "", &text) })

	browse := func(s *Server, itemPath string, crh *string, namespace string, options TBrowseOptions) error {
		_, err := s.Browse(ctx, itemPath, crh, namespace, options)
		return err
	}
	add("Browse/itemPath", "ItemPath", func(s *Server, text string) error { return browse(s, text, str(), "", TBrowseOptions{}) })
	add("Browse/LocaleID", "LocaleID", func(s *Server, text string) error {
		s.LocaleID = text
		return browse(s, "", str(), "", TBrowseOptions{})
	})
	add("Browse/ClientRequestHandle", "ClientRequestHandle", func(s *Server, text string) error {
		return browse(s, "", &text, "", TBrowseOptions{})
	})
	for name, options := range map[string]func(text string) TBrowseOptions{
		"ItemName":          func(t string) TBrowseOptions { return TBrowseOptions{ItemName: t} },
		"ContinuationPoint": func(t string) TBrowseOptions { return TBrowseOptions{ContinuationPoint: t} },
		"BrowseFilter":      func(t string) TBrowseOptions { return TBrowseOptions{BrowseFilter: t} },
		"ElementNameFilter": func(t string) TBrowseOptions { return TBrowseOptions{ElementNameFilter: t} },
		"VendorFilter":      func(t string) TBrowseOptions { return TBrowseOptions{VendorFilter: t} },
	} {
		add("Browse/"+name, name, func(s *Server, text string) error { return browse(s, "", str(), "", options(text)) })
	}

	properties := func(s *Server, items []TItem, names []string, crh *string, namespace string) error {
		_, err := s.GetProperties(ctx, items, TPropertyOptions{PropertyNames: names}, crh, namespace)
		return err
	}
	add("GetProperties/ItemName", "ItemIDs[0].ItemName", func(s *Server, text string) error {
		return properties(s, []TItem{{ItemName: text}}, nil, str(), "")
	})
	add("GetProperties/ItemPath", "ItemIDs[0].ItemPath", func(s *Server, text string) error {
		return properties(s, []TItem{{ItemPath: text}}, nil, str(), "")
	})
	add("GetProperties/PropertyName", "PropertyNames[1]", func(s *Server, text string) error {
		return properties(s, item, []string{"value", text}, str(), "")
	})
	add("GetProperties/LocaleID", "LocaleID", func(s *Server, text string) error {
		s.LocaleID = text
		return properties(s, item, nil, str(), "")
	})
	add("GetProperties/ClientRequestHandle", "ClientRequestHandle", func(s *Server, text string) error {
		return properties(s, item, nil, &text, "")
	})

	// The namespace prefix of every operation.
	for operation, call := range withOptions {
		add(operation+"/namespace", "namespace", func(s *Server, text string) error {
			return call(s, item, str(), strs(), text, nil)
		})
	}
	add("GetStatus/namespace", "namespace", func(s *Server, text string) error { return getStatus(s, str(), text) })
	add("SubscriptionCancel/namespace", "namespace", func(s *Server, text string) error { return cancel(s, "sub", text, str()) })
	add("Browse/namespace", "namespace", func(s *Server, text string) error { return browse(s, "", str(), text, TBrowseOptions{}) })
	add("GetProperties/namespace", "namespace", func(s *Server, text string) error { return properties(s, item, nil, str(), text) })
	return positions
}

// TestTextXMLCannotCarryNeverReachesTheServer pins down that text with a character outside
// XML 1.0's Char, or that is no valid UTF-8, is an error instead of arriving as U+FFFD.
func TestTextXMLCannotCarryNeverReachesTheServer(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server contacted for %s despite invalid text", r.Header.Get("SOAPAction"))
	})
	defer ts.Close()
	bad := []struct{ text, want string }{
		{"a\x00b", "U+0000 at byte 1"},
		{"a\x01b", "U+0001 at byte 1"},
		{"a\x1fb", "U+001F at byte 1"},
		{"a\xffb", "invalid UTF-8 at byte 1"},
		{"a\ufffeb", "U+FFFE at byte 1"},
		{"a\uffffb", "U+FFFF at byte 1"},
		{"ü\xed\xa0\x80", "invalid UTF-8 at byte 2"}, // an encoded surrogate
	}
	for _, position := range textPositions() {
		t.Run(position.name, func(t *testing.T) {
			for _, tc := range bad {
				err := position.call(&Server{Url: s.Url}, tc.text)
				if err == nil {
					t.Errorf("%q: expected an error", tc.text)
					continue
				}
				for _, part := range []string{position.part, tc.want} {
					if !strings.Contains(err.Error(), part) {
						t.Errorf("%q: expected %q in the error: %v", tc.text, part, err)
					}
				}
			}
		})
	}
}

// receivedTexts parses a request as a server does and returns every attribute value and
// character data in it.
func receivedTexts(t *testing.T, request []byte) map[string]bool {
	t.Helper()
	texts := map[string]bool{}
	d := xml.NewDecoder(bytes.NewReader(request))
	for {
		token, err := d.Token()
		if err == io.EOF {
			return texts
		}
		if err != nil {
			t.Fatalf("malformed request: %v\n%s", err, request)
		}
		switch token := token.(type) {
		case xml.StartElement:
			for _, attr := range token.Attr {
				texts[attr.Value] = true
			}
		case xml.CharData:
			texts[string(token)] = true
		}
	}
}

// answeringServer answers every operation with its empty response and keeps the request.
func answeringServer(t *testing.T, request *[]byte) *Server {
	t.Helper()
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		*request, _ = io.ReadAll(r.Body)
		operation := path.Base(strings.Trim(r.Header.Get("SOAPAction"), `"`))
		_, _ = w.Write([]byte(soapEnvelope(`<` + operation + `Response/>`)))
	})
	t.Cleanup(ts.Close)
	return s
}

func TestTextXMLCanCarryArrivesUnchanged(t *testing.T) {
	var request []byte
	s := answeringServer(t, &request)
	good := []string{"a\tb", "a\nb", "a\rb", "a\r\nb", "a\ufffdb", "a\x7fb", "ü", "€", "漢", "😀", "a\u0085b", `<&>"'`, "  padded  ",
		"\ud7ff\ue000\U00010000\U0010ffff"}
	for _, position := range textPositions() {
		// A namespace is a prefix, which takes far fewer characters, and a BrowseFilter is an
		// enumeration, see TestBrowseRejectsAnUnknownBrowseFilter.
		if position.part == "namespace" || position.part == "BrowseFilter" {
			continue
		}
		t.Run(position.name, func(t *testing.T) {
			for _, text := range good {
				request = nil
				if err := position.call(&Server{Url: s.Url}, text); err != nil {
					t.Errorf("%q: %v", text, err)
					continue
				}
				if !receivedTexts(t, request)[text] {
					t.Errorf("%q did not arrive unchanged: %s", text, request)
				}
			}
		})
	}
}

// TestRequestTextCheckRejectsAKindItCannotCheck pins down that a field of a kind the check
// can't look into is an error, and is not passed on unchecked: a field added to a request
// struct later must not get text to the server that nothing has looked at. An interface is
// such a kind; encoding/xml would write the string in it with U+FFFD for the bad character.
func TestRequestTextCheckRejectsAKindItCannotCheck(t *testing.T) {
	for name, body := range map[string]interface{}{
		"interface":            struct{ Text interface{} }{"a\x00b"},
		"interface in a slice": struct{ Items []struct{ Text interface{} } }{[]struct{ Text interface{} }{{"a\x00b"}}},
		"map":                  struct{ Texts map[string]string }{map[string]string{"a": "b\x00"}},
	} {
		payload, err := marshalPayload("ns0", body)
		if err == nil || !strings.Contains(err.Error(), "can't check a "+strings.Fields(name)[0]) || !strings.Contains(err.Error(), "Text") {
			t.Errorf("%s: expected an error naming the field and its kind, got %q, %v", name, payload, err)
		}
	}
}

// TestNamespaceHasToBeAFreePrefix pins down that the namespace argument, which is written as
// the prefix of the OPC XML-DA namespace, has to be a name without a colon and none that the
// request binds to another namespace already.
func TestNamespaceHasToBeAFreePrefix(t *testing.T) {
	var request []byte
	s := answeringServer(t, &request)
	for _, position := range textPositions() {
		if position.part != "namespace" {
			continue
		}
		t.Run(position.name, func(t *testing.T) {
			for _, prefix := range []string{"a b", "1x", "-a", "a:b", ":", `a"b`, "<x", "x>", "a=b", "a/b",
				"xsd", "xsi", "SOAP-ENV", "SOAP-ENC", "xml", "xmlns"} {
				request = nil
				err := position.call(&Server{Url: s.Url}, prefix)
				if err == nil || !strings.Contains(err.Error(), "namespace") || !strings.Contains(err.Error(), strconv.Quote(prefix)) {
					t.Errorf("prefix %q: expected an error naming the namespace and the prefix, got %v", prefix, err)
				}
				if request != nil {
					t.Errorf("prefix %q: server contacted: %s", prefix, request)
				}
			}
			for _, prefix := range []string{"o", "_p", "ns-1.x", "ü", "XSD", "xmlda"} {
				request = nil
				if err := position.call(&Server{Url: s.Url}, prefix); err != nil {
					t.Errorf("prefix %q: %v", prefix, err)
					continue
				}
				if !bytes.Contains(request, []byte(" xmlns:"+prefix+`="http://opcfoundation.org/webservices/XMLDA/1.0/"`)) ||
					!bytes.Contains(request, []byte("<"+prefix+":")) {
					t.Errorf("prefix %q not used: %s", prefix, request)
				}
				receivedTexts(t, request) // well-formed
			}
		})
	}
}

// zoneNames, zoneFormat and zoneFeed are kinds that can be nil and have a text form of their own.
type zoneNames map[string]string

func (zoneNames) String() string { return "zones" }

type zoneFormat func() string

func (zoneFormat) String() string { return "format" }

type zoneFeed chan string

func (zoneFeed) String() string { return "feed" }

// TestOptionKeys pins down that a key of the options map, which becomes an attribute name,
// has to be an XML name without a colon, and that nil or a nil pointer, slice, map, channel or
// function, which has no text, is an error, even if its type has a String method.
func TestOptionKeys(t *testing.T) {
	var request []byte
	s := answeringServer(t, &request)
	ctx := context.Background()
	calls := map[string]func(options map[string]interface{}) error{
		"Read": func(options map[string]interface{}) error {
			crh, cih := "", []string(nil)
			_, err := s.Read(ctx, []TItem{{ItemName: "A"}}, &crh, &cih, "", options)
			return err
		},
		"Write": func(options map[string]interface{}) error {
			crh, cih := "", []string(nil)
			_, err := s.Write(ctx, []TItem{{ItemName: "A", Value: TValue{Value: 1}}}, &crh, &cih, "", options)
			return err
		},
		"Subscribe": func(options map[string]interface{}) error {
			crh, cih := "", []string(nil)
			_, err := s.Subscribe(ctx, []TItem{{ItemName: "A"}}, &crh, &cih, "", false, 0, options)
			return err
		},
		"SubscriptionPolledRefresh": func(options map[string]interface{}) error {
			crh := ""
			_, err := s.SubscriptionPolledRefresh(ctx, "sub", 0, "", &crh, options, TServerTime{})
			return err
		},
	}
	for operation, call := range calls {
		t.Run(operation, func(t *testing.T) {
			for _, key := range []string{"a b", `a"b`, "a<b", `a="1" b`, "a>b", "a/b", "1a", "-a", "a\x00b", "a\xffb",
				// A colon would make it a prefixed name: one with a prefix that isn't bound, or a
				// namespace declaration, which can rebind a prefix of the request itself.
				"demo:Flag", "xmlns:demo", "xmlns:ns0", "xsi:type", "a:b:c", ":", ":a", "a:"} {
				request = nil
				err := call(map[string]interface{}{key: "v"})
				if err == nil || !strings.Contains(err.Error(), "option key") {
					t.Errorf("key %q: expected an error naming the option key, got %v", key, err)
				}
				if request != nil {
					t.Errorf("key %q: server contacted", key)
				}
			}
			for _, key := range []string{"Kü", "Vendor.Option-1_x", "_a", "漢"} {
				request = nil
				if err := call(map[string]interface{}{key: "v"}); err != nil {
					t.Errorf("key %q: %v", key, err)
					continue
				}
				if !bytes.Contains(request, []byte(" "+key+`="v"`)) {
					t.Errorf("key %q not sent: %s", key, request)
				}
				receivedTexts(t, request) // well-formed
			}
			for _, value := range []interface{}{nil, (*time.Time)(nil), (*big.Int)(nil), (*bool)(nil),
				net.IP(nil), zoneNames(nil), zoneFormat(nil), zoneFeed(nil), []string(nil), map[string]string(nil)} {
				request = nil
				err := call(map[string]interface{}{"RequestDeadline": value})
				if err == nil || !strings.Contains(err.Error(), `option "RequestDeadline": nil`) || strings.Contains(err.Error(), "<nil>") {
					t.Errorf("nil value of type %T: expected an error naming the option, got %v", value, err)
				}
				if request != nil {
					t.Errorf("nil value of type %T: server contacted: %s", value, request)
				}
			}
		})
	}
}

// TestOptionKeysWithSurroundingWhitespace pins down that XML whitespace around a key of the
// options map isn't part of the name, and that a key with nothing else is left out.
func TestOptionKeysWithSurroundingWhitespace(t *testing.T) {
	var request []byte
	s := answeringServer(t, &request)
	s.LocaleID = "de-DE"
	ctx := context.Background()
	calls := map[string]func(options map[string]interface{}) error{
		"Read": func(options map[string]interface{}) error {
			crh, cih := "handle", []string(nil)
			_, err := s.Read(ctx, []TItem{{ItemName: "A"}}, &crh, &cih, "", options)
			return err
		},
		"Write": func(options map[string]interface{}) error {
			crh, cih := "handle", []string(nil)
			_, err := s.Write(ctx, []TItem{{ItemName: "A", Value: TValue{Value: 1}}}, &crh, &cih, "", options)
			return err
		},
		"Subscribe": func(options map[string]interface{}) error {
			crh, cih := "handle", []string(nil)
			_, err := s.Subscribe(ctx, []TItem{{ItemName: "A"}}, &crh, &cih, "", false, 0, options)
			return err
		},
		"SubscriptionPolledRefresh": func(options map[string]interface{}) error {
			crh := "handle"
			_, err := s.SubscriptionPolledRefresh(ctx, "sub", 0, "", &crh, options, TServerTime{})
			return err
		},
	}
	// sent returns the attributes of the <Options> element of the request.
	sent := func(t *testing.T) map[string]string {
		t.Helper()
		receivedTexts(t, request) // well-formed
		d := xml.NewDecoder(bytes.NewReader(request))
		for {
			token, err := d.Token()
			if err != nil {
				t.Fatalf("no Options element (%v): %s", err, request)
			}
			if start, ok := token.(xml.StartElement); ok && start.Name.Local == "Options" {
				attrs := map[string]string{}
				for _, attr := range start.Attr {
					if _, twice := attrs[attr.Name.Local]; twice {
						t.Errorf("attribute %q twice: %s", attr.Name.Local, request)
					}
					attrs[attr.Name.Local] = attr.Value
				}
				return attrs
			}
		}
	}
	for operation, call := range calls {
		t.Run(operation, func(t *testing.T) {
			for _, key := range []string{"ReturnErrorText ", " ReturnErrorText", "ReturnErrorText\n", "\t\r\n ReturnErrorText \n"} {
				request = nil
				options := map[string]interface{}{key: true}
				if err := call(options); err != nil {
					t.Errorf("key %q: %v", key, err)
					continue
				}
				want := map[string]string{"ReturnErrorText": "true", "ClientRequestHandle": "handle", "LocaleID": "de-DE"}
				if got := sent(t); !reflect.DeepEqual(got, want) {
					t.Errorf("key %q: expected %v, got %v", key, want, got)
				}
				if _, ok := options[key]; !ok || len(options) != 1 {
					t.Errorf("key %q: the caller's map was changed: %v", key, options)
				}
			}
			for _, key := range []string{"", " ", "\r\n\t"} {
				request = nil
				if err := call(map[string]interface{}{key: "v"}); err != nil {
					t.Errorf("key %q: %v", key, err)
					continue
				}
				want := map[string]string{"ClientRequestHandle": "handle", "LocaleID": "de-DE"}
				if got := sent(t); !reflect.DeepEqual(got, want) {
					t.Errorf("key %q: expected %v, got %v", key, want, got)
				}
			}
			// The trimmed key takes precedence over Server.LocaleID like the plain one, and
			// the ClientRequestHandle argument replaces it.
			request = nil
			if err := call(map[string]interface{}{" LocaleID ": "en-US", "ClientRequestHandle\n": "other"}); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"ClientRequestHandle": "handle", "LocaleID": "en-US"}
			if got := sent(t); !reflect.DeepEqual(got, want) {
				t.Errorf("expected %v, got %v", want, got)
			}
			for _, keys := range [][2]string{{"ReturnErrorText", "ReturnErrorText "}, {" LocaleID", "LocaleID "}} {
				request = nil
				err := call(map[string]interface{}{keys[0]: true, keys[1]: false})
				for _, key := range keys {
					if err == nil || !strings.Contains(err.Error(), strconv.Quote(key)) {
						t.Errorf("expected an error naming %q, got %v", key, err)
					}
				}
				if request != nil {
					t.Errorf("keys %q: server contacted", keys)
				}
			}
			// Other whitespace than XML's is not trimmed.
			for _, key := range []string{"ReturnErrorText\u00a0", "\vReturnErrorText"} {
				request = nil
				if err := call(map[string]interface{}{key: true}); err == nil || request != nil {
					t.Errorf("key %q: expected it to be refused, got %v", key, err)
				}
			}
		})
	}

	t.Run("Read MaxAge", func(t *testing.T) {
		request = nil
		if err := calls["Read"](map[string]interface{}{" MaxAge\n": 500}); err != nil {
			t.Fatal(err)
		}
		if _, ok := sent(t)["MaxAge"]; ok || !bytes.Contains(request, []byte(`ItemList MaxAge="500"`)) {
			t.Errorf("expected MaxAge on the item list: %s", request)
		}
	})
}
