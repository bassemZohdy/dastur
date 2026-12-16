package studio

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/bassemZohdy/dastur/core"
)

// ---- the publish-time check on models (FEAT-022.3) ------------------------

// CodeModelUnhealthy refuses a publish or a promotion into an environment
// whose modelCheck is block, when a model the policy uses is unbound,
// unreachable, degraded or drifted on a node there.
const CodeModelUnhealthy = "MODEL_UNHEALTHY"

// ModelCheck settings of an environment.
const (
	ModelCheckWarn  = "warn"
	ModelCheckBlock = "block"
)

// ModelWarning is a model that a policy uses and that is not healthy in the
// environment it goes to. State is the worst state any node reports (or
// unknown when no node does), Nodes how many nodes are in each state.
type ModelWarning struct {
	Model string         `json:"model"`
	State string         `json:"state"`
	Nodes map[string]int `json:"nodes,omitempty"`
}

// ParseModelChecks reads studio.modelCheck: environment=warn|block entries
// separated by commas. An environment that is not listed warns.
func ParseModelChecks(setting string, environments []string) (map[string]string, error) {
	out := map[string]string{}
	for _, entry := range strings.Split(setting, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		env, value, ok := strings.Cut(entry, "=")
		env, value = strings.TrimSpace(env), strings.TrimSpace(value)
		if !ok || (value != ModelCheckWarn && value != ModelCheckBlock) {
			return nil, fmt.Errorf("'%s' is not environment=warn or environment=block", entry)
		}
		if !slices.Contains(environments, env) {
			return nil, fmt.Errorf("'%s' is not an environment of this Studio; the environments are: %s", env, strings.Join(environments, ", "))
		}
		if _, twice := out[env]; twice {
			return nil, fmt.Errorf("environment '%s' is listed twice", env)
		}
		out[env] = value
	}
	return out, nil
}

// modelCheck is the setting of an environment: warn unless block is set.
func (s *Service) modelCheck(environment string) string {
	if s.ModelChecks[environment] == ModelCheckBlock {
		return ModelCheckBlock
	}
	return ModelCheckWarn
}

// usedModels is the set of models a policy uses: its own evaluator leaves
// and those of the policies it refers to, to any depth, as they are active
// in the environment (active, with the changed policy's own document).
func usedModels(tx Tx, active map[string]int, doc map[string]any) (map[string]bool, error) {
	out := map[string]bool{}
	seen := map[string]bool{}
	var walk func(doc map[string]any) error
	walk = func(doc map[string]any) error {
		for _, l := range evaluatorLeaves(doc["body"], "/body") {
			out[l.name] = true
		}
		for _, id := range referencedPolicies(doc["body"], nil) {
			if seen[id] || active[id] == 0 {
				continue
			}
			seen[id] = true
			v, err := tx.Version(id, active[id])
			if err != nil || v == nil {
				return err
			}
			ref, err := core.ParseDocument(id+".json", v.Document)
			if err != nil {
				continue
			}
			if err := walk(ref); err != nil {
				return err
			}
		}
		return nil
	}
	return out, walk(doc)
}

// referencedPolicies lists the ids of the policies a body refers to.
func referencedPolicies(v any, acc []string) []string {
	switch n := v.(type) {
	case map[string]any:
		if k, _ := n["kind"].(string); k == "policy" {
			if id, _ := n["policy"].(string); id != "" {
				acc = append(acc, id)
			}
		}
		for k, c := range n {
			if k != "params" {
				acc = referencedPolicies(c, acc)
			}
		}
	case []any:
		for _, c := range n {
			acc = referencedPolicies(c, acc)
		}
	}
	return acc
}

// modelWarnings looks up the health in the environment of every model the
// policy uses. A model that is unbound, unreachable, degraded or drifted on
// any node is a warning; one that no node reports on, or only stale reports,
// is a warning with the state unknown. With modelCheck: block the first kind
// refuses with MODEL_UNHEALTHY and names the model; unknown never does.
func (s *Service) modelWarnings(ctx context.Context, tx Tx, environment string, active map[string]int, doc map[string]any) ([]ModelWarning, error) {
	used, err := usedModels(tx, active, doc)
	if err != nil {
		return nil, err
	}
	if len(used) == 0 {
		return nil, nil
	}
	health, e := s.modelHealth(ctx)
	if e != nil {
		return nil, e
	}
	byModel := map[string]ModelHealth{}
	for _, h := range health {
		if h.Environment == environment {
			byModel[h.Name] = h
		}
	}
	names := make([]string, 0, len(used))
	for n := range used {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []ModelWarning
	var blocking []string
	for _, n := range names {
		h, reported := byModel[n]
		w := ModelWarning{Model: n, State: ModelUnknown, Nodes: h.Nodes}
		bad := false
		for state, count := range h.Nodes {
			if count == 0 || state == ModelHealthy {
				continue
			}
			bad = true
			if modelSeverity[state] > modelSeverity[w.State] || (w.State == ModelUnknown && state != ModelUnknown) {
				w.State = state
			}
		}
		if reported && !bad {
			continue // every node that reports it says healthy
		}
		if w.State != ModelUnknown {
			blocking = append(blocking, fmt.Sprintf("%s (%s)", n, w.State))
		}
		out = append(out, w)
	}
	if len(blocking) > 0 && s.modelCheck(environment) == ModelCheckBlock {
		e := errf(CodeModelUnhealthy, "%s is set to block, and the model %s is not healthy there; fix it, or set studio.modelCheck to warn", environment, strings.Join(blocking, ", "))
		e.Details = map[string]any{"environment": environment, "modelWarnings": out}
		return nil, e
	}
	return out, nil
}

// warningDetails is the audit form of the warnings.
func warningDetails(w []ModelWarning) []map[string]any {
	out := make([]map[string]any, 0, len(w))
	for _, x := range w {
		out = append(out, map[string]any{"model": x.Model, "state": x.State, "nodes": x.Nodes})
	}
	return out
}
