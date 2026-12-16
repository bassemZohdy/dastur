package studio

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bassemZohdy/dastur/core"
)

// ---- model health (FEAT-022.2, ADR-048) -----------------------------------

// HeaderModels is the header a runtime reports the health of its models
// in on the bundle poll: {"m":[{"n","s","c","f","l","i","p"}],"more":N}.
// Names and states only. It is observed, never read by a decision.
const HeaderModels = "X-Verdict-Models"

const (
	maxModelsHeader      = 2048 // bytes of the header; a longer one is dropped whole
	maxModelsPerInstance = 20
	maxModelText         = 64      // bytes of a name or a model identity
	maxModelLatencyMs    = 3600000 // an hour; more is not a latency
)

// The states of a model on a node, and in an environment.
const (
	ModelHealthy     = "healthy"
	ModelDegraded    = "degraded"
	ModelUnreachable = "unreachable"
	ModelUnbound     = "unbound"
	ModelUnknown     = "unknown"
	ModelDrifted     = "drifted"
)

// modelSeverity orders the six states; the highest is the headline of an
// environment. A report that is missing or stale is unknown.
var modelSeverity = map[string]int{
	ModelHealthy: 0, ModelUnknown: 1, ModelDegraded: 2, ModelUnreachable: 3, ModelDrifted: 4, ModelUnbound: 5,
}

// ModelReport is what one node says of one model.
type ModelReport struct {
	Name      string `json:"name"`
	State     string `json:"state"`
	Calls     uint64 `json:"calls,omitempty"`
	Failures  uint64 `json:"failures,omitempty"`
	LatencyMs int    `json:"latencyMs,omitempty"`
	Identity  string `json:"identity,omitempty"` // the model id that last answered
	Probe     string `json:"probe,omitempty"`    // ok, fail or none
	Token     string `json:"token,omitempty"`    // the check request the node echoed, when it did
}

// parseModelsHeader reads the header a node reports its models in. The
// header comes from whoever holds the bundle key, so every entry is
// checked: one that is malformed, names a state outside the six or repeats
// a name is dropped; text loses its control characters and is bounded; at
// most maxModelsPerInstance are kept. Anything that is not a well formed
// report as a whole gives nil. It never fails.
func parseModelsHeader(header string) []ModelReport {
	if header == "" || len(header) > maxModelsHeader {
		return nil
	}
	var in struct {
		M []json.RawMessage `json:"m"`
		T string            `json:"t"`
	}
	if json.Unmarshal([]byte(header), &in) != nil {
		return nil
	}
	if !validCheckToken(in.T) {
		in.T = "" // a node that echoes no token, or a malformed one, answered no check
	}
	var out []ModelReport
	seen := map[string]bool{}
	for _, raw := range in.M {
		if len(out) == maxModelsPerInstance {
			break
		}
		var e struct {
			N string `json:"n"`
			S string `json:"s"`
			C *int64 `json:"c"`
			F *int64 `json:"f"`
			L *int64 `json:"l"`
			I string `json:"i"`
			P string `json:"p"`
		}
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		if _, ok := modelSeverity[e.S]; !ok {
			continue
		}
		name := cleanText(e.N)
		if name == "" || seen[name] || (e.C != nil && *e.C < 0) || (e.F != nil && *e.F < 0) {
			continue
		}
		seen[name] = true
		r := ModelReport{Name: name, State: e.S, Identity: cleanText(e.I), Probe: "none", Token: in.T}
		if e.C != nil {
			r.Calls = uint64(*e.C)
		}
		if e.F != nil {
			r.Failures = uint64(*e.F)
		}
		if e.L != nil && *e.L > 0 && *e.L <= maxModelLatencyMs {
			r.LatencyMs = int(*e.L)
		}
		if e.P == "ok" || e.P == "fail" {
			r.Probe = e.P
		}
		out = append(out, r)
	}
	return out
}

// cleanText drops control characters and invalid UTF-8 and cuts the text
// to maxModelText bytes at a character boundary.
func cleanText(s string) string {
	s = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || c == utf8.RuneError || c == ' ' || c == ' ' {
			return -1
		}
		return c
	}, s)
	s = strings.TrimSpace(s)
	if len(s) > maxModelText {
		s = s[:maxModelText]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

// runtimeModels is the report of one instance, with when it came.
type runtimeModels struct {
	Instance    string
	Environment string
	Reported    time.Time
	PollSeconds int // the interval the instance said; 0 when it did not
	Models      []ModelReport
}

// ModelHealth is one model in one environment, over the instances that
// report it.
type ModelHealth struct {
	Name        string         `json:"name"`
	Environment string         `json:"environment"`
	State       string         `json:"state"`             // the worst state of any instance
	Nodes       map[string]int `json:"nodes"`             // instances per state
	Drift       []string       `json:"drifted,omitempty"` // the instances whose model is not the pinned one
	Reported    time.Time      `json:"reported"`          // the latest report
	// Checked: a node answered the latest check request of the environment
	// (FEAT-022.5); CheckedAt is when that request was made and
	// CheckedNodes how many nodes answered it.
	Checked      bool       `json:"checked"`
	CheckedAt    *time.Time `json:"checkedAt,omitempty"`
	CheckedNodes int        `json:"checkedNodes,omitempty"`

	tokens map[string]int // nodes by the token they echoed
}

// aggregate folds the reports of the instances into one entry for each
// model and environment, sorted by name and environment. The worst state
// wins; a report older than three poll intervals counts as unknown whatever
// it said (pollSeconds is the interval for an instance that did not say
// its own). Environments are never mixed.
func aggregate(reports []runtimeModels, now time.Time, pollSeconds int) []ModelHealth {
	type key struct{ name, env string }
	by := map[key]*ModelHealth{}
	for _, r := range reports {
		interval := r.PollSeconds
		if interval <= 0 {
			interval = pollSeconds
		}
		quiet := 3 * time.Duration(interval) * time.Second
		if quiet < 30*time.Second {
			quiet = 30 * time.Second
		}
		stale := now.Sub(r.Reported) > quiet
		for _, m := range r.Models {
			k := key{m.Name, r.Environment}
			h := by[k]
			if h == nil {
				h = &ModelHealth{Name: m.Name, Environment: r.Environment, State: ModelHealthy, Nodes: map[string]int{}}
				by[k] = h
			}
			state := m.State
			if stale {
				state = ModelUnknown
			}
			h.Nodes[state]++
			if m.Token != "" && !stale {
				if h.tokens == nil {
					h.tokens = map[string]int{}
				}
				h.tokens[m.Token]++
			}
			if modelSeverity[state] > modelSeverity[h.State] {
				h.State = state
			}
			if state == ModelDrifted {
				h.Drift = append(h.Drift, r.Instance)
			}
			if r.Reported.After(h.Reported) {
				h.Reported = r.Reported
			}
		}
	}
	out := make([]ModelHealth, 0, len(by))
	for _, h := range by {
		sort.Strings(h.Drift)
		out = append(out, *h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Environment < out[j].Environment
	})
	return out
}

// modelHealth is the aggregate over what the instances reported within
// the retention of the fleet view. Reports of instances that stopped are
// forgotten as the fleet view forgets them.
func (s *Service) modelHealth(ctx context.Context) ([]ModelHealth, *Error) {
	return s.modelHealthWith(ctx, func(env string) *ModelCheck { return s.latestCheck(ctx, env) })
}

// modelHealthWith is modelHealth with the way the latest check request of
// an environment is read: inside a transaction that is already open it must
// be read through that transaction, since a second one would wait for it.
func (s *Service) modelHealthWith(ctx context.Context, latest func(env string) *ModelCheck) ([]ModelHealth, *Error) {
	now := s.now()
	if err := s.Store.ForgetRuntimes(ctx, now.Add(-fleetRetention)); err != nil {
		return nil, internal(err)
	}
	all, err := s.Store.Runtimes(ctx)
	if err != nil {
		return nil, internal(err)
	}
	reports := make([]runtimeModels, 0, len(all))
	for _, r := range all {
		if len(r.Models) > 0 {
			reports = append(reports, runtimeModels{Instance: r.ID, Environment: r.Environment, Reported: r.LastSeen, PollSeconds: r.PollSeconds, Models: r.Models})
		}
	}
	out := aggregate(reports, now, 0)
	checks := map[string]*ModelCheck{}
	for i := range out {
		env := out[i].Environment
		c, seen := checks[env]
		if !seen {
			c = latest(env)
			checks[env] = c
		}
		if c != nil && out[i].tokens[c.Token] > 0 {
			at := c.At
			out[i].Checked, out[i].CheckedAt, out[i].CheckedNodes = true, &at, out[i].tokens[c.Token]
		}
	}
	return out, nil
}

// visibleModels is the set of models the caller may see the health of, or
// nil for all of them: a caller whose read is limited to namespaces sees
// the models that policies of those namespaces use, in a draft or in any
// version.
func (s *Service) visibleModels(ctx context.Context, id Identity) (map[string]bool, *Error) {
	if id.CanEverywhere(PermRead) {
		return nil, nil
	}
	var out map[string]bool
	err := s.Store.View(ctx, func(tx Tx) error {
		var err error
		out, err = visibleModelsOf(tx, id)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// visibleModelsIn is visibleModels inside a transaction already open.
func (s *Service) visibleModelsIn(tx Tx, id Identity) (map[string]bool, *Error) {
	out, err := visibleModelsOf(tx, id)
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

func visibleModelsOf(tx Tx, id Identity) (map[string]bool, error) {
	if id.CanEverywhere(PermRead) {
		return nil, nil
	}
	out := map[string]bool{}
	{
		ids, err := tx.PolicyIDs()
		if err != nil {
			return nil, err
		}
		add := func(doc []byte) {
			if !id.CanIn(PermRead, namespaceOfDocument(doc)) {
				return
			}
			parsed, err := core.ParseDocument("policy.json", doc)
			if err != nil {
				return
			}
			for _, l := range evaluatorLeaves(parsed["body"], "/body") {
				out[l.name] = true
			}
		}
		for _, pid := range ids {
			draft, err := tx.Draft(pid)
			if err != nil {
				return nil, err
			}
			if draft != nil {
				add(draft.Document)
			}
			versions, err := tx.Versions(pid)
			if err != nil {
				return nil, err
			}
			// The namespace of a policy is that of its first version.
			for _, v := range versions {
				add(v.Document)
			}
		}
	}
	return out, nil
}

// ModelHealthOf is the health of one model in every environment that
// reports it. A model the caller may not see is as one that does not
// exist.
func (s *Service) ModelHealthOf(ctx context.Context, name string) ([]ModelHealth, *Error) {
	all, e := s.modelHealth(ctx)
	if e != nil {
		return nil, e
	}
	visible, e := s.visibleModels(ctx, identityOf(ctx))
	if e != nil {
		return nil, e
	}
	out := []ModelHealth{}
	for _, h := range all {
		if h.Name == name {
			out = append(out, h)
		}
	}
	allowed := visible == nil || visible[name]
	if allowed && len(out) == 0 {
		if _, e := s.GetModel(ctx, name); e != nil {
			return nil, e
		}
	}
	if !allowed {
		return nil, errf(CodeNotFound, "there is no model '%s'", name)
	}
	return out, nil
}

// EnvironmentModels is the health of the models in one environment.
func (s *Service) EnvironmentModels(ctx context.Context, env string) ([]ModelHealth, *Error) {
	found := false
	for _, e := range s.environments() {
		found = found || e == env
	}
	if !found {
		return nil, errf(CodeNotFound, "'%s' is not an environment of this Studio", env)
	}
	all, e := s.modelHealth(ctx)
	if e != nil {
		return nil, e
	}
	visible, e := s.visibleModels(ctx, identityOf(ctx))
	if e != nil {
		return nil, e
	}
	out := []ModelHealth{}
	for _, h := range all {
		if h.Environment == env && (visible == nil || visible[h.Name]) {
			out = append(out, h)
		}
	}
	return out, nil
}

func (s *Service) modelHealthRoutes(api func(string, string, func(http.ResponseWriter, *http.Request) (int, any, *Error))) {
	s.modelCheckRoutes(api)
	api("GET /v1/models/{name}/health", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		name := r.PathValue("name")
		if !validID(name) {
			return 0, nil, errf(CodeNotFound, "there is no model '%s'", name)
		}
		list, e := s.ModelHealthOf(r.Context(), name)
		return 200, map[string]any{"model": name, "environments": list}, e
	})
	api("GET /v1/environments/{environment}/models", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		env := r.PathValue("environment")
		list, e := s.EnvironmentModels(r.Context(), env)
		return 200, map[string]any{"environment": env, "models": list}, e
	})
}
