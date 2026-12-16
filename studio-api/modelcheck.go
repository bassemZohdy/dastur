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
	// Reason is set on an entry that names no model: a gap in the check,
	// such as a referenced policy that could not be read.
	Reason string `json:"reason,omitempty"`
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
//
// A reference that cannot be read (no such version, or a document that does
// not parse) never stops the walk: its id is returned in gaps, and the walk
// goes on with the other references. Only a store failure is an error.
func usedModels(tx Tx, active map[string]int, doc map[string]any) (used map[string]bool, gaps []string, err error) {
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
			if err != nil {
				return err
			}
			if v == nil {
				gaps = append(gaps, id)
				continue
			}
			ref, perr := core.ParseDocument(id+".json", v.Document)
			if perr != nil {
				gaps = append(gaps, id)
				continue
			}
			if err := walk(ref); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(doc); err != nil {
		return nil, nil, err
	}
	sort.Strings(gaps)
	return out, gaps, nil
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
// is a warning with the state unknown. A referenced policy that cannot be
// read is a warning with no model and a reason; the models below it are
// not checked, the others are. With modelCheck: block the first kind
// refuses with MODEL_UNHEALTHY; unknown, and a gap, never do.
//
// shown is what the caller may see: models the caller may not read the
// health of (reached through policies of namespaces outside its limits) are
// left out, and a refusal for one does not name it. full is every warning,
// for the audit entry only.
func (s *Service) modelWarnings(ctx context.Context, tx Tx, environment string, active map[string]int, doc map[string]any) (shown, full []ModelWarning, err error) {
	used, gaps, err := usedModels(tx, active, doc)
	if err != nil {
		return nil, nil, err
	}
	var out []ModelWarning
	if len(used) > 0 {
		reports, ok := ctx.Value(reportsKey{}).([]runtimeModels)
		if !ok {
			return nil, nil, fmt.Errorf("the model reports were not read before the transaction")
		}
		health := s.modelHealthWith(reports, func(env string) *ModelCheck { return checkIn(tx, env) })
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
			out = append(out, w)
		}
	}
	for _, id := range gaps {
		out = append(out, ModelWarning{State: ModelUnknown, Reason: "a referenced policy could not be read: " + id})
	}
	if len(out) == 0 {
		return nil, nil, nil
	}
	visible, e := s.visibleModelsIn(tx, identityOf(ctx))
	if e != nil {
		return nil, nil, e
	}
	var blocking []string
	hiddenBlocking := false
	for _, w := range out {
		if w.Model != "" && visible != nil && !visible[w.Model] {
			if w.State != ModelUnknown {
				hiddenBlocking = true
			}
			continue
		}
		if w.Model != "" && w.State != ModelUnknown {
			blocking = append(blocking, fmt.Sprintf("%s (%s)", w.Model, w.State))
		}
		if w.Model == "" {
			w.Reason = genericGapReason(w, visible != nil)
		}
		shown = append(shown, w)
	}
	if (len(blocking) > 0 || hiddenBlocking) && s.modelCheck(environment) == ModelCheckBlock {
		var what []string
		if len(blocking) > 0 {
			what = append(what, "the model "+strings.Join(blocking, ", ")+" is not healthy there")
		}
		if hiddenBlocking {
			what = append(what, "a model used through a policy you cannot read is unhealthy")
		}
		e := errf(CodeModelUnhealthy, "%s is set to block, and %s; fix it, or set studio.modelCheck to warn", environment, strings.Join(what, ", and "))
		e.Details = map[string]any{"environment": environment, "modelWarnings": shown}
		return nil, nil, e
	}
	return shown, out, nil
}

// warningDetails is the audit form of the warnings.
func warningDetails(w []ModelWarning) []map[string]any {
	out := make([]map[string]any, 0, len(w))
	for _, x := range w {
		m := map[string]any{"model": x.Model, "state": x.State, "nodes": x.Nodes}
		if x.Reason != "" {
			m["reason"] = x.Reason
		}
		out = append(out, m)
	}
	return out
}

// genericGapReason is the reason of a gap as the caller may see it: a caller
// limited to some namespaces is not told the id of a policy it may not read;
// the audit entry keeps the full reason.
func genericGapReason(w ModelWarning, limited bool) string {
	if limited {
		return "a policy used through a policy you reach could not be read"
	}
	return w.Reason
}
