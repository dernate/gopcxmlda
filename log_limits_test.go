package gopcxmlda

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

// TestStatusErrorIsShort pins down the same for a status that is no redirect: its text is
// cut like the one of a redirect.
func TestStatusErrorIsShort(t *testing.T) {
	s, _ := rawServer(t, "HTTP/1.1 500 "+strings.Repeat("s", 100<<10)+"\r\nContent-Length: 0\r\n\r\n")
	_, err := callWrite(s)
	if err == nil {
		t.Fatal("expected an error for a status other than 200")
	}
	msg := err.Error()
	if len(msg) > 1<<10 {
		t.Errorf("expected at most 1 KiB, got %d bytes", len(msg))
	}
	for _, want := range []string{"unexpected response status: 500 sss", "… (truncated)"} {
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
		"fault string":               {`<SOAP-ENV:Fault><faultcode>Server</faultcode><faultstring>` + long + `</faultstring></SOAP-ENV:Fault>`, read},
		"unknown type":               {`<ReadResponse><RItemList><Items><Value xsi:type="` + long + `"/></Items></RItemList></ReadResponse>`, read},
		"item with an invalid value": {`<ReadResponse><RItemList><Items ItemName="` + long + `"><Value xsi:type="xsd:int">x</Value></Items></RItemList></ReadResponse>`, read},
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
// to the longest one that is still written as it is. Only the line breaks inside a text,
// such as the one between joined errors, are masked.
func TestOrdinaryLogEntriesAreComplete(t *testing.T) {
	longest := strings.Repeat("x", maxLogTextBytes)
	for want, call := range map[string]func(){
		"gopcxmlda error at Read: Id: ns3:E_INVALIDITEMPATH, Text: [Invalid node], Type: ; items: Plant/Missing: ns1:E_INVALIDITEMPATH (Invalid node), Plant/AlsoMissing: ns2:E_INVALIDITEMPATH (Invalid node)\n": func() {
			_, _ = callRead(fixtureServer(t, http.StatusOK, "axis/read.xml"))
		},
		"gopcxmlda error at Write: unexpected response status: 500 Internal Server Error\\nFaultcode: Server, Faultstring: line 1\\nline 2, Detail: \n": func() {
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

// TestLogEntryMasksControlCharacters pins down that text chosen by the server can neither
// start a new log line nor send control characters to a terminal, while the returned
// error keeps it as it was sent.
func TestLogEntryMasksControlCharacters(t *testing.T) {
	// XML can carry these; a bare CR only as a character reference.
	const sent = "x\n2026/01/01 00:00:00 forged line&#13;\t\u009b31m\u0085\u2028\u2029\u007fend"
	const raw = "x\n2026/01/01 00:00:00 forged line\r\t\u009b31m\u0085\u2028\u2029\u007fend"
	const masked = `x\n2026/01/01 00:00:00 forged line\r\t\u009b31m\u0085\u2028\u2029\x7fend`
	// The status text is not checked by anyone and can contain any byte but a line feed.
	const rawStatus = "500 \x1b[31m\u009b\x00\xff\xe2\x82"
	const maskedStatus = `500 \x1b[31m\u009b\x00\xff\xe2\x82`

	for name, tc := range map[string]struct {
		s           *Server
		raw, masked string
	}{
		"fault string": {bodyServer(t, `<SOAP-ENV:Fault><faultcode>Server</faultcode><faultstring>`+sent+`</faultstring></SOAP-ENV:Fault>`), raw, masked},
		"error text": {bodyServer(t, `<ReadResponse><RItemList><Items ItemName="Demo/Tank1/Level" ResultID="E_FAIL"/></RItemList>`+
			`<Errors ID="E_FAIL"><Text>`+sent+`</Text></Errors></ReadResponse>`), raw, masked},
		"item name": {bodyServer(t, `<ReadResponse><RItemList><Items ItemName="x&#10;forged&#x9b;" ResultID="E_FAIL"/></RItemList>`+
			`<Errors ID="E_FAIL"/></ReadResponse>`), "x\nforged\u009b", `x\nforged\u009b`},
		"status text": {func() *Server {
			s, _ := rawServer(t, "HTTP/1.1 "+rawStatus+"\r\nContent-Length: 0\r\n\r\n")
			return s
		}(), rawStatus, maskedStatus},
	} {
		t.Run(name, func(t *testing.T) {
			logged := captureLog(t)
			_, err := callRead(tc.s)
			if err == nil || !strings.Contains(err.Error(), tc.raw) {
				t.Errorf("expected the returned error to contain the raw text %q, got: %v", tc.raw, err)
			}
			got := logged.String()
			if strings.Count(got, "\n") != 1 || !strings.HasSuffix(got, "\n") {
				t.Errorf("expected exactly one log line, got %q", got)
			}
			if !strings.Contains(got, tc.masked) {
				t.Errorf("expected the log entry to contain %q, got %q", tc.masked, got)
			}
		})
	}
}

// TestLogTextMasksOnlyControlCharacters goes through every kind of character: each control
// character has a visible form, and everything else is written as it is.
func TestLogTextMasksOnlyControlCharacters(t *testing.T) {
	for r := rune(0); r <= 0x3000; r++ {
		want := string(r)
		switch {
		case r == '\n':
			want = `\n`
		case r == '\r':
			want = `\r`
		case r == '\t':
			want = `\t`
		case r < 0x20 || r == 0x7f:
			want = fmt.Sprintf(`\x%02x`, r)
		case r >= 0x80 && r < 0xa0 || r == 0x2028 || r == 0x2029:
			want = fmt.Sprintf(`\u%04x`, r)
		}
		if got := logText(string(r)); got != want {
			t.Errorf("%U: expected %q, got %q", r, want, got)
		}
	}
	for text, want := range map[string]string{
		`Füllstand "Tank 1" \n 水 😀 ` + "\ufffd": `Füllstand "Tank 1" \n 水 😀 ` + "\ufffd",
		"a\xffb\xe2\x82": `a\xffb\xe2\x82`,
		"":               "",
	} {
		if got := logText(text); got != want {
			t.Errorf("expected %q, got %q", want, got)
		}
	}
}

// TestLogTextIsNotCutInsideAnEscape pins down that the limit counts what is written and
// that neither an escape nor a character is cut in half at it.
func TestLogTextIsNotCutInsideAnEscape(t *testing.T) {
	for unit, escaped := range map[string]string{
		"\x1b": `\x1b`, "\n": `\n`, "\u2028": `\u2028`, "\xff": `\xff`, "€": "€",
	} {
		for shift := 0; shift < 6; shift++ {
			text := strings.Repeat("x", shift) + strings.Repeat(unit, maxLogTextBytes)
			marker := fmt.Sprintf("… (truncated, %d bytes)", len(text))
			fitting := (maxLogTextBytes - shift) / len(escaped)
			want := strings.Repeat("x", shift) + strings.Repeat(escaped, fitting) + marker
			if got := logText(text); got != want {
				t.Errorf("%q, shift %d: expected %d whole escapes and the marker, got %d bytes ending in %q", unit, shift, fitting, len(got), got[len(got)-60:])
			}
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
