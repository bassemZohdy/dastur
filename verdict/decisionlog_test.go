package verdict

import (
	"sync/atomic"
	"testing"
	"time"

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
