package verdict

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// Model health (ADR-048). Verdict keeps a small record per evaluator or
// model, from the outcomes of the calls the leaves make, and reports it in
// a capped header on the bundle request. It is observed only: nothing in
// the decision path reads it.

const (
	headerModels = "X-Verdict-Models" // JSON: the compact health of each model, at most 2048 bytes
	headerProbe  = "X-Dastur-Probe"   // on the answer of Studio: a token asking for a probe of each bound model (FEAT-022.5)

	maxModelReportBytes  = 2048
	maxModelReportModels = 20
	healthWindow         = 20  // calls the failure ratio is taken over
	degradedAbove        = 0.2 // failure ratio above which a model is degraded
	maxModelText         = 64  // bytes of a name or identity in the report
)

// The states of a model on a node.
const (
	stateHealthy     = "healthy"
	stateDegraded    = "degraded"
	stateUnreachable = "unreachable"
	stateUnbound     = "unbound"
	stateUnknown     = "unknown"
	stateDrifted     = "drifted"
)

// probeTimeout bounds the probe of one model.
var probeTimeout = 5 * time.Second

// prober is what an evaluator that can be checked without a decision has.
type prober interface {
	Probe(ctx context.Context) error
}

// validProbeToken is a token Studio made: lowercase hex, at most 64 bytes.
func validProbeToken(t string) bool {
	if t == "" || len(t) > 64 {
		return false
	}
	for i := 0; i < len(t); i++ {
		if c := t[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// noteProbe is told the token the answer of Studio carried (empty when
// none), and at every poll. A token that is new starts a probe round in the
// background; it never waits for the round, so neither the poll nor a
// decision is held up. A round is run for a token once, and one round runs
// at a time: a token that comes while a round is running is picked up by a
// later poll. With verdict.evaluators.probe.interval above 0 a round also
// starts when that time has passed since the last one.
func (r *Runtime) noteProbe(token string) {
	h := r.health
	if h == nil {
		return
	}
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	h.mu.Lock()
	if h.probing {
		h.mu.Unlock()
		return
	}
	switch {
	case validProbeToken(token) && token != h.lastToken:
		h.lastToken = token
	case h.probeEvery > 0 && now.Sub(h.lastRound) >= h.probeEvery:
		token = "" // periodic: nothing to echo
	default:
		h.mu.Unlock()
		return
	}
	h.probing, h.lastRound = true, now
	h.mu.Unlock()
	go r.probeRound(token)
}

// probeRound probes every bound model that can be probed, all at once, each
// with probeTimeout, and records what each found. A probe that fails or
// does not answer in time is a failed probe: the model is unreachable.
func (r *Runtime) probeRound(token string) {
	h := r.health
	bound, _, disabled := r.modelNames()
	reg, _ := r.loadOptions.Compile.Evaluators.(interface {
		Evaluator(string) (evaluator.Evaluator, bool)
	})
	var wg sync.WaitGroup
	for name, isBound := range bound {
		if !isBound || disabled[name] || reg == nil {
			continue
		}
		e, ok := reg.Evaluator(name)
		if !ok {
			continue
		}
		p, ok := e.(prober)
		if !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- p.Probe(ctx) }()
			var err error
			select {
			case err = <-done:
			case <-ctx.Done():
				err = ctx.Err() // a probe that ignores its context is not waited for
			}
			h.mu.Lock()
			m := h.by[name]
			if m == nil {
				m = &modelState{Breaker: "closed"}
				h.by[name] = m
			}
			m.Probe = &probeResult{OK: err == nil, At: r.clock()}
			h.mu.Unlock()
		}()
	}
	wg.Wait()
	h.mu.Lock()
	if token != "" {
		h.echo = token
	}
	h.probing = false
	h.mu.Unlock()
}

// probeResult is what the last light probe of a model found. The probe
// itself is run on request or at verdict.evaluators.probe.interval.
type probeResult struct {
	OK bool
	At time.Time
}

// modelState is what Verdict knows of one model. LastCause is a short
// stable word and is kept for the node's own logs; it is never reported.
type modelState struct {
	Bound     bool
	Calls     uint64
	Failures  uint64
	LastCause string
	LatencyMs int
	Breaker   string // "closed" or "open"
	Identity  string // the model id the binding last reported
	Pinned    string // the model the declaration pins
	Probe     *probeResult
	LastOK    time.Time // the last call that succeeded
	Disabled  bool      // the declaration is switched off: no probe, no verdict on health

	recent uint32 // the outcome of the last calls, one bit each, 1 is a failure
	window int    // how many of them there are, at most healthWindow
}

// state is the one place that decides what a record means.
func (m *modelState) state() string {
	switch {
	case m.Disabled:
		return stateUnknown // a switched off model is not in use; it is neither probed nor judged
	case !m.Bound:
		return stateUnbound
	case m.Calls == 0 && m.Probe == nil:
		return stateUnknown
	case m.Identity != "" && m.Pinned != "" && m.Identity != m.Pinned:
		return stateDrifted
	case m.Breaker == "open" || (m.Probe != nil && !m.Probe.OK):
		return stateUnreachable
	case m.failureRatio() > degradedAbove:
		return stateDegraded
	}
	return stateHealthy
}

// settle drops a probe result that no longer counts: one that is older than
// ttl, or a failed one that a call has succeeded after. A passive success
// is newer evidence than the probe before it.
func (m *modelState) settle(now time.Time, ttl time.Duration) {
	if m.Probe == nil {
		return
	}
	if now.Sub(m.Probe.At) > ttl || (!m.Probe.OK && m.LastOK.After(m.Probe.At)) {
		m.Probe = nil
	}
}

// probeTTL is how long a probe result counts: three poll intervals, or five
// minutes when the interval is not known.
func (r *Runtime) probeTTL() time.Duration {
	if r.syncInterval > 0 {
		return 3 * r.syncInterval
	}
	return 5 * time.Minute
}

func (r *Runtime) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (m *modelState) failureRatio() float64 {
	if m.window == 0 {
		return 0
	}
	failed := 0
	for i := 0; i < m.window; i++ {
		failed += int(m.recent >> i & 1)
	}
	return float64(failed) / float64(m.window)
}

// rank orders states for the report: the ones that need a look first.
func rank(state string) int {
	switch state {
	case stateUnbound:
		return 0
	case stateDrifted:
		return 1
	case stateUnreachable:
		return 2
	case stateDegraded:
		return 3
	case stateUnknown:
		return 4
	}
	return 5
}

// modelHealth is the record of every model, by the name a policy uses.
type modelHealth struct {
	mu         sync.Mutex
	by         map[string]*modelState
	probeEvery time.Duration // verdict.evaluators.probe.interval; 0 is on request only

	// The probe round (a check from Studio, or the interval). One round at
	// a time; a token is handled once.
	probing   bool
	lastToken string // the last token a round was started for
	echo      string // the token of the last finished round, reported as "t"
	lastRound time.Time
}

func newModelHealth(probeEvery time.Duration) *modelHealth {
	return &modelHealth{by: map[string]*modelState{}, probeEvery: probeEvery}
}

// observe records the outcome of one call. Names are not trusted to be few:
// a record is kept only for a name that is bound or is in an active policy,
// which the caller ensures by only observing calls of leaves.
func (h *modelHealth) observe(name string, o evaluator.Outcome) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.by[name]
	if m == nil {
		m = &modelState{Breaker: "closed"}
		h.by[name] = m
	}
	if o.Refused {
		m.Breaker = "open"
		return
	}
	m.Calls++
	m.window = min(m.window+1, healthWindow)
	m.recent <<= 1
	m.recent &= 1<<healthWindow - 1
	if o.OK {
		m.LastOK = time.Now()
		m.Breaker = "closed"
		if o.Model != "" {
			m.Identity = o.Model
		}
	} else {
		m.Failures++
		m.recent |= 1
		m.LastCause = o.Cause
		m.Breaker = "closed"
		if o.Open {
			m.Breaker = "open"
		}
	}
	m.LatencyMs = int(o.Latency / time.Millisecond)
}

// snapshot is the record of name as it is now, with Bound and Pinned set by
// the caller from the registry and the active policies.
func (h *modelHealth) snapshot(name string) modelState {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := h.by[name]; m != nil {
		c := *m
		if m.Probe != nil {
			p := *m.Probe
			c.Probe = &p
		}
		return c
	}
	return modelState{Breaker: "closed"}
}

type reportEntry struct {
	N string `json:"n"`
	S string `json:"s"`
	C uint64 `json:"c"`
	F uint64 `json:"f"`
	L int    `json:"l"`
	I string `json:"i,omitempty"`
	P string `json:"p"`
}

// visible keeps what a header can carry: visible ASCII, at most
// maxModelText bytes.
func visible(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s) && len(b) < maxModelText; i++ {
		c := s[i]
		if c < 0x21 || c > 0x7e {
			c = '_'
		}
		b = append(b, c)
	}
	return string(b)
}

// modelNames lists the models this node knows of: the evaluators of the
// registry and the evaluators the active policies name, with the model each
// declaration pins.
func (r *Runtime) modelNames() (bound map[string]bool, pinned map[string]string, disabled map[string]bool) {
	bound, pinned, disabled = map[string]bool{}, map[string]string{}, map[string]bool{}
	if n, ok := r.loadOptions.Compile.Evaluators.(interface{ Names() map[string]string }); ok {
		for name := range n.Names() {
			bound[name] = true
		}
	}
	if b := r.svc.Bundle(); b != nil {
		for _, p := range b.Policies() {
			for _, l := range p.Leaves() {
				if _, ok := bound[l.Evaluator]; !ok {
					bound[l.Evaluator] = false
				}
				if l.Disabled {
					disabled[l.Evaluator] = true
				}
				if l.Pinned != "" {
					pinned[l.Evaluator] = l.Pinned
				}
			}
		}
	}
	return bound, pinned, disabled
}

// modelReport is the compact JSON of the health of each model, or nil when
// there is no model to report. At most 2048 bytes and 20 models, the ones
// that need a look first; "more" counts the rest. It names models and
// states only: no address, no token, no error text, no input.
func (r *Runtime) modelReport() []byte {
	if r.health == nil {
		return nil
	}
	bound, pinned, disabled := r.modelNames()
	if len(bound) == 0 {
		return nil
	}
	type item struct {
		e    reportEntry
		rank int
	}
	items := make([]item, 0, len(bound))
	for name, isBound := range bound {
		m := r.health.snapshot(name)
		m.Bound, m.Pinned, m.Disabled = isBound, pinned[name], disabled[name]
		m.settle(r.clock(), r.probeTTL())
		st := m.state()
		probe := "none"
		if m.Probe != nil && !m.Disabled {
			probe = "fail"
			if m.Probe.OK {
				probe = "ok"
			}
		}
		items = append(items, item{reportEntry{N: visible(name), S: st, C: m.Calls, F: m.Failures, L: m.LatencyMs, I: visible(m.Identity), P: probe}, rank(st)})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].rank != items[j].rank {
			return items[i].rank < items[j].rank
		}
		return items[i].e.N < items[j].e.N
	})
	r.health.mu.Lock()
	echo := r.health.echo
	r.health.mu.Unlock()
	const head = `{"m":[`
	tail := `],"more":`
	if echo != "" {
		tail = `],"t":"` + echo + `","more":`
	}
	out := []byte(head)
	kept := 0
	for _, it := range items {
		b, err := json.Marshal(it.e)
		if err != nil || kept == maxModelReportModels {
			break
		}
		// The closing part is `],"more":NNN}` at most.
		next := len(out) + len(b) + len(tail) + len(strconv.Itoa(len(items))) + 2
		if kept > 0 {
			next++
		}
		if next > maxModelReportBytes {
			break
		}
		if kept > 0 {
			out = append(out, ',')
		}
		out = append(out, b...)
		kept++
	}
	out = append(out, tail...)
	out = strconv.AppendInt(out, int64(len(items)-kept), 10)
	return append(out, '}')
}
