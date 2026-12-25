package gopcxmlda

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultTimeout is used for a Server whose Timeout field is left at its zero value.
const DefaultTimeout = 10 * time.Second

// validate checks that the Server is usable before a request is built or sent.
func (s *Server) validate() error {
	if s == nil {
		return errors.New("gopcxmlda: Server must not be nil")
	}
	if s.Url == nil {
		return errors.New("gopcxmlda: Server.Url must not be nil")
	}
	return nil
}

func buildHeader(builder *strings.Builder, namespace string) string {
	builder.WriteString(EnvelopeOpen1)
	builder.WriteString(namespace)
	builder.WriteString(EnvelopeHeaderToBody)
	builder.WriteString(namespace)
	builder.WriteString(EnvelopeBodyOpenNs2)

	return builder.String()
}

// ensureClient lazily defaults Timeout and creates Client on first use, reusing it
// (and its connection pool) on every subsequent call. Guarded by s.mu so concurrent
// calls on the same *Server don't race on Client/Timeout.
func (s *Server) ensureClient() *http.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Timeout <= 0 {
		s.Timeout = DefaultTimeout
	}
	if s.Client == nil {
		s.Client = &http.Client{Timeout: s.Timeout}
	}
	return s.Client
}

// contentType returns the Content-Type to send: Server.ContentType if set, otherwise
// DefaultContentType.
func (s *Server) contentType() string {
	if s.ContentType != "" {
		return s.ContentType
	}
	return DefaultContentType
}

// quoteSOAPAction renders a soapAction URI as a SOAPAction header value. SOAP 1.1
// (section 6.1.1) defines the value as a quoted string (SOAPAction: "URI"), which is
// also what .NET and Java SOAP clients send; some strict servers compare the header
// including the quotes and reject an unquoted value.
func quoteSOAPAction(actionURI string) string {
	return `"` + actionURI + `"`
}

// send sends a payload to the server and returns the byte response and an error if any.
func send(ctx context.Context, s *Server, payload string, SOAPAction string) ([]byte, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	actionURI, ok := soapActions[SOAPAction]
	if !ok {
		return nil, fmt.Errorf("unknown SOAPAction: %s", SOAPAction)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.Url.String(), bytes.NewBufferString(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", s.contentType())
	req.Header.Set("SOAPAction", quoteSOAPAction(actionURI))

	client := s.ensureClient()

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func(Body io.ReadCloser) {
		if cerr := Body.Close(); cerr != nil {
			logError(cerr, "send")
		}
	}(resp.Body)

	var errReturn error
	if resp.StatusCode != http.StatusOK {
		errReturn = errors.Join(errReturn, fmt.Errorf("unexpected response status: %s", resp.Status))
	}
	respbody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, errors.Join(errReturn, err)
	}
	return respbody, errReturn
}

// checkBody looks at which elements the SOAP Body of response holds. It reports whether
// one of them is a Fault, and returns an error if there is neither a Fault nor the
// response element of action: an operation yields one of the two (specification p. 21,
// section 2.6), so anything else, e.g. the HTML page of a proxy, is no answer to the
// request. Decoding alone doesn't notice, because it ignores elements it doesn't know.
// Only local names are compared, so that servers with sloppy namespaces keep working.
func checkBody(response []byte, action string) (isFault bool, err error) {
	var document struct {
		XMLName xml.Name
		Bodies  []struct {
			Elements []struct {
				XMLName xml.Name
			} `xml:",any"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(response, &document); err != nil {
		return false, err
	}

	want := action + "Response"
	found := "an empty SOAP Body"
	if len(document.Bodies) == 0 {
		found = fmt.Sprintf("a <%s> document without a SOAP Body", document.XMLName.Local)
	}
	hasResponse := false
	for _, body := range document.Bodies {
		for i, element := range body.Elements {
			switch element.XMLName.Local {
			case "Fault":
				return true, nil
			case want:
				hasResponse = true
			}
			if i == 0 {
				found = fmt.Sprintf("<%s> in the SOAP Body", element.XMLName.Local)
			}
		}
	}
	if !hasResponse {
		return false, fmt.Errorf("gopcxmlda: the response to %s has neither a <%s> nor a SOAP fault, but %s", action, want, found)
	}
	return false, nil
}

// doRequest sends payload for action, unmarshals the response into a value of type T,
// and aggregates SOAP faults and OPC-XML-DA errors into the returned error. It captures
// the request/response/error-handling flow shared by every public Server method.
func doRequest[T soapResponse](ctx context.Context, s *Server, payload string, action string) (T, error) {
	var zero T

	response, sendErr := send(ctx, s, payload, action)
	if sendErr != nil && len(response) == 0 {
		// The request never produced a response body (network/context failure) - there
		// is nothing to unmarshal, and doing so anyway would only append a spurious,
		// unrelated "EOF" to an otherwise clear error.
		logError(sendErr, action)
		return zero, sendErr
	}

	var result T
	var errReturn error
	if sendErr != nil {
		errReturn = sendErr
	}

	// Deliberately fail-fast, not best-effort: if any single item in the response is
	// malformed (e.g. a <Value> without xsi:type - see TValue.UnmarshalXML), the whole
	// batch is discarded rather than returning zero as a control-decision on a partial,
	// silently-degraded result. xml.Unmarshal itself does fill in whatever it managed
	// to parse before hitting the error, but that partial `result` is intentionally not
	// returned here - `zero` is, every time. Keep it that way: for a control library, a
	// response that is wrong in one place is not "mostly trustworthy", and a caller who
	// got back an incomplete item list without an error would have no way to tell it
	// apart from a complete one.
	if err := xml.Unmarshal(response, &result); err != nil {
		errReturn = errors.Join(errReturn, err)
		logError(errReturn, action)
		return zero, errReturn
	}

	isFault, err := checkBody(response, action)
	if err != nil {
		// Fail-fast as above: the document doesn't answer the request.
		errReturn = errors.Join(errReturn, err)
		logError(errReturn, action)
		return zero, errReturn
	}

	if isFault {
		f := result.fault()
		errReturn = errors.Join(errReturn, &SoapFaultError{FaultCode: f.FaultCode, FaultString: f.FaultString, Detail: f.Detail})
	}
	e, items := result.responseErrors(), result.itemResults()
	if code := firstErrorCode(e, items); code != "" {
		errReturn = errors.Join(errReturn, &OpcResponseError{
			Id: code, Text: e.Text, Type: e.Type,
			Errors: e.Entries,
			Items:  items,
		})
	}

	if errReturn != nil {
		logError(errReturn, action)
	}
	return result, errReturn
}
