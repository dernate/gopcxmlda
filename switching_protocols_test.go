package gopcxmlda

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

// rawServer answers the first request on a connection with response, byte for byte, and
// then keeps the connection open without sending anything more. The returned channel is
// closed once the client has closed the connection.
func rawServer(t *testing.T, response string) (*Server, <-chan struct{}) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	conns := make(chan net.Conn, 1)
	go func() {
		defer close(conns)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		conns <- conn
		reader := bufio.NewReader(conn)
		req, err := http.ReadRequest(reader)
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, req.Body)
		_, _ = io.WriteString(conn, response)
		_, _ = io.Copy(io.Discard, reader) // until the client closes the connection
		close(closed)
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		if conn, ok := <-conns; ok {
			_ = conn.Close()
		}
	})
	return &Server{Url: &url.URL{Scheme: "http", Host: listener.Addr().String()}}, closed
}

// TestSwitchingProtocolsIsAnErrorWithoutReading pins down that a 101 response ends the
// call at once: its body is the connection itself, on which neither Server.Timeout nor
// the context's deadline ends a read. The connection must be closed as well.
func TestSwitchingProtocolsIsAnErrorWithoutReading(t *testing.T) {
	const patience = 10 * time.Second
	const response = "HTTP/1.1 101 Switching Protocols\r\nConnection: upgrade\r\nUpgrade: x\r\n\r\n"
	for name, limit := range map[string]struct{ timeout, deadline time.Duration }{
		"Server.Timeout":   {500 * time.Millisecond, time.Hour},
		"context deadline": {time.Hour, 500 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			s, closed := rawServer(t, response)
			s.Timeout = limit.timeout
			ctx, cancel := context.WithTimeout(context.Background(), limit.deadline)
			defer cancel()

			type outcome struct {
				result TWrite
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				crh, cih := "", []string(nil)
				items := []TItem{{ItemName: "Demo/Tank1/Setpoint", Value: TValue{Value: 42}}}
				result, err := s.Write(ctx, items, &crh, &cih, "ns1", nil)
				done <- outcome{result, err}
			}()
			select {
			case got := <-done:
				if got.err == nil || !strings.Contains(got.err.Error(), "101 Switching Protocols") {
					t.Errorf("expected an error naming the status, got: %v", got.err)
				}
				if !reflect.DeepEqual(got.result, TWrite{}) {
					t.Errorf("expected a zero result, got %+v", got.result)
				}
			case <-time.After(patience):
				t.Fatalf("Write still blocked after %v", patience)
			}
			select {
			case <-closed:
			case <-time.After(patience):
				t.Fatal("expected the connection to be closed")
			}
		})
	}
}
