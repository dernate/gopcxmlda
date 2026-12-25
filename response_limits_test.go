package gopcxmlda

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

// callRead reads one invented item from s.
func callRead(s *Server) (TRead, error) {
	crh, cih := "", []string(nil)
	return s.Read(context.Background(), []TItem{{ItemName: "Demo/Tank1/Level"}}, &crh, &cih, "ns1", nil)
}

// callWrite writes one invented item to s.
func callWrite(s *Server) (TWrite, error) {
	crh, cih := "", []string(nil)
	items := []TItem{{ItemName: "Demo/Tank1/Setpoint", Value: TValue{Value: 42}}}
	return s.Write(context.Background(), items, &crh, &cih, "ns1", nil)
}

const (
	readBody  = `<ReadResponse><RItemList><Items ItemName="Demo/Tank1/Level"/></RItemList></ReadResponse>`
	writeBody = `<WriteResponse><RItemList><Items ItemName="Demo/Tank1/Setpoint"/></RItemList></WriteResponse>`
)

// redirectTarget starts a server that answers every request with a well-formed Read and
// Write response, and counts the requests it receives.
func redirectTarget(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(soapEnvelope(readBody + writeBody)))
	}))
	t.Cleanup(target.Close)
	return target, &requests
}

// redirectingServer returns a Server that answers every request with status, the given
// Location (none if empty) and a body that is itself a well-formed response.
func redirectingServer(t *testing.T, status int, location string) *Server {
	t.Helper()
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if location != "" {
			w.Header().Set("Location", location)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(soapEnvelope(readBody + writeBody)))
	})
	t.Cleanup(ts.Close)
	return s
}

// TestRedirectIsAnErrorAndNotFollowed pins down that a response can't choose where a
// request goes: the address a redirect names is never contacted, the error says where
// it points, and the redirect's own body isn't returned as a result.
func TestRedirectIsAnErrorAndNotFollowed(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			target, requests := redirectTarget(t)
			location := target.URL + "/xmlda"
			s := redirectingServer(t, status, location)

			check := func(operation string, err error, zero bool) {
				t.Helper()
				if err == nil {
					t.Fatalf("%s: expected an error for a redirect", operation)
				}
				for _, want := range []string{fmt.Sprint(status), "redirect", "not followed", fmt.Sprintf("%q", location), "Server.Url"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("%s: expected the error to contain %q, got: %v", operation, want, err)
					}
				}
				if !zero {
					t.Errorf("%s: expected a zero result", operation)
				}
			}
			written, err := callWrite(s)
			check("Write", err, reflect.DeepEqual(written, TWrite{}))
			read, err := callRead(s)
			check("Read", err, reflect.DeepEqual(read, TRead{}))

			if n := requests.Load(); n != 0 {
				t.Errorf("expected no request at the redirect target, got %d", n)
			}
		})
	}
}

// TestRedirectLocationForms covers a Location that isn't an absolute URL. It is
// server-controlled text, so the error quotes it as it was sent.
func TestRedirectLocationForms(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			_, err := callWrite(redirectingServer(t, status, "/other/xmlda"))
			if err == nil || !strings.Contains(err.Error(), `redirect to "/other/xmlda"`) {
				t.Errorf("expected an error naming the relative target, got: %v", err)
			}
			_, err = callWrite(redirectingServer(t, status, ""))
			if err == nil || !strings.Contains(err.Error(), "redirect without a Location") {
				t.Errorf("expected an error reporting the missing Location, got: %v", err)
			}
		})
	}
}

// TestCallerSuppliedClientKeepsItsRedirectPolicy pins down that a Server.Client set by
// the caller is used as it is, including net/http's default of following redirects.
func TestCallerSuppliedClientKeepsItsRedirectPolicy(t *testing.T) {
	target, requests := redirectTarget(t)
	s := redirectingServer(t, http.StatusTemporaryRedirect, target.URL)
	client := &http.Client{}
	s.Client = client

	if _, err := callWrite(s); err != nil {
		t.Fatal(err)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("expected the client to follow the redirect once, got %d requests", n)
	}
	if s.Client != client || client.CheckRedirect != nil {
		t.Error("expected the caller's client to stay unmodified")
	}
}
