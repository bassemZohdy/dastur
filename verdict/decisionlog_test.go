package verdict

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core"
)

// blockingSink holds its first record until release is closed, so that the
// writer stops taking records and the buffer fills.
type blockingSink struct {
	entered chan struct{}
	release chan struct{}
	written atomic.Int64
}

func (s *blockingSink) Write(Record) {
	select {
	case s.entered <- struct{}{}:
	default:
	}
	<-s.release
	s.written.Add(1)
}

// FR-5.2: a decision never waits for the decision log. With a sink that
// blocks, records beyond the buffer are dropped and counted, and each
// decision still returns at once.
func TestDecisionLogDropsWhatOverflowsWithoutBlockingDecisions(t *testing.T) {
	sink := &blockingSink{entered: make(chan struct{}, 1), release: make(chan struct{})}
	var dropped atomic.Int64
	l := newDecisionLog(sink, false, func() { dropped.Add(1) })
	logOne := func() string {
		return l.log("http", "caller", nil, core.Output{}, nil, time.Microsecond, time.Unix(0, 0), false, nil)
	}
	// The first record is taken by the writer, which then blocks in the sink.
	logOne()
	select {
	case <-sink.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the writer did not take the first record")
	}

	const buffered, overflow = 4096, 25 // the capacity of the buffer, and what does not fit
	ids := make(chan string, buffered+overflow)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < buffered+overflow; i++ {
			ids <- logOne()
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a decision waited for the blocked decision log")
	}
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		if id == "" || seen[id] {
			t.Fatalf("a decision got no or a repeated id: %q", id)
		}
		seen[id] = true
	}
	if got := dropped.Load(); got != overflow {
		t.Fatalf("dropped %d records, want exactly %d", got, overflow)
	}

	close(sink.release)
	l.close()
	if got := sink.written.Load(); got != 1+buffered {
		t.Errorf("the sink received %d records, want the %d that fit", got, 1+buffered)
	}
}

func logPlain(l *decisionLog) string {
	return l.log("http", "caller", nil, core.Output{}, nil, time.Microsecond, time.Unix(0, 0), false, nil)
}

// A record that arrives after the log is closed is dropped and counted, as
// an overflow is. It does not panic, and close still flushes what was
// buffered before it, and may be called twice.
func TestDecisionLogWriteAfterCloseIsDroppedAndCounted(t *testing.T) {
	sink := &MemorySink{}
	var dropped atomic.Int64
	l := newDecisionLog(sink, false, func() { dropped.Add(1) })
	for i := 0; i < 3; i++ {
		logPlain(l)
	}
	l.close()
	if id := logPlain(l); id == "" {
		t.Error("a record after close gets an id like any other")
	}
	logPlain(l)
	l.close()
	if got := dropped.Load(); got != 2 {
		t.Errorf("dropped %d records after close, want 2", got)
	}
	if got := len(sink.Records()); got != 3 {
		t.Errorf("close flushed %d records, want the 3 buffered before it", got)
	}
}

type countingSink struct{ n *atomic.Int64 }

func (c countingSink) Write(Record) { c.n.Add(1) }

// Writers that race with close lose nothing silently: every record is
// either written to the sink or counted as dropped.
func TestDecisionLogConcurrentWritesDuringClose(t *testing.T) {
	var written, dropped atomic.Int64
	l := newDecisionLog(countingSink{&written}, false, func() { dropped.Add(1) })
	const writers, each = 8, 2000
	var started, done sync.WaitGroup
	started.Add(writers)
	for w := 0; w < writers; w++ {
		done.Add(1)
		go func() {
			defer done.Done()
			for i := 0; i < each; i++ {
				if i == 100 {
					started.Done()
				}
				logPlain(l)
			}
		}()
	}
	started.Wait()
	l.close()
	done.Wait()
	if got := written.Load() + dropped.Load(); got != writers*each {
		t.Errorf("written %d and dropped %d make %d, want %d", written.Load(), dropped.Load(), got, writers*each)
	}
}

// startWithStuckEvaluator starts a Verdict whose stuck-policy calls an
// evaluator that hangs until the returned release is called. The request
// timeout is 100ms. entered receives when an evaluation reaches the stuck
// server. env adds settings, decisions is the local sink, and extra adds
// policies to the bundle. The caller shuts the runtime down.
func startWithStuckEvaluator(t *testing.T, decisions DecisionSink, env []string, extra ...map[string]any) (*Runtime, <-chan struct{}, func()) {
	t.Helper()
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseStuck := func() { releaseOnce.Do(func() { close(release) }) }
	stuck := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		entered <- struct{}{}
		<-release
	}))
	t.Cleanup(stuck.Close)
	t.Cleanup(releaseStuck) // runs before stuck.Close, also when the test fails early

	file := filepath.Join(t.TempDir(), "evaluators.yaml")
	if err := os.WriteFile(file, []byte("evaluators:\n  - {name: stuck, type: engine, protocol: http, url: \""+stuck.URL+"\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := []string{
		"DASTUR_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest", "DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0",
		allowUnsignedFixtures, "DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0", "DASTUR_VERDICT_SYNC_INTERVAL=1h",
		"DASTUR_VERDICT_EVALUATORS_FILE=" + file, "DASTUR_VERDICT_INTERFACES_HTTP_REQUEST_TIMEOUT=100ms",
	}
	cfg, err := config.Load(config.Verdict, config.Source{Env: append(base, env...)})
	if err != nil {
		t.Fatal(err)
	}
	src := &MemorySource{}
	rt, err := New(cfg, Options{Source: src, Decisions: decisions, Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	policies := append([]map[string]any{leafPolicy(t, "stuck-policy", `{kind: evaluator, id: risk, evaluator: stuck, type: engine, timeout: 5s}`)}, extra...)
	src.Set(buildBundle(t, policies...))
	if r, err := rt.SyncOnce(context.Background()); r != "updated" || err != nil {
		t.Fatalf("sync: %s %v", r, err)
	}
	return rt, entered, releaseStuck
}

// An evaluation that outlives its request timeout is still running when the
// runtime shuts down. When it finishes it logs its decision into a closed
// log: that is dropped and counted, and nothing panics.
func TestShutdownWithAnEvaluationStillRunning(t *testing.T) {
	rt, entered, releaseStuck := startWithStuckEvaluator(t, Discard{}, nil)

	status, body, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "stuck-policy", "input": map[string]any{"tool": "search"}})
	if code := errCode(body); code != codeTimeout {
		t.Fatalf("the request times out: %d %v", status, body)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the evaluation never reached the stuck server")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	releaseStuck()
	deadline := time.Now().Add(10 * time.Second)
	for rt.metrics.counter("verdict_decision_log_dropped_total", "") < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the abandoned evaluation did not log its decision after shutdown")
		}
		time.Sleep(time.Millisecond)
	}
}

// FEAT-037: when Verdict stops while an evaluation is still running, the
// records already buffered for shipping reach the store. The record of the
// evaluation that outlived its timeout is dropped and counted, not shipped.
func TestShutdownShipsBufferedRecordsAndDropsTheLateOne(t *testing.T) {
	store := newDecisionStore(t)
	sink := &MemorySink{}
	rt, entered, releaseStuck := startWithStuckEvaluator(t, sink, []string{
		"DASTUR_VERDICT_DECISION_LOG_SHIP_ENABLED=true", "DASTUR_VERDICT_DECISION_LOG_SHIP_URL=" + store.srv.URL + "/v1/decisions",
		// Nothing is sent before shutdown: the interval is an hour and the batch is larger than the records.
		"DASTUR_VERDICT_DECISION_LOG_SHIP_INTERVAL=1h", "DASTUR_VERDICT_DECISION_LOG_SHIP_BATCH_SIZE=100",
	}, examplePolicy(t, "guardrail-agent-tool.yaml", 1))
	decideN(t, rt, 3)

	status, body, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "stuck-policy", "input": map[string]any{"tool": "search"}})
	if code := errCode(body); code != codeTimeout {
		t.Fatalf("the request times out: %d %v", status, body)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the evaluation never reached the stuck server")
	}
	// The timed-out request logs nothing itself, so only the 3 answered ones are buffered.
	store.mu.Lock()
	before := len(store.records)
	store.mu.Unlock()
	if before != 0 {
		t.Fatalf("the store holds %d records before shutdown, want 0", before)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	// Shutdown ships what it holds before it returns, so the store is complete here.
	local := exactRecords(t, sink, 3)
	releaseStuck()
	deadline := time.Now().Add(10 * time.Second)
	for rt.metrics.counter("verdict_decision_log_dropped_total", "") < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the abandoned evaluation did not log its decision after shutdown")
		}
		time.Sleep(time.Millisecond)
	}
	if n := rt.metrics.counter("verdict_decision_log_dropped_total", ""); n != 1 {
		t.Fatalf("dropped %v records, want 1", n)
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.records) != len(local) {
		t.Fatalf("the store holds %d records, want the %d ordinary ones", len(store.records), len(local))
	}
	seen := map[string]bool{}
	for i, r := range store.records {
		id, _ := r["id"].(string)
		if id == "" || seen[id] || id != local[i].ID {
			t.Fatalf("record %d: id %q, locally %q, seen before: %v", i, id, local[i].ID, seen[id])
		}
		seen[id] = true
	}
}
