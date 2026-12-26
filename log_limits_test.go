package gopcxmlda

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// captureLog redirects the standard logger, without timestamps, into the returned buffer
// for the rest of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	writer, flags := log.Writer(), log.Flags()
	log.SetOutput(&logged)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
	return &logged
}

// TestRedirectErrorIsShort pins down that the server can't inflate the error by a long
// Location or status text. Every byte of this Location takes four once quoted.
func TestRedirectErrorIsShort(t *testing.T) {
	s, _ := rawServer(t, "HTTP/1.1 307 "+strings.Repeat("s", 100<<10)+"\r\nLocation: /demo"+strings.Repeat("\x80", 100<<10)+"\r\nContent-Length: 0\r\n\r\n")
	_, err := callWrite(s)
	if err == nil {
		t.Fatal("expected an error for a redirect")
	}
	msg := err.Error()
	if len(msg) > 2<<10 {
		t.Errorf("expected at most 2 KiB, got %d bytes", len(msg))
	}
	for _, want := range []string{"307 sss", `redirect to "/demo\x80\x80`, `… (truncated)"`, "not followed"} {
		if !strings.Contains(msg, want) {
			t.Errorf("expected the error to contain %q, got: %.300s", want, msg)
		}
	}
}

// TestLogEntryIsShort pins down that one response can't write an arbitrarily long entry
// to the log, while the error returned to the caller keeps the whole text.
func TestLogEntryIsShort(t *testing.T) {
	long := strings.Repeat("€", 50000) // three bytes each
	read := func(s *Server) error { _, err := callRead(s); return err }
	polledRefresh := func(s *Server) error {
		crh := ""
		_, err := s.SubscriptionPolledRefresh(context.Background(), "demo-handle", 0, "", &crh, nil, TServerTime{UseClientTime: true})
		return err
	}
	for name, tc := range map[string]struct {
		body string
		call func(s *Server) error
	}{
		"fault string": {`<SOAP-ENV:Fault><faultcode>Server</faultcode><faultstring>` + long + `</faultstring></SOAP-ENV:Fault>`, read},
		"unknown type": {`<ReadResponse><RItemList><Items><Value xsi:type="` + long + `"/></Items></RItemList></ReadResponse>`, read},
		"handle list": {`<SubscriptionPolledRefreshResponse>` +
			strings.Repeat(`<InvalidServerSubHandles>demo-handle</InvalidServerSubHandles>`, 5000) + `</SubscriptionPolledRefreshResponse>`, polledRefresh},
	} {
		t.Run(name, func(t *testing.T) {
			logged := captureLog(t)
			err := tc.call(bodyServer(t, tc.body))
			if err == nil {
				t.Fatal("expected an error")
			}
			if n := len(err.Error()); n < 50000 {
				t.Errorf("expected the returned error to keep the whole text, got %d bytes", n)
			}
			entry := strings.TrimSuffix(logged.String(), "\n")
			if len(entry) > maxLogTextBytes+100 {
				t.Errorf("expected a log entry of about %d bytes, got %d", maxLogTextBytes, len(entry))
			}
			if want := "… (truncated, " + strconv.Itoa(len(err.Error())) + " bytes)"; !strings.HasSuffix(entry, want) {
				t.Errorf("expected the log entry to end with %q, got: %s", want, entry[max(0, len(entry)-60):])
			}
			if !utf8.ValidString(entry) {
				t.Error("expected the log entry to be cut between characters")
			}
		})
	}
}

// TestOrdinaryLogEntriesAreComplete pins down the exact log entry of ordinary errors, up
// to the longest one that is still written as it is.
func TestOrdinaryLogEntriesAreComplete(t *testing.T) {
	longest := strings.Repeat("x", maxLogTextBytes)
	for want, call := range map[string]func(){
		"gopcxmlda error at Read: Id: ns3:E_INVALIDITEMPATH, Text: [Invalid node], Type: ; items: Plant/Missing: ns1:E_INVALIDITEMPATH (Invalid node), Plant/AlsoMissing: ns2:E_INVALIDITEMPATH (Invalid node)\n": func() {
			_, _ = callRead(fixtureServer(t, http.StatusOK, "axis/read.xml"))
		},
		"gopcxmlda error at Write: unexpected response status: 500 Internal Server Error\nFaultcode: Server, Faultstring: line 1\nline 2, Detail: \n": func() {
			s := limitedServer(t, 0, http.StatusInternalServerError, "", []byte(soapEnvelope(
				"<SOAP-ENV:Fault><faultcode>Server</faultcode><faultstring>line 1\nline 2</faultstring></SOAP-ENV:Fault>")))
			_, _ = callWrite(s)
		},
		"gopcxmlda error at Read: gopcxmlda: the response is larger than the limit of 10 bytes (Server.MaxResponseBytes)\n": func() {
			_, _ = callRead(limitedServer(t, 10, http.StatusOK, "", []byte("more than ten bytes")))
		},
		"gopcxmlda error at Demo: " + longest + "\n": func() { logError(errors.New(longest), "Demo") },
	} {
		logged := captureLog(t)
		call()
		if got := logged.String(); got != want {
			t.Errorf("expected the log entry %q\ngot %q", want, got)
		}
	}
}

// TestResponseTooLargeIsDetectable pins down that a caller can tell the size limit from
// other failures, also next to an HTTP error status.
func TestResponseTooLargeIsDetectable(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusInternalServerError} {
		_, err := callRead(limitedServer(t, 10, status, "", []byte("more than ten bytes")))
		var tooLarge *http.MaxBytesError
		if !errors.As(err, &tooLarge) || tooLarge.Limit != 10 {
			t.Errorf("status %d: expected an *http.MaxBytesError with the limit, got: %v", status, err)
		}
	}
}
