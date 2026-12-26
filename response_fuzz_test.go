package gopcxmlda

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// responseCall calls one operation. The handles are given, so that nothing but the response
// decides about the result.
type responseCall struct {
	name string
	call func(ctx context.Context, s *Server, crh *string, cih *[]string) (interface{}, error)
}

var responseCalls = func() []responseCall {
	items := []TItem{{ItemName: "Plant/A", Value: TValue{Value: 1}}}
	return []responseCall{
		{"GetStatus", func(ctx context.Context, s *Server, crh *string, _ *[]string) (interface{}, error) {
			return s.GetStatus(ctx, crh, "")
		}},
		{"Read", func(ctx context.Context, s *Server, crh *string, cih *[]string) (interface{}, error) {
			return s.Read(ctx, items, crh, cih, "", nil)
		}},
		{"Write", func(ctx context.Context, s *Server, crh *string, cih *[]string) (interface{}, error) {
			return s.Write(ctx, items, crh, cih, "", nil)
		}},
		{"Browse", func(ctx context.Context, s *Server, crh *string, _ *[]string) (interface{}, error) {
			return s.Browse(ctx, "", crh, "", TBrowseOptions{})
		}},
		{"GetProperties", func(ctx context.Context, s *Server, crh *string, _ *[]string) (interface{}, error) {
			return s.GetProperties(ctx, items, TPropertyOptions{}, crh, "")
		}},
		{"Subscribe", func(ctx context.Context, s *Server, crh *string, cih *[]string) (interface{}, error) {
			return s.Subscribe(ctx, items, crh, cih, "", true, 0, nil)
		}},
		{"SubscriptionPolledRefresh", func(ctx context.Context, s *Server, crh *string, _ *[]string) (interface{}, error) {
			return s.SubscriptionPolledRefresh(ctx, "sub1", 0, "", crh, nil, TServerTime{})
		}},
		{"SubscriptionCancel", func(ctx context.Context, s *Server, crh *string, _ *[]string) (interface{}, error) {
			return s.SubscriptionCancel(ctx, "sub1", "", crh)
		}},
	}
}()

// fuzzedStatuses are HTTP statuses of responses that have a body and are no redirect. The
// body of a redirect is never returned, see TestRedirectIsAnErrorAndNotFollowed.
var fuzzedStatuses = []int{http.StatusOK, http.StatusInternalServerError, http.StatusAccepted, http.StatusBadRequest,
	http.StatusUnauthorized, http.StatusNotFound, http.StatusUnsupportedMediaType, http.StatusServiceUnavailable}

// fixtureOperations are the operations of the fixtures by the start of their file name.
var fixtureOperations = map[string]string{
	"getstatus": "GetStatus", "read": "Read", "write": "Write", "browse": "Browse", "getproperties": "GetProperties",
	"subscribe": "Subscribe", "polledrefresh": "SubscriptionPolledRefresh", "cancel": "SubscriptionCancel",
}

// checkUTF8 reports every string within v that is not valid UTF-8.
func checkUTF8(t *testing.T, v reflect.Value, path string) {
	t.Helper()
	switch v.Kind() {
	case reflect.String:
		if !utf8.ValidString(v.String()) {
			t.Errorf("%s: %q is not valid UTF-8", path, v.String())
		}
	case reflect.Interface, reflect.Ptr:
		if !v.IsNil() {
			checkUTF8(t, v.Elem(), path)
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		for i := 0; i < v.Len(); i++ {
			checkUTF8(t, v.Index(i), fmt.Sprintf("%s[%d]", path, i))
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			return
		}
		for i := 0; i < v.NumField(); i++ {
			checkUTF8(t, v.Field(i), path+"."+v.Type().Field(i).Name)
		}
	}
}

// sameResult is reflect.DeepEqual, except that a NaN equals itself.
func sameResult(a, b interface{}) bool {
	return reflect.DeepEqual(a, b) || fmt.Sprintf("%#v", a) == fmt.Sprintf("%#v", b)
}

// failedCode says whether resultID is an error code by the README's section "Errors": the
// part after a prefix doesn't start with S_, whatever whitespace surrounds the whole.
func failedCode(resultID string) bool {
	local := strings.Trim(resultID, " \t\r\n")
	if i := strings.Index(local, ":"); i >= 0 {
		local = local[i+1:]
	}
	return resultID != "" && !strings.HasPrefix(local, "S_")
}

// checkOutcome checks that what an operation returned for a response with the given HTTP
// status doesn't contradict itself. usable says whether the same body is returned without an
// error if the status is 200.
func checkOutcome(t *testing.T, status int, result interface{}, err error, usable func() bool) {
	t.Helper()
	var opcErr *OpcResponseError
	var fault *SoapFaultError
	var invalid *InvalidServerSubHandlesError
	isOpc, isFault, isInvalid := errors.As(err, &opcErr), errors.As(err, &fault), errors.As(err, &invalid)

	// SOAP 1.1 (section 6.2) answers a request with 200 or, for a fault, with 500. send
	// makes every other status than 200 an error.
	if status != http.StatusOK && err == nil {
		t.Errorf("expected an error for HTTP status %d", status)
	}

	response, ok := result.(soapResponse)
	if !ok {
		// SubscriptionCancel returns whether it succeeded, and has no items (its doc comment).
		if result != (err == nil) {
			t.Errorf("expected success only without an error, got %v, %v", result, err)
		}
		if isOpc && len(opcErr.Items) != 0 {
			t.Errorf("expected no items, got %+v", opcErr.Items)
		}
		return
	}

	// README, "Errors", and the fail-fast comment in doRequest: nothing is returned of a
	// response that can't be decoded or doesn't answer the request. A response that can be
	// used is returned along with the error for its HTTP status, too.
	if err != nil && !isOpc && !isFault && !isInvalid && !reflect.ValueOf(result).IsZero() &&
		(status == http.StatusOK || !usable()) {
		t.Errorf("expected the zero value along with %v, got %+v", err, result)
	}

	// README, "Errors", and OpcResponseError: it is returned if and only if the response has
	// an error code, as the ResultID of an item or property or in an <Errors> element.
	var items []ItemResult
	if r, ok := result.(interface{ ItemResults() []ItemResult }); ok {
		items = r.ItemResults()
	}
	hasCode := false
	for _, item := range items {
		if item.Failed() != failedCode(item.ResultID) {
			t.Errorf("Failed() is %v for the ResultID %q", item.Failed(), item.ResultID)
		}
		hasCode = hasCode || item.Failed()
	}
	for _, entry := range response.responseErrors().Entries {
		hasCode = hasCode || failedCode(entry.ID)
	}
	if hasCode != isOpc {
		t.Errorf("response has an error code: %v, but the error is %v", hasCode, err)
	}
	if isOpc {
		// OpcResponseError.Items: every item that carries a ResultID, as in ItemResults.
		if !reflect.DeepEqual(opcErr.Items, items) {
			t.Errorf("expected the items %+v in the error, got %+v", items, opcErr.Items)
		}
		if !failedCode(opcErr.Id) {
			t.Errorf("expected Id to be an error code, got %q", opcErr.Id)
		}
	}

	// InvalidServerSubHandlesError: returned when the server reports such handles.
	if refresh, ok := result.(TSubscriptionPolledRefresh); ok {
		if handles := refresh.Response.InvalidServerSubHandles; isInvalid != (len(handles) > 0) ||
			isInvalid && !reflect.DeepEqual(invalid.Handles, handles) {
			t.Errorf("expected an error for the invalid handles %q, got %v", handles, err)
		}
	}

	// README, "Encoding of responses": only UTF-8 is read, nothing is converted.
	checkUTF8(t, reflect.ValueOf(result), "result")
}

// FuzzResponse ensures that no response, whatever its body and HTTP status, makes an
// operation panic, hang or return something that contradicts itself, see checkOutcome. The
// seeds are all fixtures and the smallest responses of every operation.
func FuzzResponse(f *testing.F) {
	discardLog(f)

	operations := map[string]byte{}
	for i, operation := range responseCalls {
		operations[operation.name] = byte(i)
	}
	fixtures, err := filepath.Glob(filepath.Join("testdata", "responses", "*", "*.xml"))
	if err != nil || len(fixtures) == 0 {
		f.Fatalf("no fixtures: %v", err)
	}
	for _, fixture := range fixtures {
		start, _, _ := strings.Cut(strings.TrimSuffix(filepath.Base(fixture), ".xml"), "_")
		operation, ok := operations[fixtureOperations[start]]
		if !ok {
			f.Fatalf("%s: unknown operation", fixture)
		}
		body, err := os.ReadFile(fixture)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(body, byte(0), operation)
		f.Add(body, byte(1), operation)
	}
	for name, operation := range operations {
		f.Add([]byte(soapEnvelope(`<`+name+`Response/>`)), byte(0), operation)
		f.Add([]byte(soapEnvelope(`<`+name+`Response/>`)), byte(2), operation)
		f.Add([]byte(soapEnvelope(`<`+name+`Response><Errors ID="E_FAIL"><Text>Failed</Text></Errors></`+name+`Response>`)), byte(0), operation)
	}
	for i, body := range []string{
		soapEnvelope(`<SOAP-ENV:Fault><faultcode>E_FAIL</faultcode><faultstring>Failed</faultstring></SOAP-ENV:Fault>`),
		``,
		`<html><head><title>Login</title></head><body><p>Please log in</p></body></html>`,
	} {
		f.Add([]byte(body), byte(0), byte(i))
		f.Add([]byte(body), byte(1+i), byte(7-i))
	}
	for _, content := range []string{
		// Success codes only, a NaN and an array.
		`<RItemList><Items ResultID="S_CLAMP"><Value xsi:type="xsd:double">NaN</Value></Items>` +
			`<Items><Value xsi:type="ns1:ArrayOfAnyType"><a xsi:type="xsd:string">x</a><a xsi:nil="true"/></Value></Items></RItemList>` +
			`<Errors ID="ns1:S_CLAMP"><Text>Clamped</Text></Errors>`,
		// An error code is everything that doesn't start with S_.
		`<RItemList><Items ResultID=" ns1:SUSPENDED "/></RItemList>`,
		// One item can't be decoded.
		`<RItemList><Items ItemName="Plant/A"><Value xsi:type="xsd:int">1</Value></Items>` +
			`<Items ItemName="Plant/B" ResultID="E_FAIL"><Value xsi:type="xsd:int">x</Value></Items></RItemList>`,
		// Arrays nested as deep as allowed, and one level deeper.
		`<RItemList><Items>` + nestedArrays(maxValueDepth, "") + `</Items></RItemList>`,
		`<RItemList><Items>` + nestedArrays(maxValueDepth+1, "") + `</Items></RItemList>`,
	} {
		f.Add([]byte(soapEnvelope(`<ReadResponse `+valueNamespaces+`>`+content+`</ReadResponse>`)), byte(0), operations["Read"])
	}

	var body []byte
	var status int
	s, ts := newTestServer(f, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", DefaultContentType)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
	f.Cleanup(ts.Close)
	s.Timeout = time.Minute

	f.Fuzz(func(t *testing.T, response []byte, statusSelector, operationSelector byte) {
		operation := responseCalls[int(operationSelector)%len(responseCalls)]
		call := func(withStatus int) (interface{}, error) {
			body, status = response, withStatus
			type outcome struct {
				result interface{}
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				crh := "crh1"
				result, err := operation.call(context.Background(), s, &crh, &[]string{"h0"})
				done <- outcome{result, err}
			}()
			select {
			case o := <-done:
				return o.result, o.err
			case <-time.After(10 * time.Second):
				t.Fatalf("%s has not returned after 10 s", operation.name)
				return nil, nil
			}
		}

		sent := fuzzedStatuses[int(statusSelector)%len(fuzzedStatuses)]
		result, err := call(sent)
		checkOutcome(t, sent, result, err, func() bool {
			sameBody, err := call(http.StatusOK)
			return err == nil && sameResult(result, sameBody)
		})
		// The same response has the same outcome.
		again, errAgain := call(sent)
		if !sameResult(result, again) || fmt.Sprint(err) != fmt.Sprint(errAgain) {
			t.Errorf("%s returned %+v, %v for the same response at first, then %+v, %v", operation.name, result, err, again, errAgain)
		}
	})
}
