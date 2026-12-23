package verdict

import (
	"encoding/json"
	"io"
	"sync"
	"time"

	"github.com/bassemZohdy/dastur/core"
)

// Record is one decision-log record (FR-5.1, FR-8.9).
type Record struct {
	// ID is unique to the record: a prefix drawn at start and a counter.
	// A store uses it to take a record once, however often it is sent.
	// The caller receives it with the answer (ADR-040).
	ID        string         `json:"id"`
	Time      string         `json:"time"`
	Interface string         `json:"interface"`
	Caller    string         `json:"caller"`
	Policy    string         `json:"policy"`
	Version   int            `json:"version"`
	Bundle    string         `json:"bundle"`
	Input     map[string]any `json:"input,omitempty"`
	Output    core.Output    `json:"output"`
	LatencyUs int64          `json:"latencyMicros"`
	// DecidedBy names the rules the outcome comes from (core.Output). A
	// reader that finds none on a record whose rules answered is reading
	// a record written before this field.
	DecidedBy []string `json:"decidedBy,omitempty"`
	// Shadow marks the record of a shadow version (ADR-023): Output is
	// what that version said, and the caller did not receive it.
	Shadow bool `json:"shadow,omitempty"`
	// DryRun marks a request that asked for a dry run (the admission
	// adapter): the answer is the same, and no object was stored.
	DryRun bool `json:"dryRun,omitempty"`
	// AdapterBehavior says which setting of the adapter decided what the
	// caller received, when the decision was a shadow-only policy,
	// INDETERMINATE or ESCALATE: the setting, its value and where it comes
	// from (ADR-007 amendment). Absent for every other record.
	AdapterBehavior *Applied `json:"adapterBehavior,omitempty"`
	// Answered says what the caller did receive for the same request, so
	// that a shadow version can be compared with the answering one. It is
	// absent when the policy has no answering version.
	Answered *Answered `json:"answered,omitempty"`

	redact *core.Redaction // applied by the writer before the sink sees the record
}

// Answered is the answer a caller received, next to a shadow record.
type Answered struct {
	Version int    `json:"version"`
	Status  string `json:"status"`
	Outcome any    `json:"outcome,omitempty"`
	// Differs: the shadow version and the answering version disagree in
	// status or outcome.
	Differs bool `json:"differs"`
}

// DecisionSink is the port decision records leave through. The built-in
// adapters write JSON lines or discard.
type DecisionSink interface {
	Write(Record)
}

// decisionLog is a bounded, asynchronous writer: a decision never waits
// for the log. When the buffer is full, or the log is closed, the record is
// dropped and counted. An evaluation that outlives its request timeout can
// log after the runtime has shut down, so closing must not panic a writer.
type decisionLog struct {
	sink         DecisionSink
	ch           chan Record
	done         chan struct{}
	includeInput bool
	dropped      func()
	ids          *core.IDSource
	once         sync.Once
	// mu guards closed and the send on ch: writers take the read lock for
	// the check and the non-blocking send, close takes the write lock to
	// close ch. Writers never block, so close waits only for them to leave.
	mu     sync.RWMutex
	closed bool
}

func newDecisionLog(sink DecisionSink, includeInput bool, dropped func()) *decisionLog {
	l := &decisionLog{sink: sink, ch: make(chan Record, 4096), done: make(chan struct{}), includeInput: includeInput, dropped: dropped, ids: core.NewIDSource()}
	go func() {
		defer close(l.done)
		for r := range l.ch {
			// Redaction (FR-5.3) happens here, off the decision path, and
			// before the only call that hands a record to a sink.
			r.Input, r.Output = r.redact.Apply(r.Input, r.Output)
			r.redact = nil
			l.sink.Write(r)
		}
	}()
	return l
}

// log returns the id of the record, which the caller receives (ADR-040).
func (l *decisionLog) log(iface, caller string, input map[string]any, out core.Output, redact *core.Redaction, took time.Duration, now time.Time, dryRun bool, ab *Applied) string {
	return l.write(iface, caller, input, out, redact, took, now, false, nil, dryRun, ab)
}

// logShadow records what a shadow version said. answered is what the
// caller received, when the policy has an answering version.
func (l *decisionLog) logShadow(iface, caller string, input map[string]any, out core.Output, redact *core.Redaction, took time.Duration, now time.Time, answered *core.Output, dryRun bool) {
	var a *Answered
	if answered != nil {
		a = &Answered{Version: answered.Trace.Version, Status: answered.Status, Outcome: answered.Outcome, Differs: differs(out, *answered)}
	}
	l.write(iface, caller, input, out, redact, took, now, true, a, dryRun, nil)
}

// differs compares what two versions decided: the status and the outcome.
// Reasons, obligations and traces may differ between versions that agree.
func differs(a, b core.Output) bool {
	if a.Status != b.Status {
		return true
	}
	x, _ := json.Marshal(a.Outcome)
	y, _ := json.Marshal(b.Outcome)
	return string(x) != string(y)
}

func (l *decisionLog) write(iface, caller string, input map[string]any, out core.Output, redact *core.Redaction, took time.Duration, now time.Time, shadow bool, answered *Answered, dryRun bool, ab *Applied) string {
	r := Record{ID: l.ids.Next(),
		Time: now.UTC().Format(time.RFC3339Nano), Interface: iface, Caller: caller,
		Policy: out.Trace.Policy, Version: out.Trace.Version, Bundle: out.Trace.Bundle,
		Output: out, LatencyUs: took.Microseconds(), redact: redact, Shadow: shadow, DryRun: dryRun, AdapterBehavior: ab, Answered: answered, DecidedBy: out.DecidedBy,
	}
	if l.includeInput {
		r.Input = input
	}
	l.mu.RLock()
	sent := false
	if !l.closed {
		select {
		case l.ch <- r:
			sent = true
		default:
		}
	}
	l.mu.RUnlock()
	if !sent {
		l.dropped()
	}
	return r.ID
}

// close flushes what is buffered and stops the writer. A record written
// after it is dropped. It may be called more than once.
func (l *decisionLog) close() {
	l.once.Do(func() {
		l.mu.Lock()
		l.closed = true
		close(l.ch)
		l.mu.Unlock()
	})
	<-l.done
}

// JSONLines writes each record as one JSON line.
type JSONLines struct {
	mu sync.Mutex
	W  io.Writer
}

func (j *JSONLines) Write(r Record) {
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	j.mu.Lock()
	j.W.Write(append(b, '\n'))
	j.mu.Unlock()
}

// Discard drops every record.
type Discard struct{}

func (Discard) Write(Record) {}

// MemorySink keeps records in memory; it is the in-memory adapter of the
// port, for tests.
type MemorySink struct {
	mu      sync.Mutex
	records []Record
}

func (m *MemorySink) Write(r Record) {
	m.mu.Lock()
	m.records = append(m.records, r)
	m.mu.Unlock()
}

// Records returns a copy of what was written.
func (m *MemorySink) Records() []Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Record(nil), m.records...)
}
