package verdict

import (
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

	recent uint32 // the outcome of the last calls, one bit each, 1 is a failure
	window int    // how many of them there are, at most healthWindow
}

// state is the one place that decides what a record means.
func (m *modelState) state() string {
	switch {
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
func (r *Runtime) modelNames() (bound map[string]bool, pinned map[string]string) {
	bound, pinned = map[string]bool{}, map[string]string{}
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
				if l.Pinned != "" {
					pinned[l.Evaluator] = l.Pinned
				}
			}
		}
	}
	return bound, pinned
}

// modelReport is the compact JSON of the health of each model, or nil when
// there is no model to report. At most 2048 bytes and 20 models, the ones
// that need a look first; "more" counts the rest. It names models and
// states only: no address, no token, no error text, no input.
func (r *Runtime) modelReport() []byte {
	if r.health == nil {
		return nil
	}
	bound, pinned := r.modelNames()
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
		m.Bound, m.Pinned = isBound, pinned[name]
		st := m.state()
		probe := "none"
		if m.Probe != nil {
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
	const head, tail = `{"m":[`, `],"more":`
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
