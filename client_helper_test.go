package gopcxmlda

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

func newTestServer(t testing.TB, handler http.HandlerFunc) (*Server, *httptest.Server) {
	t.Helper()
	ts := httptest.NewServer(handler)
	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Url: u}, ts
}

func soapEnvelope(body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<SOAP-ENV:Envelope xmlns:SOAP-ENV="http://schemas.xmlsoap.org/soap/envelope/">` +
		`<SOAP-ENV:Body>` + body + `</SOAP-ENV:Body>` +
		`</SOAP-ENV:Envelope>`
}

func TestSendDefaultsTimeoutAndReusesClient(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", DefaultContentType)
		_, _ = w.Write([]byte(soapEnvelope(`<GetStatusResponse></GetStatusResponse>`)))
	})
	defer ts.Close()

	if s.Timeout != 0 {
		t.Fatalf("expected zero Timeout before first request, got %v", s.Timeout)
	}

	crh := ""
	if _, err := s.GetStatus(context.Background(), &crh, ""); err != nil {
		t.Fatal(err)
	}
	if s.Timeout != DefaultTimeout {
		t.Fatalf("expected Timeout to default to %v (not 10ns), got %v", DefaultTimeout, s.Timeout)
	}
	if s.Client == nil {
		t.Fatal("expected Client to be initialized after the first request")
	}
	firstClient := s.Client

	crh2 := ""
	if _, err := s.GetStatus(context.Background(), &crh2, ""); err != nil {
		t.Fatal(err)
	}
	if s.Client != firstClient {
		t.Fatal("expected the same *http.Client to be reused across requests")
	}
}

// TestSuppliedClientIsUsed checks that a Client the caller sets is the one that sends the
// requests, and that its Timeout replaces Server.Timeout, as the README says for a Client
// with a Transport of its own.
func TestSuppliedClientIsUsed(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(soapEnvelope(`<GetStatusResponse/>`)))
	})
	defer ts.Close()
	transport := &countingTransport{}
	client := &http.Client{Transport: transport, Timeout: time.Minute}
	s.Client, s.Timeout = client, time.Nanosecond

	crh := ""
	if _, err := s.GetStatus(context.Background(), &crh, ""); err != nil {
		t.Fatal(err)
	}
	if transport.requests != 1 {
		t.Errorf("expected the supplied Client to send the request, it sent %d", transport.requests)
	}
	// net/http leaves it to its caller to close the body, or the connection is lost.
	if transport.closed != 1 {
		t.Errorf("expected the response body to be closed once, got %d", transport.closed)
	}
	if s.Client != client || client.Timeout != time.Minute {
		t.Errorf("expected the supplied Client to be left alone, got %+v", s.Client)
	}
}

// countingTransport is a http.RoundTripper that counts the requests it sends and the
// response bodies that are closed.
type countingTransport struct{ requests, closed int }

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.requests++
	response, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		response.Body = &countingBody{response.Body, &c.closed}
	}
	return response, err
}

type countingBody struct {
	io.ReadCloser
	closed *int
}

func (b *countingBody) Close() error {
	*b.closed++
	return b.ReadCloser.Close()
}

// TestCreatedClientTakesTheServerTimeout checks the Timeout of the Client that the first
// request creates: Server.Timeout, or the 10 seconds the README names as default. That a
// negative Timeout counts as none is a pin, nothing documents it.
func TestCreatedClientTakesTheServerTimeout(t *testing.T) {
	for _, tc := range []struct{ timeout, want time.Duration }{
		{0, 10 * time.Second}, {-time.Second, 10 * time.Second}, {time.Minute, time.Minute},
	} {
		s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(soapEnvelope(`<GetStatusResponse/>`)))
		})
		s.Timeout = tc.timeout
		crh := ""
		_, err := s.GetStatus(context.Background(), &crh, "")
		ts.Close()
		if err != nil {
			t.Fatalf("Timeout %v: %v", tc.timeout, err)
		}
		if s.Client == nil || s.Client.Timeout != tc.want {
			t.Errorf("Timeout %v: expected a Client with the Timeout %v, got %+v", tc.timeout, tc.want, s.Client)
		}
	}
}

func TestSendRejectsNilURL(t *testing.T) {
	s := &Server{}
	if _, err := send(context.Background(), s, "", "GetStatus"); err == nil {
		t.Fatal("expected an error for a Server with a nil Url")
	}
}

func TestSubscriptionCancelReturnsFalseOnFault(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", DefaultContentType)
		_, _ = w.Write([]byte(soapEnvelope(
			`<SOAP-ENV:Fault><faultcode>Client</faultcode><faultstring>bad request</faultstring></SOAP-ENV:Fault>`,
		)))
	})
	defer ts.Close()

	crh := ""
	ok, err := s.SubscriptionCancel(context.Background(), "sub123", "", &crh)
	if err == nil {
		t.Fatal("expected an error when the server returns a SOAP fault")
	}
	if ok {
		t.Fatal("expected SubscriptionCancel to report failure when the server returns a SOAP fault")
	}
}

// TestConcurrentGetStatusIsRaceFree pins down that a single *Server can be used from
// multiple goroutines concurrently without racing on the lazy Client/Timeout
// initialization in send(). Run with -race to verify.
func TestConcurrentGetStatusIsRaceFree(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", DefaultContentType)
		_, _ = w.Write([]byte(soapEnvelope(`<GetStatusResponse></GetStatusResponse>`)))
	})
	defer ts.Close()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			crh := ""
			if _, err := s.GetStatus(context.Background(), &crh, ""); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

// TestSoapFaultIsErrorsAsDetectable pins down that a SOAP fault surfaces as a
// *SoapFaultError that callers can extract with errors.As, instead of only a
// formatted string.
func TestSoapFaultIsErrorsAsDetectable(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", DefaultContentType)
		_, _ = w.Write([]byte(soapEnvelope(
			`<SOAP-ENV:Fault><faultcode>Client</faultcode><faultstring>bad request</faultstring></SOAP-ENV:Fault>`,
		)))
	})
	defer ts.Close()

	crh := ""
	_, err := s.GetStatus(context.Background(), &crh, "")
	var faultErr *SoapFaultError
	if !errors.As(err, &faultErr) {
		t.Fatalf("expected errors.As to find a *SoapFaultError in: %v", err)
	}
	if faultErr.FaultCode != "Client" || faultErr.FaultString != "bad request" {
		t.Fatalf("unexpected fault contents: %+v", faultErr)
	}
}

// TestNilClientRequestHandleReturnsErrorNotPanic pins down that passing a nil
// ClientRequestHandle pointer returns a clear error instead of panicking on the
// dereference.
func TestNilClientRequestHandleReturnsErrorNotPanic(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("server should not be contacted when ClientRequestHandle is nil")
	})
	defer ts.Close()

	if _, err := s.GetStatus(context.Background(), nil, ""); err == nil {
		t.Fatal("expected an error for a nil ClientRequestHandle, got none")
	}
}

func TestSubscriptionCancelReturnsTrueOnSuccess(t *testing.T) {
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", DefaultContentType)
		_, _ = w.Write([]byte(soapEnvelope(`<SubscriptionCancelResponse ClientRequestHandle="abc"></SubscriptionCancelResponse>`)))
	})
	defer ts.Close()

	crh := ""
	ok, err := s.SubscriptionCancel(context.Background(), "sub123", "", &crh)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("expected SubscriptionCancel to report success")
	}
}

// TestSoapFaultCodeAndStringAreTrimmed replays the fault example of the specification
// (p. 21, section 2.6, with the missing quotes added), whose faultcode and faultstring
// stand on lines of their own. The surrounding whitespace is not part of either.
func TestSoapFaultCodeAndStringAreTrimmed(t *testing.T) {
	const example = `<soap:Envelope
  xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
  xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
  xmlns:xsd="http://www.w3.org/2001/XMLSchema"
>
  <soap:Body>
    <soap:Fault>
      <faultcode xmlns:q0="http://opcfoundation.org/webservices/XMLDA/1.0/">
        q0:E_SERVERSTATE
      </faultcode>
      <faultstring>
        The operation could not complete due to an abnormal server state.
      </faultstring>
      <detail />
    </soap:Fault>
  </soap:Body>
</soap:Envelope>`
	const code, text = "q0:E_SERVERSTATE", "The operation could not complete due to an abnormal server state."

	for _, status := range []int{http.StatusOK, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", DefaultContentType)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(example))
			})
			defer ts.Close()

			crh := ""
			response, err := s.GetStatus(context.Background(), &crh, "")
			var faultErr *SoapFaultError
			if !errors.As(err, &faultErr) {
				t.Fatalf("expected errors.As to find a *SoapFaultError in: %v", err)
			}
			if faultErr.FaultCode != code || faultErr.FaultString != text {
				t.Errorf("unexpected fault error contents: %q, %q", faultErr.FaultCode, faultErr.FaultString)
			}
			if response.Fault.FaultCode != code || response.Fault.FaultString != text {
				t.Errorf("unexpected fault in the response: %q, %q", response.Fault.FaultCode, response.Fault.FaultString)
			}
			if !SameResultID(faultErr.FaultCode, "E_SERVERSTATE") {
				t.Errorf("expected %q to match E_SERVERSTATE", faultErr.FaultCode)
			}
		})
	}
}

// TestWhitespaceOnlyFaultCodeIsAFault pins down that a fault whose faultcode is nothing
// but whitespace is still reported: a failed operation must not look like a success
// (p. 21, section 2.6).
func TestWhitespaceOnlyFaultCodeIsAFault(t *testing.T) {
	const code = "\n  "
	s := bodyServer(t, "<SOAP-ENV:Fault><faultcode>"+code+"</faultcode><faultstring> server failed </faultstring></SOAP-ENV:Fault>")
	crh := ""
	_, err := s.GetStatus(context.Background(), &crh, "")
	var faultErr *SoapFaultError
	if !errors.As(err, &faultErr) {
		t.Fatalf("GetStatus: expected a *SoapFaultError, got: %v", err)
	}
	if faultErr.FaultCode != code || faultErr.FaultString != "server failed" {
		t.Errorf("unexpected fault error contents: %q, %q", faultErr.FaultCode, faultErr.FaultString)
	}

	ok, err := s.SubscriptionCancel(context.Background(), "handle-1", "", &crh)
	if ok || !errors.As(err, &faultErr) {
		t.Fatalf("SubscriptionCancel: expected false and a *SoapFaultError, got %t and %v", ok, err)
	}
}
