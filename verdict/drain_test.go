package verdict

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// A client keeps its connection between requests. Shutdown closes an idle
// connection at once, so a request the client sends on it meanwhile gets no
// answer, and a POST is not retried (FEAT-045). Drain makes the answers
// close the connection while it waits, so clients move to a new one.

// drainDecide is a decision that the guardrail policy answers.
var drainDecide = map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}}

// rawConn is one client connection, kept open between requests, so that a
// test decides what the server does with the next request on it.
type rawConn struct {
	c  net.Conn
	br *bufio.Reader
}

func dialRaw(t *testing.T, rt *Runtime) *rawConn {
	t.Helper()
	c, err := net.Dial("tcp", rt.Addr(InterfaceHTTP))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(10 * time.Second))
	return &rawConn{c: c, br: bufio.NewReader(c)}
}

// send writes one request on the connection and reads its whole answer. An
// error means no answer came on the connection.
func (rc *rawConn) send(method, path, key string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		j, _ := json.Marshal(body)
		rd = bytes.NewReader(j)
	}
	req, err := http.NewRequest(method, "http://verdict"+path, rd)
	if err != nil {
		return nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := req.Write(rc.c); err != nil {
		return nil, err
	}
	resp, err := http.ReadResponse(rc.br, req)
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return nil, err
	}
	resp.Body.Close()
	return resp, nil
}

// closedByServer reports whether the server closed the connection and sent
// nothing more.
func (rc *rawConn) closedByServer() bool {
	_, err := rc.br.ReadByte()
	return err == io.EOF
}

// startGuardrail runs a Verdict with the agent guardrail policy loaded, so
// that /v1/decide answers.
func startGuardrail(t *testing.T, env ...string) *Runtime {
	t.Helper()
	rt, src, _ := start(t, env...)
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	if res, err := rt.SyncOnce(context.Background()); err != nil {
		t.Fatalf("bundle: %s %v", res, err)
	}
	return rt
}

// checkDrainAnswer sends a request on a connection before and during the
// drain: the answer during it is the normal one, says Connection: close,
// and the server closes the connection after it.
func checkDrainAnswer(t *testing.T, rt *Runtime, method, path, key string, body any, want int) {
	t.Helper()
	rc := dialRaw(t, rt)
	before, err := rc.send(method, path, key, body)
	if err != nil {
		t.Fatalf("before the drain: %v", err)
	}
	if before.StatusCode != want {
		t.Fatalf("before the drain the status is %d, want %d", before.StatusCode, want)
	}
	if before.Close {
		t.Fatal("an answer before the drain says Connection: close")
	}
	rt.beginDrain()
	during, err := rc.send(method, path, key, body)
	if err != nil {
		t.Fatalf("the request sent during the drain got no answer: %v", err)
	}
	if during.StatusCode != want {
		t.Errorf("during the drain the status is %d, want %d", during.StatusCode, want)
	}
	// The client reads Connection: close as Close and drops the header.
	if !during.Close {
		t.Error("during the drain the answer does not say Connection: close")
	}
	if !rc.closedByServer() {
		t.Error("the connection stayed open after the answer during the drain")
	}
}

func TestDrainAnswersTheNextDecisionAndClosesTheConnection(t *testing.T) {
	t.Parallel()
	rt := startGuardrail(t)
	checkDrainAnswer(t, rt, "POST", "/v1/decide", "", drainDecide, http.StatusOK)
}

func TestDrainAnswersTheNextAdmissionReviewAndClosesTheConnection(t *testing.T) {
	t.Parallel()
	rt := startAdmission(t)
	checkDrainAnswer(t, rt, "POST", admissionReview, admissionVectorKey, vector("drain-1", "CREATE", "apps", "deployments"), http.StatusOK)
}

// Shutdown alone closes the idle connection, so the next request on it gets
// no answer. This is the failure Drain exists for.
func TestShutdownWithoutDrainGivesNoAnswerOnAnIdleConnection(t *testing.T) {
	t.Parallel()
	rt := startGuardrail(t)
	rc := dialRaw(t, rt)
	if _, err := rc.send("POST", "/v1/decide", "", drainDecide); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if resp, err := rc.send("POST", "/v1/decide", "", drainDecide); err == nil {
		t.Fatalf("the request after Shutdown was answered with %d", resp.StatusCode)
	}
}

// Every answer of the decision interface says so while draining, not only
// the decisions: a refused request closes the connection too.
func TestErrorAnswersCloseTheConnectionWhileDraining(t *testing.T) {
	t.Parallel()
	rt := startGuardrail(t)
	checkDrainAnswer(t, rt, "GET", "/nowhere", "", nil, http.StatusNotFound)
}

func TestNewConnectionsAreAnsweredWhileDraining(t *testing.T) {
	t.Parallel()
	rt := startGuardrail(t)
	rt.beginDrain()
	rc := dialRaw(t, rt)
	resp, err := rc.send("POST", "/v1/decide", "", drainDecide)
	if err != nil {
		t.Fatalf("a new connection during the drain got no answer: %v", err)
	}
	if resp.StatusCode != http.StatusOK || !resp.Close {
		t.Errorf("status %d, close %v; want 200 and Connection: close", resp.StatusCode, resp.Close)
	}
}

func TestDrainReturnsAtOnceWithoutConnections(t *testing.T) {
	t.Parallel()
	rt := startGuardrail(t, "DASTUR_VERDICT_INTERFACES_HTTP_DRAIN_TIMEOUT=5s")
	began := time.Now()
	rt.Drain(context.Background())
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("Drain took %s with no open connection", took)
	}
}

// An idle connection keeps the drain going until the limit.
func TestDrainWaitsForAnIdleConnectionUntilTheLimit(t *testing.T) {
	t.Parallel()
	const limit = 300 * time.Millisecond
	rt := startGuardrail(t, "DASTUR_VERDICT_INTERFACES_HTTP_DRAIN_TIMEOUT=300ms")
	rc := dialRaw(t, rt)
	if _, err := rc.send("POST", "/v1/decide", "", drainDecide); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	rt.Drain(context.Background())
	took := time.Since(began)
	if took < limit {
		t.Errorf("Drain returned after %s, before the limit of %s", took, limit)
	}
	if took > 3*time.Second {
		t.Errorf("Drain took %s, far past the limit of %s", took, limit)
	}
}

// The drain ends as soon as the last open connection closes.
func TestDrainEndsWhenTheLastConnectionCloses(t *testing.T) {
	t.Parallel()
	rt := startGuardrail(t, "DASTUR_VERDICT_INTERFACES_HTTP_DRAIN_TIMEOUT=5s")
	rc := dialRaw(t, rt)
	if _, err := rc.send("POST", "/v1/decide", "", drainDecide); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, func() { rc.c.Close() })
	began := time.Now()
	rt.Drain(context.Background())
	if took := time.Since(began); took > 4*time.Second {
		t.Errorf("Drain took %s after the connection closed", took)
	}
}

func TestDrainEndsOnContextCancel(t *testing.T) {
	t.Parallel()
	rt := startGuardrail(t, "DASTUR_VERDICT_INTERFACES_HTTP_DRAIN_TIMEOUT=5s")
	rc := dialRaw(t, rt)
	if _, err := rc.send("POST", "/v1/decide", "", drainDecide); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	began := time.Now()
	rt.Drain(ctx)
	if took := time.Since(began); took > 4*time.Second {
		t.Errorf("Drain took %s after its context was cancelled", took)
	}
}

// A drain time of zero turns the drain off: nothing waits and the answers do
// not change.
func TestZeroDrainTimeoutDoesNothing(t *testing.T) {
	t.Parallel()
	rt := startGuardrail(t, "DASTUR_VERDICT_INTERFACES_HTTP_DRAIN_TIMEOUT=0s")
	rc := dialRaw(t, rt)
	if _, err := rc.send("POST", "/v1/decide", "", drainDecide); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	rt.Drain(context.Background())
	if took := time.Since(began); took > time.Second {
		t.Errorf("Drain took %s with a drain time of zero", took)
	}
	resp, err := rc.send("POST", "/v1/decide", "", drainDecide)
	if err != nil {
		t.Fatalf("with a drain time of zero the connection gave no answer: %v", err)
	}
	if resp.Close {
		t.Error("with a drain time of zero the answer says Connection: close")
	}
}

// Without the decision interface there is nothing to drain.
func TestDrainWithHTTPDisabledReturnsAtOnce(t *testing.T) {
	t.Parallel()
	rt := startGuardrail(t, "DASTUR_VERDICT_INTERFACES_HTTP_ENABLED=false", "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true", "DASTUR_VERDICT_INTERFACES_HTTP_DRAIN_TIMEOUT=5s")
	began := time.Now()
	rt.Drain(context.Background())
	if took := time.Since(began); took > time.Second {
		t.Errorf("Drain took %s with HTTP disabled", took)
	}
}
