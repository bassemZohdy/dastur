package mirror

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The request timeout bounds the reading of a request: a runtime that
// announces a body and never sends it is disconnected at the limit (FR-8.5).
func TestRequestTimeoutBoundsReadingARequest(t *testing.T) {
	_, base := start(t, "http://127.0.0.1:1", "DASTUR_MIRROR_INTERFACES_REQUEST_TIMEOUT=100ms")
	conn, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET /healthz HTTP/1.1\r\nHost: test\r\nContent-Length: 10\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	began := time.Now()
	_, err = io.ReadAll(conn)
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatalf("a stalled request was kept open for more than %s", time.Since(began))
	}
}

// The request timeout does not cut an event stream: the stream outlives
// the limit and keeps delivering its keep-alive comments. The keep-alive
// is set to one second by start, so the first one comes after the limit.
func TestEventStreamOutlivesTheRequestTimeout(t *testing.T) {
	_, base := start(t, "http://127.0.0.1:1", "DASTUR_MIRROR_INTERFACES_REQUEST_TIMEOUT=100ms")
	req, _ := http.NewRequestWithContext(context.Background(), "GET", base+pathEvents+"?environment=prod", nil)
	req.Header.Set("Authorization", "Bearer "+regionKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("stream: %v %v", resp, err)
	}
	defer resp.Body.Close()
	seen := make(chan struct{})
	go func() {
		lines := bufio.NewScanner(resp.Body)
		for lines.Scan() {
			if strings.HasPrefix(lines.Text(), ": keep-alive") {
				close(seen)
				return
			}
		}
	}()
	select {
	case <-seen:
	case <-time.After(4 * time.Second):
		t.Fatal("the event stream ended before its first keep-alive: the request timeout cut it")
	}
}
