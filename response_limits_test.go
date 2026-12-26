package gopcxmlda

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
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

// TestRelativeRedirectTargetIsCalledRelative pins down that the error doesn't present a
// relative Location as something to put into Server.Url, and that it isn't resolved
// either: that could copy credentials from Server.Url into the text.
func TestRelativeRedirectTargetIsCalledRelative(t *testing.T) {
	for location, relative := range map[string]bool{
		"other/xmlda":                true,
		"/other/xmlda":               true,
		"//demo.invalid/xmlda":       true,
		"?a=b":                       true,
		"https://demo.invalid/xmlda": false,
	} {
		t.Run(location, func(t *testing.T) {
			s := redirectingServer(t, http.StatusTemporaryRedirect, location)
			s.Url.User = url.UserPassword("demo-user", "demo-password")
			_, err := callWrite(s)
			if err == nil {
				t.Fatal("expected an error for a redirect")
			}
			want := fmt.Sprintf("redirect to %q, which was not followed; set Server.Url to that address if it is the right one", location)
			if relative {
				want = fmt.Sprintf("redirect to %q (relative to the request URL), which was not followed; set Server.Url to the full address if it is the right one", location)
			}
			if !strings.HasSuffix(err.Error(), want) {
				t.Errorf("expected the error to end with %q, got: %v", want, err)
			}
			if strings.Contains(err.Error(), "demo-user") || strings.Contains(err.Error(), "demo-password") {
				t.Errorf("expected no credentials in the error, got: %v", err)
			}
		})
	}
}

// TestOtherStatusesAreOrdinaryErrors pins down that a 3xx status that is no redirect is
// treated like any other status but 200, also another 2xx one: an error, along with what the
// body decodes to, as the README says in "Redirects".
func TestOtherStatusesAreOrdinaryErrors(t *testing.T) {
	for _, status := range []int{201, 300, 305, 306, 404, 500} {
		written, err := callWrite(redirectingServer(t, status, "/other/xmlda"))
		if err == nil || !strings.Contains(err.Error(), fmt.Sprint(status)) || strings.Contains(err.Error(), "redirect") {
			t.Errorf("%d: expected an error naming only the status, got: %v", status, err)
		}
		if len(written.Response.ItemList.Items) != 1 {
			t.Errorf("%d: expected the decoded body along with the error, got %+v", status, written)
		}
	}
	// A 304 has no body, so nothing is decoded.
	written, err := callWrite(redirectingServer(t, http.StatusNotModified, ""))
	if err == nil || !strings.Contains(err.Error(), "304") || !reflect.DeepEqual(written, TWrite{}) {
		t.Errorf("304: expected an error and a zero result, got %+v, %v", written, err)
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

// paddedReadResponse returns a well-formed Read response of exactly size bytes.
func paddedReadResponse(t *testing.T, size int) []byte {
	t.Helper()
	body := soapEnvelope(readBody)
	if len(body) > size {
		t.Fatalf("a response of %d bytes doesn't fit into %d", len(body), size)
	}
	return []byte(body + strings.Repeat(" ", size-len(body)))
}

// limitedServer returns a Server with the given MaxResponseBytes that answers every
// request with status and body, declaring the given Content-Encoding (none if empty).
func limitedServer(t *testing.T, limit int64, status int, encoding string, body []byte) *Server {
	t.Helper()
	s, ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if encoding != "" {
			w.Header().Set("Content-Encoding", encoding)
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
	t.Cleanup(ts.Close)
	s.MaxResponseBytes = limit
	return s
}

func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestResponseSizeLimit pins down that a response is decoded up to and including
// MaxResponseBytes, counted after decompression, and discarded as a whole beyond it.
func TestResponseSizeLimit(t *testing.T) {
	const limit = 4096
	atLimit, overLimit := paddedReadResponse(t, limit), paddedReadResponse(t, limit+1)
	if n := len(gzipped(t, overLimit)); n >= limit {
		t.Fatalf("expected the compressed body to be below the limit, got %d bytes", n)
	}

	accepted := map[string]*Server{
		"at the limit":             limitedServer(t, limit, http.StatusOK, "", atLimit),
		"at the limit, compressed": limitedServer(t, limit, http.StatusOK, "gzip", gzipped(t, atLimit)),
		"largest possible limit":   limitedServer(t, math.MaxInt64, http.StatusOK, "", overLimit),
		"default limit":            limitedServer(t, 0, http.StatusOK, "", overLimit),
	}
	for name, s := range accepted {
		t.Run(name, func(t *testing.T) {
			read, err := callRead(s)
			if err != nil {
				t.Fatal(err)
			}
			if items := read.Response.ItemList.Items; len(items) != 1 || items[0].ItemName != "Demo/Tank1/Level" {
				t.Fatalf("expected the item to be decoded, got %+v", items)
			}
		})
	}

	rejected := map[string]struct {
		s    *Server
		want []string
	}{
		"over the limit":             {limitedServer(t, limit, http.StatusOK, "", overLimit), nil},
		"over the limit, compressed": {limitedServer(t, limit, http.StatusOK, "gzip", gzipped(t, overLimit)), nil},
		"over the limit, HTTP 500":   {limitedServer(t, limit, http.StatusInternalServerError, "", overLimit), []string{"500"}},
	}
	for name, tc := range rejected {
		t.Run(name, func(t *testing.T) {
			read, err := callRead(tc.s)
			if err == nil {
				t.Fatal("expected an error for a response over the limit")
			}
			for _, want := range append(tc.want, "4096", "MaxResponseBytes") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("expected the error to contain %q, got: %v", want, err)
				}
			}
			if !reflect.DeepEqual(read, TRead{}) {
				t.Errorf("expected a zero result, got %+v", read)
			}
		})
	}
}

func TestMaxResponseBytesDefault(t *testing.T) {
	if DefaultMaxResponseBytes != 8<<20 { // the number the README and the doc comments name
		t.Errorf("expected a default of 8 MiB, got %d", DefaultMaxResponseBytes)
	}
	for configured, want := range map[int64]int64{
		0: DefaultMaxResponseBytes, -1: DefaultMaxResponseBytes, 1: 1, 64 << 20: 64 << 20,
	} {
		if got := (&Server{MaxResponseBytes: configured}).maxResponseBytes(); got != want {
			t.Errorf("MaxResponseBytes %d: expected a limit of %d, got %d", configured, want, got)
		}
	}
}
