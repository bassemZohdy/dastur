// Package evaluator defines the evaluator-leaf interface (ADR-015,
// ADR-030, FR-1.11). A leaf is a node of a policy that is answered outside
// the policy's own rules: by an external engine, a classifier or an agent.
// It gets the input of the decision and returns what a rule returns: an
// outcome, or that it does not apply.
//
// A leaf may be slow, unavailable or not deterministic, which a rule never
// is. Core therefore calls it with a deadline that is part of the policy,
// stops calling one that keeps failing, and records in the trace which
// evaluator answered.
package evaluator

import (
	"context"
	"regexp"
	"sync"
	"sync/atomic"
	"time"
)

// InterfaceVersion is the version of this contract.
const InterfaceVersion = 1

// The types of evaluator. A policy states the type of each leaf, so that
// the rules for a type can be checked where the evaluator itself is not
// available, and a runtime refuses a leaf whose evaluator is of another
// type.
const (
	TypeEngine     = "engine"     // an external decision engine, such as OPA or a DMN service
	TypeClassifier = "classifier" // a model that labels content
	TypeAgent      = "agent"      // a model that judges; never enforcing without review (FR-6.4)
)

// Capabilities is what an evaluator reports about itself.
type Capabilities struct {
	InterfaceVersion int    `json:"interfaceVersion"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	// Deterministic: the same request always gets the same result.
	Deterministic bool   `json:"deterministic"`
	Version       string `json:"version,omitempty"`
}

// Request is one call of a leaf.
type Request struct {
	Policy  string         // the policy that holds the leaf
	Version int            // its version; 0 for a draft
	Node    string         // the id of the leaf
	Input   map[string]any // the input of the decision, as plain JSON values
	Params  map[string]any // the leaf's `params` from the policy, nil when it has none

	// For a classifier leaf with a `classify` part (FR-6.3): the text to
	// label and the labels the policy asks about. Input is then not sent:
	// a classifier gets the text and nothing else of the decision.
	Text   string
	Labels []string

	// Declaration is the declaration of the model the leaf names (the
	// bundle carries it), as plain JSON values; nil when the evaluator is
	// not declared. An adapter reads what it needs from it.
	Declaration map[string]any
}

// Result statuses. A leaf that cannot answer returns an error, not a
// status: Core turns it into INDETERMINATE.
const (
	Fired         = "FIRED"
	NotApplicable = "NOT_APPLICABLE"
)

// Result is what a leaf answers.
type Result struct {
	Status      string
	Outcome     any // for FIRED; Core checks it against the policy's outcome type
	Reason      string
	Obligations []map[string]any

	// Scores is the answer to a request with Labels: for each label a
	// score from 0 to 1. The policy's thresholds decide what a score
	// means, so Status and Outcome are not used.
	Scores map[string]float64

	// Model is the id of the model that answered, when the evaluator
	// reports it. It is recorded in the trace.
	Model string

	// Version is the version of the evaluator that answered, when its
	// protocol has a place for it. The trace records it as the leaf's
	// evaluatorVersion when it is a valid version (see CleanVersion);
	// otherwise the configured version of the evaluator is recorded. It
	// never changes the status or the outcome.
	Version string
}

// MaxVersionLength is the longest version a trace records, in characters. It
// is the maxLength of a version in both schemas, and it is long enough for a
// sha256 revision ("sha256:" and 64 hex digits).
const MaxVersionLength = 128

// VersionPattern is what a version may be, in the syntax of Go and of JSON
// Schema alike: a token of letters, digits and . _ + : -, starting with a
// letter or a digit, in which single slashes separate further tokens, so a
// served model id such as meta-llama/Llama-3.1-8B-Instruct fits. It has no
// space, no @, no "?" or "#", and no control character; a slash never comes
// first or last, and "//" never appears, so a scheme with its "//" does not
// fit, and no userinfo does. A single slash after a scheme is still a slash:
// the pattern does not know what a host is.
const VersionPattern = `^[A-Za-z0-9][A-Za-z0-9._:+-]*(/[A-Za-z0-9][A-Za-z0-9._:+-]*)*$`

// versionPattern is VersionPattern, compiled.
var versionPattern = regexp.MustCompile(VersionPattern)

// CleanVersion returns v when it is a valid version, and "" otherwise. A
// version that is reported by an evaluator is untrusted text: a value that
// does not fit is refused, not repaired, and the decision does not fail.
func CleanVersion(v string) string {
	if len(v) > MaxVersionLength || !versionPattern.MatchString(v) {
		return ""
	}
	return v
}

// Evaluator answers leaves. Evaluate must be safe for concurrent use and
// must return when ctx ends.
type Evaluator interface {
	Capabilities() Capabilities
	Evaluate(ctx context.Context, req Request) (Result, error)
}

// ParamChecker is implemented by an evaluator that can tell, when a policy
// is loaded, that a leaf's params are not ones it can work with.
type ParamChecker interface {
	CheckParams(params map[string]any) error
}

// Resolver finds an evaluator by the name a policy uses for it.
type Resolver interface {
	Evaluator(name string) (Evaluator, bool)
}

// Outcome is what one call of an evaluator came to, for whoever watches the
// health of evaluators. It carries no input, no output and no error text.
type Outcome struct {
	OK      bool
	Refused bool          // not asked: its circuit was open
	Cause   string        // a short stable word for a failure: "timeout", "error"
	Latency time.Duration // of the call; zero when it was not asked
	Model   string        // Result.Model of an answer
	Open    bool          // the leaf's circuit is open after this call
}

// Observer is a Resolver that is told how each call went. It only watches:
// what it does cannot change an answer.
type Observer interface {
	Observe(name string, o Outcome)
}

// Registry is a Resolver that evaluators are added to.
type Registry struct {
	mu sync.RWMutex
	by map[string]Evaluator

	obs atomic.Pointer[func(string, Outcome)]
}

// OnCall sets the function that is told the outcome of each call; nil
// removes it. It is kept when the evaluators are replaced.
func (r *Registry) OnCall(f func(name string, o Outcome)) {
	if f == nil {
		r.obs.Store(nil)
		return
	}
	r.obs.Store(&f)
}

// Observe implements Observer.
func (r *Registry) Observe(name string, o Outcome) {
	if f := r.obs.Load(); f != nil {
		(*f)(name, o)
	}
}

// NewRegistry returns a registry that holds the given evaluators under
// the names they report.
func NewRegistry(evaluators ...Evaluator) *Registry {
	r := &Registry{by: map[string]Evaluator{}}
	for _, e := range evaluators {
		r.Register(e)
	}
	return r
}

// Register adds an evaluator, replacing one of the same name.
func (r *Registry) Register(e Evaluator) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.by[e.Capabilities().Name] = e
}

// Replace swaps the evaluators of r for those of next, atomically: a
// concurrent Evaluator(name) sees all the old ones or all the new ones. A
// call already in flight keeps the evaluator it was given. next is not
// changed, and its evaluators are shared with r afterwards.
func (r *Registry) Replace(next *Registry) {
	next.mu.RLock()
	by := make(map[string]Evaluator, len(next.by))
	for name, e := range next.by {
		by[name] = e
	}
	next.mu.RUnlock()
	r.mu.Lock()
	r.by = by
	r.mu.Unlock()
}

// Evaluator implements Resolver.
func (r *Registry) Evaluator(name string) (Evaluator, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.by[name]
	return e, ok
}

// Names lists the registered evaluators with their types.
func (r *Registry) Names() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := map[string]string{}
	for name, e := range r.by {
		out[name] = e.Capabilities().Type
	}
	return out
}
