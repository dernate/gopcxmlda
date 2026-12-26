package gopcxmlda

import (
	"context"
	"errors"
	"io"
	"log"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestUnsupportedMediaTypeIsReported covers what issue #4 looked like from the
// caller's side: a strict server rejecting the request with 415 and an HTML body. The
// status must be visible in the error, and no half-parsed result may be returned.
func TestUnsupportedMediaTypeIsReported(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusUnsupportedMediaType)
		_, _ = w.Write([]byte("<html><body><h1>415 Unsupported Media Type</h1></body></html>"))
	})
	defer ts.Close()

	crh := ""
	status, err := s.GetStatus(context.Background(), &crh, "")
	if err == nil || !strings.Contains(err.Error(), "415") {
		t.Fatalf("expected an error mentioning status 415, got: %v", err)
	}
	if status.Response.Result.ServerState != "" {
		t.Fatalf("expected a zero result, got %+v", status)
	}
}

func TestMalformedResponseBodyIsAnError(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<SOAP-ENV:Envelope><SOAP-ENV:Body><GetStatusResponse>`))
	})
	defer ts.Close()

	crh := ""
	if _, err := s.GetStatus(context.Background(), &crh, ""); err == nil {
		t.Fatal("expected an error for a truncated response body")
	}
}

// TestResponseCutOffInTransitIsAnError checks a connection that breaks within the body:
// nothing is returned, and the HTTP status stays part of the error next to the cause.
func TestResponseCutOffInTransitIsAnError(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusInternalServerError} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			body := soapEnvelope(`<GetStatusResponse><GetStatusResult ServerState="running"/></GetStatusResponse>`)
			s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				// The document itself is complete, only the announced length isn't reached.
				w.Header().Set("Content-Length", strconv.Itoa(len(body)+1))
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			})
			defer ts.Close()
			crh := ""
			response, err := s.GetStatus(context.Background(), &crh, "")
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("expected io.ErrUnexpectedEOF, got: %v", err)
			}
			if err != nil && status != http.StatusOK && !strings.Contains(err.Error(), "500") {
				t.Errorf("expected the status in the error, got: %v", err)
			}
			if !reflect.DeepEqual(response, TGetStatus{}) {
				t.Errorf("expected a zero result, got %+v", response)
			}
		})
	}
}

// TestUnreachableServerReturnsTransportErrorOnly pins down that a transport failure is
// reported as-is, without a spurious XML "EOF" error from decoding an empty body.
func TestUnreachableServerReturnsTransportErrorOnly(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {})
	ts.Close() // nothing listens on the URL any more

	crh := ""
	_, err := s.GetStatus(context.Background(), &crh, "")
	if err == nil {
		t.Fatal("expected an error for an unreachable server")
	}
	if strings.Contains(err.Error(), "EOF") {
		t.Fatalf("expected only the transport error, got: %v", err)
	}
}

func TestCanceledContextAbortsRequest(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("server should not be reached with an already canceled context")
	})
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	crh := ""
	if _, err := s.GetStatus(ctx, &crh, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}

func TestSlowServerHitsTimeout(t *testing.T) {
	release := make(chan struct{})
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) { <-release })
	defer ts.Close()
	defer close(release)
	s.Timeout = 50 * time.Millisecond

	crh := ""
	start := time.Now()
	if _, err := s.GetStatus(context.Background(), &crh, ""); err == nil {
		t.Fatal("expected a timeout error")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("expected the configured 50ms timeout to apply, took %v", elapsed)
	}
}

// TestRequestsWithoutRequiredContentAreAnError pins down that a request without the item or
// handle that the specification requires is an error and isn't sent: "at least one Item is
// required" (sections 3.3.1, 3.4.1 and 3.5.1), "at least one handle is required" (section
// 3.6.1). A handle too many for no items stays the more specific error.
func TestRequestsWithoutRequiredContentAreAnError(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server contacted for %s without the required content", r.Header.Get("SOAPAction"))
	})
	defer ts.Close()
	ctx := context.Background()

	for operation, call := range map[string]func(items []TItem, cih *[]string) error{
		"Read": func(items []TItem, cih *[]string) error {
			_, err := s.Read(ctx, items, new(string), cih, "", nil)
			return err
		},
		"Write": func(items []TItem, cih *[]string) error {
			_, err := s.Write(ctx, items, new(string), cih, "", nil)
			return err
		},
		"Subscribe": func(items []TItem, cih *[]string) error {
			_, err := s.Subscribe(ctx, items, new(string), cih, "", true, 0, nil)
			return err
		},
	} {
		want := "gopcxmlda: " + operation + " needs at least one item"
		for _, items := range [][]TItem{nil, {}} {
			if err := call(items, new([]string)); err == nil || err.Error() != want {
				t.Errorf("%s of %#v: expected %q, got %v", operation, items, want, err)
			}
		}
		if err := call(nil, &[]string{"h0"}); err == nil || !strings.Contains(err.Error(), "got 1 ClientItemHandles for 0 items") {
			t.Errorf("%s: expected the error for the number of handles, got %v", operation, err)
		}
	}

	_, err := s.SubscriptionPolledRefresh(ctx, "", 0, "", new(string), nil, TServerTime{})
	if want := "gopcxmlda: SubscriptionPolledRefresh needs a serverSubHandle"; err == nil || err.Error() != want {
		t.Errorf("expected %q, got %v", want, err)
	}
}

// TestInvalidArgumentsNeverReachTheServer checks the argument validation of every
// public method: each case must fail with an error before any request is sent.
func TestInvalidArgumentsNeverReachTheServer(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server contacted for %s despite invalid arguments", r.Header.Get("SOAPAction"))
	})
	defer ts.Close()
	ctx := context.Background()
	items := []TItem{{ItemName: "A", Value: TValue{Value: 1}}, {ItemName: "B", Value: TValue{Value: 2}}}
	crh := func() *string { s := ""; return &s }
	oneHandle := func() *[]string { h := []string{"only-one"}; return &h }
	noHandles := func() *[]string { var h []string; return &h }

	cases := map[string]func() error{
		"GetStatus nil request handle": func() error { _, err := s.GetStatus(ctx, nil, ""); return err },
		"Read nil request handle":      func() error { _, err := s.Read(ctx, items, nil, noHandles(), "", nil); return err },
		"Read nil request handle, item handles given": func() error {
			_, err := s.Read(ctx, items[:1], nil, oneHandle(), "", nil)
			return err
		},
		"Write nil request handle, item handles given": func() error {
			_, err := s.Write(ctx, items[:1], nil, oneHandle(), "", nil)
			return err
		},
		"Subscribe nil request handle, item handles given": func() error {
			_, err := s.Subscribe(ctx, items[:1], nil, oneHandle(), "", false, 0, nil)
			return err
		},
		"Read nil item handles":        func() error { _, err := s.Read(ctx, items, crh(), nil, "", nil); return err },
		"Read mismatched item handles": func() error { _, err := s.Read(ctx, items, crh(), oneHandle(), "", nil); return err },
		"Read invalid MaxAge": func() error {
			_, err := s.Read(ctx, items, crh(), noHandles(), "", map[string]interface{}{MaxAgeOption: -1})
			return err
		},
		"Browse nil request handle": func() error { _, err := s.Browse(ctx, "", nil, "", TBrowseOptions{}); return err },
		"Browse unknown filter": func() error {
			_, err := s.Browse(ctx, "", crh(), "", TBrowseOptions{BrowseFilter: "Branch"})
			return err
		},
		"Browse negative MaxElementsReturned": func() error {
			_, err := s.Browse(ctx, "", crh(), "", TBrowseOptions{MaxElementsReturned: -1})
			return err
		},
		"Write nil request handle":      func() error { _, err := s.Write(ctx, items, nil, noHandles(), "", nil); return err },
		"Write mismatched item handles": func() error { _, err := s.Write(ctx, items, crh(), oneHandle(), "", nil); return err },
		"Write nil value": func() error {
			_, err := s.Write(ctx, []TItem{{ItemName: "A"}}, crh(), noHandles(), "", nil)
			return err
		},
		"Write nil value with an explicit type": func() error {
			_, err := s.Write(ctx, []TItem{{ItemName: "A", Value: TValue{Type: "string"}}}, crh(), noHandles(), "", nil)
			return err
		},
		"Write nil element in a slice": func() error {
			value := TValue{Type: "ArrayOfAnyType", Value: []interface{}{1, nil}}
			_, err := s.Write(ctx, []TItem{{ItemName: "A", Value: value}}, crh(), noHandles(), "", nil)
			return err
		},
		"Write nil element in a nested slice": func() error {
			value := TValue{Type: "ArrayOfAnyType", Value: []interface{}{[]interface{}{nil}}}
			_, err := s.Write(ctx, []TItem{{ItemName: "A", Value: value}}, crh(), noHandles(), "", nil)
			return err
		},
		"Write []interface{} without a type": func() error {
			_, err := s.Write(ctx, []TItem{{ItemName: "A", Value: TValue{Value: []interface{}{1}}}}, crh(), noHandles(), "", nil)
			return err
		},
		"Write unsupported value type": func() error {
			_, err := s.Write(ctx, []TItem{{ItemName: "A", Value: TValue{Value: struct{}{}}}}, crh(), noHandles(), "", nil)
			return err
		},
		"Subscribe nil request handle": func() error {
			_, err := s.Subscribe(ctx, items, nil, noHandles(), "", false, 0, nil)
			return err
		},
		"Subscribe mismatched item handles": func() error {
			_, err := s.Subscribe(ctx, items, crh(), oneHandle(), "", false, 0, nil)
			return err
		},
		"SubscriptionPolledRefresh nil request handle": func() error {
			_, err := s.SubscriptionPolledRefresh(ctx, "h", 0, "", nil, nil, TServerTime{UseClientTime: true})
			return err
		},
		"SubscriptionCancel nil request handle": func() error { _, err := s.SubscriptionCancel(ctx, "h", "", nil); return err },
		"GetProperties nil request handle": func() error {
			_, err := s.GetProperties(ctx, items, TPropertyOptions{}, nil, "")
			return err
		},
	}
	// Subscribe parameters outside the range of the specification.
	for name, item := range map[string]TItem{
		"sampling rate over xs:int": {ItemName: "A", RequestedSamplingRate: 3_000_000_000},
		"deadband +Inf":             {ItemName: "A", DeadBand: math.Inf(1)},
		"deadband -Inf":             {ItemName: "A", DeadBand: math.Inf(-1)},
		"deadband NaN":              {ItemName: "A", DeadBand: math.NaN()},
		"negative deadband":         {ItemName: "A", DeadBand: -5},
		"deadband just below 0":     {ItemName: "A", DeadBand: -0.5},
		"deadband over 100":         {ItemName: "A", DeadBand: 150},
	} {
		cases["Subscribe "+name] = func() error {
			_, err := s.Subscribe(ctx, []TItem{item}, crh(), noHandles(), "", false, 0, nil)
			return err
		}
	}
	cases["Subscribe ping rate over xs:int"] = func() error {
		_, err := s.Subscribe(ctx, items, crh(), noHandles(), "", false, 4_000_000_000, nil)
		return err
	}
	// Values that have no representation in their declared type.
	number, now := 42, time.Now()
	for name, value := range map[string]TValue{
		"decimal +Inf":        {Type: "decimal", Value: math.Inf(1)},
		"decimal -Inf":        {Type: "decimal", Value: math.Inf(-1)},
		"decimal NaN":         {Type: "decimal", Value: math.NaN()},
		"decimal float32 Inf": {Type: "decimal", Value: float32(math.Inf(1))},
		"ArrayOfDecimal NaN":  {Type: "ArrayOfDecimal", Value: []float64{1, math.NaN()}},

		"pointer as int":                 {Type: "int", Value: &number},
		"nil pointer as int":             {Type: "int", Value: (*int)(nil)},
		"nil *big.Int as decimal":        {Type: "decimal", Value: (*big.Int)(nil)},
		"nil *big.Int as string":         {Type: "string", Value: (*big.Int)(nil)},
		"*time.Time as dateTime":         {Type: "dateTime", Value: &now},
		"map as string":                  {Type: "string", Value: map[string]int{"a": 1}},
		"struct as string":               {Type: "string", Value: struct{ A int }{1}},
		"channel as string":              {Type: "string", Value: make(chan int)},
		"func as string":                 {Type: "string", Value: func() {}},
		"slice as int":                   {Type: "int", Value: []int{1, 2}},
		"[]byte as string":               {Type: "string", Value: []byte{1, 2}},
		"array as base64Binary":          {Type: "base64Binary", Value: [2]byte{1, 2}},
		"int as ArrayOfInt":              {Type: "ArrayOfInt", Value: 5},
		"string as ArrayOfAnyType":       {Type: "ArrayOfAnyType", Value: "ab"},
		"pointer as ArrayOfInt":          {Type: "ArrayOfInt", Value: &[]int{1}},
		"nested slice in ArrayOfInt":     {Type: "ArrayOfInt", Value: [][]int{{1, 2}}},
		"[]byte in ArrayOfString":        {Type: "ArrayOfString", Value: [][]byte{{1, 2}}},
		"pointer in an ArrayOfAnyType":   {Type: "ArrayOfAnyType", Value: []interface{}{&number}},
		"decimal exponent string":        {Type: "decimal", Value: "1e6"},
		"decimal signed exponent string": {Type: "decimal", Value: "1E+06"},
		"decimal INF string":             {Type: "decimal", Value: "INF"},
		"decimal NaN text string":        {Type: "decimal", Value: "NaN"},
		"decimal fraction string":        {Type: "decimal", Value: "1/4"},
		"decimal comma string":           {Type: "decimal", Value: "1,5"},
		"decimal lone point string":      {Type: "decimal", Value: "."},
		"decimal lone sign string":       {Type: "decimal", Value: "+"},
		"decimal empty string":           {Type: "decimal", Value: ""},
		"decimal whitespace only string": {Type: "decimal", Value: " \t\n"},
		"decimal inner space string":     {Type: "decimal", Value: "1 2"},
		"decimal hex string":             {Type: "decimal", Value: "0x10"},
		"decimal non-XML space string":   {Type: "decimal", Value: "\u00a012"},
	} {
		cases["Write "+name] = func() error {
			_, err := s.Write(ctx, []TItem{{ItemName: "A", Value: value}}, crh(), noHandles(), "", nil)
			return err
		}
	}
	for name, call := range cases {
		t.Run(name, func(t *testing.T) {
			if err := call(); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

// TestArgumentErrorsSayWhatIsWrong checks that the error for an invalid argument names the
// argument and, if there are several items, the item: a caller who writes or subscribes to
// hundreds of them has to find the one.
func TestArgumentErrorsSayWhatIsWrong(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server contacted for %s despite invalid arguments", r.Header.Get("SOAPAction"))
	})
	defer ts.Close()
	ctx := context.Background()
	read := func(crh *string, cih *[]string, maxAge *int, options map[string]interface{}) error {
		_, err := s.Read(ctx, []TItem{{ItemName: "Plant/First"}, {ItemName: "Plant/Second", MaxAge: maxAge}}, crh, cih, "", options)
		return err
	}
	write := func(value TValue) error {
		crh, cih := "", []string(nil)
		_, err := s.Write(ctx, []TItem{{ItemName: "Plant/First", Value: TValue{Value: 1}}, {ItemName: "Plant/Second", Value: value}},
			&crh, &cih, "", nil)
		return err
	}
	crh, one, none := "crh1", []string{"h0"}, []string(nil)
	getStatus := func(s *Server, crh *string) error { _, err := s.GetStatus(ctx, crh, ""); return err }
	for name, tc := range map[string]struct {
		err  error
		want []string
	}{
		"no URL":                   {getStatus(&Server{}, &crh), []string{"Server.Url"}},
		"nil request handle":       {getStatus(s, nil), []string{"ClientRequestHandle"}},
		"Read nil request handle":  {read(nil, &none, nil, nil), []string{"ClientRequestHandle"}},
		"nil item handles":         {read(&crh, nil, nil, nil), []string{"ClientItemHandles"}},
		"number of item handles":   {read(&crh, &one, nil, nil), []string{"got 1 ClientItemHandles for 2 items"}},
		"MaxAge of an item":        {read(&crh, &none, MaxAgeMillis(-1), nil), []string{"MaxAge -1", `"Plant/Second"`}},
		"MaxAge out of range":      {read(&crh, &none, nil, map[string]interface{}{"MaxAge": -7}), []string{`"MaxAge"`, "-7"}},
		"MaxAge fraction":          {read(&crh, &none, nil, map[string]interface{}{"MaxAge": 2.5}), []string{`"MaxAge"`, "2.5"}},
		"MaxAge text":              {read(&crh, &none, nil, map[string]interface{}{"MaxAge": "soon"}), []string{`"MaxAge"`, `"soon"`}},
		"MaxAge type":              {read(&crh, &none, nil, map[string]interface{}{"MaxAge": true}), []string{`"MaxAge"`, "bool"}},
		"no value":                 {write(TValue{Type: "int"}), []string{`"Plant/Second"`, "nil"}},
		"value of an unknown type": {write(TValue{Value: complex64(1)}), []string{`"Plant/Second"`, "complex64"}},
		"single value as array":    {write(TValue{Type: "ArrayOfInt", Value: 5}), []string{`"Plant/Second"`, "ArrayOfInt"}},
		"slice as single value":    {write(TValue{Type: "short", Value: []int{5}}), []string{`"Plant/Second"`, "[]int", "short"}},
		"no decimal":               {write(TValue{Type: "decimal", Value: math.Inf(1)}), []string{`"Plant/Second"`, "decimal"}},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.err == nil {
				t.Fatal("expected an error")
			}
			for _, want := range tc.want {
				if !strings.Contains(tc.err.Error(), want) {
					t.Errorf("expected %q in the error, got: %v", want, tc.err)
				}
			}
		})
	}
}

// TestUnusableURLIsReportedAsSuch checks that a Server.Url no request can be made for is
// the error the caller gets, not a missing response.
func TestUnusableURLIsReportedAsSuch(t *testing.T) {
	s := &Server{Url: &url.URL{Scheme: "http", Host: "opc server.invalid"}}
	crh := ""
	_, err := s.GetStatus(context.Background(), &crh, "")
	var urlErr *url.Error
	if !errors.As(err, &urlErr) || urlErr.Op != "parse" {
		t.Errorf("expected a *url.Error for the host, got: %v", err)
	}
}

// TestFailedCancelIsNeverASuccess checks that SubscriptionCancel returns false whenever it
// returns an error, also if nothing was sent: a caller who only looks at the bool would
// otherwise leave the subscription open.
func TestFailedCancelIsNeverASuccess(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("server contacted") })
	defer ts.Close()
	crh := "crh1"
	for name, cancel := range map[string]func() (bool, error){
		"nil request handle":  func() (bool, error) { return s.SubscriptionCancel(context.Background(), "sub1", "", nil) },
		"text XML can't have": func() (bool, error) { return s.SubscriptionCancel(context.Background(), "sub\x00", "", &crh) },
		"no URL":              func() (bool, error) { return (&Server{}).SubscriptionCancel(context.Background(), "sub1", "", &crh) },
	} {
		if ok, err := cancel(); ok || err == nil {
			t.Errorf("%s: expected false and an error, got %t, %v", name, ok, err)
		}
	}
}

// TestReturnedErrorsAreLogged checks the README's promise ("Responses, HTTP and logging")
// that the errors the methods return are also written to the standard log package, for
// arguments that are refused, for a response that is no answer and for a SOAP fault. A call
// without an error logs nothing.
func TestReturnedErrorsAreLogged(t *testing.T) {
	var logged strings.Builder
	out := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(out)

	ctx := context.Background()
	items := []TItem{{ItemName: "A", Value: TValue{Value: 1}}}
	// Each call is made with the given request handle, namespace and options.
	calls := map[string]func(s *Server, crh *string, namespace string, options map[string]interface{}) error{
		"GetStatus": func(s *Server, crh *string, namespace string, _ map[string]interface{}) error {
			_, err := s.GetStatus(ctx, crh, namespace)
			return err
		},
		"Read": func(s *Server, crh *string, namespace string, options map[string]interface{}) error {
			_, err := s.Read(ctx, items, crh, new([]string), namespace, options)
			return err
		},
		"Write": func(s *Server, crh *string, namespace string, options map[string]interface{}) error {
			_, err := s.Write(ctx, items, crh, new([]string), namespace, options)
			return err
		},
		"Browse": func(s *Server, crh *string, namespace string, _ map[string]interface{}) error {
			_, err := s.Browse(ctx, "", crh, namespace, TBrowseOptions{})
			return err
		},
		"Subscribe": func(s *Server, crh *string, namespace string, options map[string]interface{}) error {
			_, err := s.Subscribe(ctx, items, crh, new([]string), namespace, false, 0, options)
			return err
		},
		"SubscriptionPolledRefresh": func(s *Server, crh *string, namespace string, options map[string]interface{}) error {
			_, err := s.SubscriptionPolledRefresh(ctx, "sub1", 0, namespace, crh, options, TServerTime{})
			return err
		},
		"SubscriptionCancel": func(s *Server, crh *string, namespace string, _ map[string]interface{}) error {
			_, err := s.SubscriptionCancel(ctx, "sub1", namespace, crh)
			return err
		},
		"GetProperties": func(s *Server, crh *string, namespace string, _ map[string]interface{}) error {
			_, err := s.GetProperties(ctx, items, TPropertyOptions{}, crh, namespace)
			return err
		},
	}
	// Not a closed server: one of the servers below could get its port.
	unreachable := &Server{Url: &url.URL{Scheme: "http", Host: "opc.invalid"}}
	unreachable.Client = &http.Client{Transport: refusingTransport{}}
	for operation, call := range calls {
		crh := "crh1"
		fault := bodyServer(t, `<Fault><faultcode>E_FAIL</faultcode></Fault>`)
		answer := bodyServer(t, `<`+operation+`Response/>`)
		for _, tc := range []struct {
			name      string
			s         *Server
			crh       *string
			namespace string
			options   map[string]interface{}
			fails     bool
		}{
			{"nil request handle", answer, nil, "", nil, true},
			{"text XML can't have", answer, &crh, "a\x00b", nil, true},
			{"option key", answer, &crh, "", map[string]interface{}{"no name": 1}, true},
			{"two equal option keys", answer, &crh, "", map[string]interface{}{"A": 1, "A ": 2}, true},
			{"no connection", unreachable, &crh, "", nil, true},
			{"no answer", bodyServer(t, `<Something/>`), &crh, "", nil, true},
			{"broken XML", bodyServer(t, `<Something>`), &crh, "", nil, true},
			{"fault", fault, &crh, "", nil, true},
			{"answer", answer, &crh, "", nil, false},
		} {
			switch operation {
			case "GetStatus", "Browse", "SubscriptionCancel", "GetProperties":
				if tc.options != nil {
					continue // they take no options map
				}
			}
			logged.Reset()
			err := call(tc.s, tc.crh, tc.namespace, tc.options)
			if (err != nil) != tc.fails {
				t.Errorf("%s, %s: unexpected error %v", operation, tc.name, err)
				continue
			}
			got := logged.String()
			if err == nil && got != "" {
				t.Errorf("%s, %s: expected nothing to be logged, got %q", operation, tc.name, got)
			}
			if err != nil && (!strings.Contains(got, err.Error()) || !strings.Contains(got, operation+":")) {
				t.Errorf("%s, %s: expected the operation and %q in the log, got %q", operation, tc.name, err, got)
			}
		}
	}

	// The invalid handles are found last, after everything else has been logged.
	s := bodyServer(t, `<SubscriptionPolledRefreshResponse><InvalidServerSubHandles>sub1</InvalidServerSubHandles></SubscriptionPolledRefreshResponse>`)
	crh := "crh1"
	logged.Reset()
	_, err := s.SubscriptionPolledRefresh(ctx, "sub1", 0, "", &crh, nil, TServerTime{})
	if got := logged.String(); err == nil || !strings.Contains(got, err.Error()) || !strings.Contains(got, "SubscriptionPolledRefresh:") {
		t.Errorf("invalid handle: expected the operation and %q in the log, got %q", err, got)
	}
}

// refusingTransport is a http.RoundTripper that never reaches a server.
type refusingTransport struct{}

func (refusingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection refused")
}

func TestNilServerAndUnknownActionAreRejected(t *testing.T) {
	var nilServer *Server
	if _, err := send(context.Background(), nilServer, "", "GetStatus"); err == nil {
		t.Error("expected an error for a nil *Server")
	}
	u, _ := url.Parse("http://example.invalid")
	if _, err := send(context.Background(), &Server{Url: u}, "", "NoSuchOperation"); err == nil {
		t.Error("expected an error for an unknown SOAPAction")
	}
}

func TestGenerateClientHandles(t *testing.T) {
	crh, handles, err := GenerateClientHandles(3)
	if err != nil {
		t.Fatal(err)
	}
	if len(crh) != 16 || len(handles) != 3 {
		t.Fatalf("expected a 16-char handle and 3 item handles, got %q %q", crh, handles)
	}
	seen := map[string]bool{}
	for i, h := range handles {
		if seen[h] {
			t.Fatalf("duplicate item handle %q in %q", h, handles)
		}
		seen[h] = true
		if !strings.HasSuffix(h, "_"+strconv.Itoa(i)) {
			t.Errorf("expected item handle %d to end with its index, got %q", i, h)
		}
	}
	other, _, _ := GenerateClientHandles(0)
	if other == crh {
		t.Fatal("expected two calls to produce different request handles")
	}
}

// TestGeneratedHandlesAreSentAndReturned checks for every operation that the handles it
// generates are the ones it sends: the caller finds the items of a response by them, and so
// needs them back. Each kind of handle is only generated if the caller supplied none.
func TestGeneratedHandlesAreSentAndReturned(t *testing.T) {
	ctx := context.Background()
	items := []TItem{{ItemName: "A", Value: TValue{Value: 1}}, {ItemName: "B", Value: TValue{Value: 2}}}

	withItems := map[string]func(s *Server, crh *string, cih *[]string) error{
		"Read": func(s *Server, crh *string, cih *[]string) error {
			_, err := s.Read(ctx, items, crh, cih, "", nil)
			return err
		},
		"Write": func(s *Server, crh *string, cih *[]string) error {
			_, err := s.Write(ctx, items, crh, cih, "", nil)
			return err
		},
		"Subscribe": func(s *Server, crh *string, cih *[]string) error {
			_, err := s.Subscribe(ctx, items, crh, cih, "", false, 0, nil)
			return err
		},
	}
	for name, call := range withItems {
		for _, tc := range []struct {
			name string
			crh  string
			cih  []string
		}{
			{"none given", "", nil},
			{"empty item handles", "", []string{}},
			{"request handle given", "mine", nil},
			{"item handles given", "", []string{"a", "b"}},
			{"both given", "mine", []string{"a", "b"}},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				s, request := requestServer(t)
				crh, cih := tc.crh, tc.cih
				if err := call(s, &crh, &cih); err != nil {
					t.Fatal(err)
				}
				if tc.crh != "" && crh != tc.crh || len(tc.cih) > 0 && !reflect.DeepEqual(cih, tc.cih) {
					t.Errorf("expected the given handles to be kept, got %q %q", crh, cih)
				}
				if crh == "" || len(cih) != 2 || cih[0] == "" || cih[1] == "" || cih[0] == cih[1] {
					t.Errorf("expected a request handle and 2 distinct item handles, got %q %q", crh, cih)
				}
				got := request(t)
				options, list := got.Children[0], got.Children[1]
				if sent := options.Attrs["ClientRequestHandle"]; sent != crh {
					t.Errorf("sent the request handle %q, but returned %q", sent, crh)
				}
				var sent []string
				for _, item := range list.Children {
					sent = append(sent, item.Attrs["ClientItemHandle"])
				}
				if !reflect.DeepEqual(sent, cih) {
					t.Errorf("sent the item handles %q, but returned %q", sent, cih)
				}
			})
		}
	}

	for name, call := range map[string]func(s *Server, crh *string) error{
		"GetStatus": func(s *Server, crh *string) error { _, err := s.GetStatus(ctx, crh, ""); return err },
		"Browse":    func(s *Server, crh *string) error { _, err := s.Browse(ctx, "", crh, "", TBrowseOptions{}); return err },
		"GetProperties": func(s *Server, crh *string) error {
			_, err := s.GetProperties(ctx, items, TPropertyOptions{}, crh, "")
			return err
		},
		"SubscriptionPolledRefresh": func(s *Server, crh *string) error {
			_, err := s.SubscriptionPolledRefresh(ctx, "sub1", 0, "", crh, nil, TServerTime{})
			return err
		},
		"SubscriptionCancel": func(s *Server, crh *string) error {
			_, err := s.SubscriptionCancel(ctx, "sub1", "", crh)
			return err
		},
	} {
		for _, given := range []string{"", "mine"} {
			t.Run(name+"/given "+strconv.Quote(given), func(t *testing.T) {
				s, request := requestServer(t)
				crh := given
				if err := call(s, &crh); err != nil {
					t.Fatal(err)
				}
				if crh == "" || given != "" && crh != given {
					t.Errorf("expected a generated or the given request handle, got %q", crh)
				}
				got := request(t)
				attrs := got.Attrs
				if name == "SubscriptionPolledRefresh" {
					attrs = got.Children[0].Attrs // it is one of the Options there
				}
				if sent := attrs["ClientRequestHandle"]; sent != crh {
					t.Errorf("sent the request handle %q, but returned %q", sent, crh)
				}
			})
		}
	}
}

func TestCalcHoldTime(t *testing.T) {
	serverTime := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	got, err := calcHoldTime(1500, TServerTime{ServerTime: serverTime})
	if err != nil {
		t.Fatal(err)
	}
	if want := serverTime.Add(1500 * time.Millisecond).Format(time.RFC3339Nano); got != want {
		t.Fatalf("expected HoldTime %s based on the server time, got %s", want, got)
	}

	before := time.Now().Add(-time.Second)
	got, err = calcHoldTime(60000, TServerTime{UseClientTime: true})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := time.Parse(time.RFC3339, got)
	if err != nil {
		t.Fatalf("HoldTime %q is not RFC3339: %v", got, err)
	}
	if parsed.Before(before.Add(60*time.Second)) || parsed.After(time.Now().Add(61*time.Second)) {
		t.Fatalf("expected HoldTime about 60s after the client time, got %s", got)
	}
}

// TestCalcHoldTimeKeepsFractionalSeconds pins down that the HoldTime isn't truncated to
// whole seconds, which would make the server hold for up to 999 ms less than asked, or
// not at all: the HoldTime is an xsd:dateTime, an absolute time the server waits for
// (p. 13, section 2.5.2; p. 62, section 3.6.1).
func TestCalcHoldTimeKeepsFractionalSeconds(t *testing.T) {
	serverTime := time.Date(2026, 9, 25, 12, 0, 0, 750_000_000, time.UTC)
	got, err := calcHoldTime(200, TServerTime{ServerTime: serverTime})
	if err != nil {
		t.Fatal(err)
	}
	if want := "2026-09-25T12:00:00.95Z"; got != want {
		t.Fatalf("expected HoldTime %s, got %s", want, got)
	}

	// The same holds for the client's clock: the HoldTime lies between the client times
	// right before and right after the call, each plus the offset. Truncated to whole
	// seconds it would lie before them.
	before := time.Now().Round(0)
	got, err = calcHoldTime(200, TServerTime{UseClientTime: true})
	after := time.Now().Round(0)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := time.Parse(time.RFC3339Nano, got)
	if err != nil {
		t.Fatalf("HoldTime %q is not an xsd:dateTime: %v", got, err)
	}
	if offset := 200 * time.Millisecond; parsed.Before(before.Add(offset)) || parsed.After(after.Add(offset)) {
		t.Fatalf("expected a HoldTime between %s and %s, got %s",
			before.Add(offset).Format(time.RFC3339Nano), after.Add(offset).Format(time.RFC3339Nano), got)
	}
}

func TestErrorMessages(t *testing.T) {
	opcErr := (&OpcResponseError{Id: "E_FAIL", Text: []string{"boom"}, Type: "t"}).Error()
	if !strings.Contains(opcErr, "E_FAIL") || !strings.Contains(opcErr, "boom") {
		t.Errorf("unexpected OpcResponseError message: %s", opcErr)
	}
	invalid := (&InvalidServerSubHandlesError{Handles: []string{"h1", "h2"}}).Error()
	if !strings.Contains(invalid, "h1") || !strings.Contains(invalid, "h2") {
		t.Errorf("unexpected InvalidServerSubHandlesError message: %s", invalid)
	}
}

// TestEmptyNamespaceDefaultsToNs0 pins down the documented default namespace prefix.
func TestEmptyNamespaceDefaultsToNs0(t *testing.T) {
	var body string
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		_, _ = w.Write([]byte(soapEnvelope("")))
	})
	defer ts.Close()

	callEveryMethod(s, func(operation string) {
		if !strings.Contains(body, "</ns0:"+operation+">") {
			t.Errorf("%s: expected the ns0 prefix by default, got: %s", operation, body)
		}
	})
}

// TestResponseToAnotherQuestionIsAnError checks that a well-formed document which holds
// neither the response element of the called operation nor a SOAP fault fails the call:
// an operation yields one of the two (p. 21, section 2.6).
func TestResponseToAnotherQuestionIsAnError(t *testing.T) {
	ctx := context.Background()
	items := []TItem{{ItemName: "A", Value: TValue{Value: 1}}}
	// Each call reports whether it returned a zero result.
	calls := map[string]func(s *Server) (bool, error){
		"GetStatus": func(s *Server) (bool, error) {
			crh := ""
			r, err := s.GetStatus(ctx, &crh, "")
			return reflect.DeepEqual(r, TGetStatus{}), err
		},
		"Read": func(s *Server) (bool, error) {
			crh, cih := "", []string(nil)
			r, err := s.Read(ctx, items, &crh, &cih, "", nil)
			return reflect.DeepEqual(r, TRead{}), err
		},
		"Write": func(s *Server) (bool, error) {
			crh, cih := "", []string(nil)
			r, err := s.Write(ctx, items, &crh, &cih, "", nil)
			return reflect.DeepEqual(r, TWrite{}), err
		},
		"Subscribe": func(s *Server) (bool, error) {
			crh, cih := "", []string(nil)
			r, err := s.Subscribe(ctx, items, &crh, &cih, "", true, 1000, nil)
			return reflect.DeepEqual(r, TSubscribe{}), err
		},
		"SubscriptionPolledRefresh": func(s *Server) (bool, error) {
			crh := ""
			r, err := s.SubscriptionPolledRefresh(ctx, "sub1", 0, "", &crh, nil, TServerTime{UseClientTime: true})
			return reflect.DeepEqual(r, TSubscriptionPolledRefresh{}), err
		},
		"SubscriptionCancel": func(s *Server) (bool, error) {
			crh := ""
			ok, err := s.SubscriptionCancel(ctx, "sub1", "", &crh)
			return !ok, err
		},
		"Browse": func(s *Server) (bool, error) {
			crh := ""
			r, err := s.Browse(ctx, "", &crh, "", TBrowseOptions{})
			return reflect.DeepEqual(r, TBrowse{}), err
		},
		"GetProperties": func(s *Server) (bool, error) {
			crh := ""
			r, err := s.GetProperties(ctx, items, TPropertyOptions{}, &crh, "")
			return reflect.DeepEqual(r, TGetProperties{}), err
		},
	}
	if len(calls) != len(soapActions) {
		t.Fatalf("expected all %d operations to be covered, got %d", len(soapActions), len(calls))
	}
	const loginPage = `<html><body><h1>Login</h1></body></html>`
	otherResponse := func(operation string) string {
		if operation == "Read" {
			return "WriteResponse"
		}
		return "ReadResponse"
	}

	for operation, call := range calls {
		other := otherResponse(operation)
		for _, tc := range []struct {
			name, document, found string
			status                int
		}{
			{"HTML page", loginPage, "<html>", http.StatusOK},
			{"HTML page with HTTP 500", loginPage, "<html>", http.StatusInternalServerError},
			{"empty Body", soapEnvelope(""), "empty SOAP Body", http.StatusOK},
			{"response of another operation", soapEnvelope(`<` + other + `/>`), "<" + other + ">", http.StatusOK},
			{"unrelated element", soapEnvelope(`<Something/>`), "<Something>", http.StatusOK},
			{"response element too deep", soapEnvelope(`<Something><` + operation + `Response/></Something>`), "<Something>", http.StatusOK},
		} {
			t.Run(operation+"/"+tc.name, func(t *testing.T) {
				s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.document))
				})
				defer ts.Close()
				zero, err := call(s)
				if err == nil {
					t.Fatal("expected an error")
				}
				if !zero {
					t.Error("expected a zero result")
				}
				wanted := []string{operation + "Response", tc.found}
				if tc.status != http.StatusOK {
					wanted = append(wanted, "500")
				}
				for _, part := range wanted {
					if !strings.Contains(err.Error(), part) {
						t.Errorf("expected %q in the error, got: %v", part, err)
					}
				}
			})
		}

		// A server with sloppy namespaces is still understood.
		for name, document := range map[string]string{
			"foreign namespace": soapEnvelope(`<odd-1:` + operation + `Response xmlns:odd-1="http://example.invalid/other"/>`),
			"undeclared prefix": soapEnvelope(`<x:` + operation + `Response/>`),
			"no SOAP namespace": `<Envelope><Body><` + operation + `Response/></Body></Envelope>`,
			"further elements":  soapEnvelope(`<multiRef/><` + operation + `Response/>`),
		} {
			t.Run(operation+"/"+name, func(t *testing.T) {
				s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
					_, _ = w.Write([]byte(document))
				})
				defer ts.Close()
				if _, err := call(s); err != nil {
					t.Errorf("expected no error, got: %v", err)
				}
			})
		}
	}
}

// TestFaultWithoutFaultCodeIsAFault checks that a SOAP fault is recognized by its element,
// not by its faultcode: a failed operation must not look like a success (p. 21, section
// 2.6).
func TestFaultWithoutFaultCodeIsAFault(t *testing.T) {
	for name, tc := range map[string]struct {
		fault string
		want  SoapFaultError
	}{
		"missing faultcode": {`<SOAP-ENV:Fault><faultstring>server failed</faultstring><detail>disk full</detail></SOAP-ENV:Fault>`,
			SoapFaultError{FaultString: "server failed", Detail: "disk full"}},
		"empty faultcode": {`<x:Fault xmlns:x="http://schemas.xmlsoap.org/soap/envelope/"><faultcode/><faultstring>server failed</faultstring></x:Fault>`,
			SoapFaultError{FaultString: "server failed"}},
		"empty fault": {`<Fault/>`, SoapFaultError{}},
	} {
		t.Run(name, func(t *testing.T) {
			s := bodyServer(t, tc.fault)
			crh := ""
			response, err := s.GetStatus(context.Background(), &crh, "")
			var faultErr *SoapFaultError
			if !errors.As(err, &faultErr) {
				t.Fatalf("GetStatus: expected a *SoapFaultError, got: %v", err)
			}
			if *faultErr != tc.want {
				t.Errorf("expected %+v, got %+v", tc.want, *faultErr)
			}
			if response.Fault.FaultString != tc.want.FaultString {
				t.Errorf("expected the fault in the response as well, got %+v", response.Fault)
			}
			ok, err := s.SubscriptionCancel(context.Background(), "sub1", "", &crh)
			if ok || !errors.As(err, &faultErr) {
				t.Errorf("SubscriptionCancel: expected false and a *SoapFaultError, got %t and %v", ok, err)
			}
		})
	}
}

// TestFaultAfterAnotherElementIsAFault checks that a SOAP fault is found wherever it
// stands in the Body, not only as its first element.
func TestFaultAfterAnotherElementIsAFault(t *testing.T) {
	const fault = `<Fault><faultcode>E_FAIL</faultcode><faultstring>server failed</faultstring></Fault>`
	for name, body := range map[string]string{
		"after the response element": `<GetStatusResponse/>` + fault,
		"after a multiRef":           `<multiRef/>` + fault,
	} {
		t.Run(name, func(t *testing.T) {
			s := bodyServer(t, body)
			crh := ""
			_, err := s.GetStatus(context.Background(), &crh, "")
			var faultErr *SoapFaultError
			if !errors.As(err, &faultErr) {
				t.Fatalf("expected a *SoapFaultError, got: %v", err)
			}
			if faultErr.FaultCode != "E_FAIL" {
				t.Errorf("unexpected fault: %+v", faultErr)
			}
		})
	}
}

// TestFaultWithoutContentSaysSo checks the text of a fault that has neither faultcode nor
// faultstring nor detail, such as a SOAP 1.2 fault, and that any other fault reads as
// before.
func TestFaultWithoutContentSaysSo(t *testing.T) {
	const empty = "the server returned a SOAP fault without faultcode and faultstring"
	for name, tc := range map[string]struct{ fault, want string }{
		"empty element": {`<Fault/>`, empty},
		"SOAP 1.2": {`<Fault><Code><Value>Sender</Value></Code><Reason><Text>server failed</Text></Reason></Fault>`,
			empty},
		"only faultcode":   {`<Fault><faultcode>E_FAIL</faultcode></Fault>`, "Faultcode: E_FAIL, Faultstring: , Detail: "},
		"only faultstring": {`<Fault><faultstring>server failed</faultstring></Fault>`, "Faultcode: , Faultstring: server failed, Detail: "},
		"only detail":      {`<Fault><detail>disk full</detail></Fault>`, "Faultcode: , Faultstring: , Detail: disk full"},
	} {
		t.Run(name, func(t *testing.T) {
			s := bodyServer(t, tc.fault)
			crh := ""
			_, err := s.GetStatus(context.Background(), &crh, "")
			var faultErr *SoapFaultError
			if !errors.As(err, &faultErr) {
				t.Fatalf("expected a *SoapFaultError, got: %v", err)
			}
			if got := faultErr.Error(); got != tc.want {
				t.Errorf("expected %q, got %q", tc.want, got)
			}
		})
	}
}

// TestUndecodableValueNamesItsItem checks that the error for a response with one broken
// item says which item it is, and still wraps the cause. The response stays discarded.
func TestUndecodableValueNamesItsItem(t *testing.T) {
	const names = `ItemName="Plant/Second" ClientItemHandle="h1"`
	for name, tc := range map[string]struct{ attrs, value, item, cause string }{
		"empty value": {names, `<Value xsi:type="xsd:double"/>`, `item "Plant/Second"`, "gopcxmlda: empty double value"},
		"unknown type": {names, `<Value xsi:type="xsd:gYear">2026</Value>`, `item "Plant/Second"`,
			"unknown type: gYear"},
		"invalid dateTime": {names, `<Value xsi:type="xsd:dateTime">yesterday</Value>`, `item "Plant/Second"`,
			`"yesterday" is not a valid xsd:dateTime`},
		"with ItemPath": {names + ` ItemPath="Line1/"`, `<Value xsi:type="xsd:int"/>`,
			`item "Plant/Second" (ItemPath "Line1/")`, "empty int value"},
		"handle only": {`ClientItemHandle="h1"`, `<Value xsi:type="xsd:int"/>`, `item with ClientItemHandle "h1"`,
			"empty int value"},
		"neither": {``, `<Value xsi:type="xsd:int"/>`, "item with neither ItemName nor ClientItemHandle",
			"empty int value"},
		"broken attribute before the name": {`Timestamp="never" ` + names, ``, `item "Plant/Second"`,
			`"never" is not a valid xsd:dateTime`},
	} {
		t.Run(name, func(t *testing.T) {
			s := bodyServer(t, `<ReadResponse xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><RItemList>`+
				`<Items ItemName="Plant/First" ClientItemHandle="h0"><Value xsi:type="xsd:int">1</Value></Items>`+
				`<Items `+tc.attrs+`>`+tc.value+`</Items>`+
				`<Items ItemName="Plant/Third" ClientItemHandle="h2"><Value xsi:type="xsd:int">3</Value></Items>`+
				`</RItemList></ReadResponse>`)
			crh, cih := "", []string(nil)
			read, err := s.Read(context.Background(), []TItem{{ItemName: "a"}, {ItemName: "b"}, {ItemName: "c"}},
				&crh, &cih, "", nil)
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, part := range []string{tc.item + ": ", tc.cause} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("expected %q in the error: %v", part, err)
				}
			}
			for _, other := range []string{"Plant/First", "Plant/Third"} {
				if strings.Contains(err.Error(), other) {
					t.Errorf("expected only the broken item to be named: %v", err)
				}
			}
			if !reflect.DeepEqual(read, TRead{}) {
				t.Errorf("expected a zero result, got %+v", read)
			}
		})
	}

	t.Run("cause stays matchable", func(t *testing.T) {
		s := bodyServer(t, `<ReadResponse xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><RItemList>`+
			`<Items ItemName="Plant/Power"><Value xsi:type="xsd:short">40000</Value></Items></RItemList></ReadResponse>`)
		crh, cih := "", []string(nil)
		_, err := s.Read(context.Background(), []TItem{{ItemName: "Plant/Power"}}, &crh, &cih, "", nil)
		var numErr *strconv.NumError
		if !errors.As(err, &numErr) || !errors.Is(err, strconv.ErrRange) {
			t.Errorf("expected a range error from strconv to be wrapped, got: %v", err)
		}
	})
}
