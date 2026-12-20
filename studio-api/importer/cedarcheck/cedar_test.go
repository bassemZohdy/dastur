// Package cedarcheck compares the Cedar importer with cedar-go, the Cedar
// engine. It is a separate module, so cedar-go is no dependency of the
// product. Run it with: cd studio-api/importer/cedarcheck && go test ./...
package cedarcheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	cedar "github.com/cedar-policy/cedar-go"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/engine"
	"github.com/bassemZohdy/dastur/core/engine/celgo"
	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// absent marks an attribute that the request does not have.
type absent struct{}

// attrValues are the values an attribute takes in the grid: absent, a long, a
// string, a boolean, a set, and a record. The wrong types are included on purpose.
var attrValues = []any{absent{}, 5, "big", true, []any{"a"}, map[string]any{"b": 1}}

// dimension is one attribute the policy set reads: its entity and its name.
type dimension struct {
	entity, name string
}

var (
	dimRe     = regexp.MustCompile(`\b(principal|resource|context)\s*\.\s*([A-Za-z_][A-Za-z0-9_]*)`)
	hasRe     = regexp.MustCompile(`\b(principal|resource|context)\s+has\s+([A-Za-z_][A-Za-z0-9_]*)`)
	bracketRe = regexp.MustCompile(`\b(principal|resource|context)\["([^"]+)"\]`)
)

// dimensionsOf lists the attributes a policy set reads, in order of appearance.
func dimensionsOf(src string) []dimension {
	seen := map[dimension]bool{}
	var out []dimension
	add := func(d dimension) {
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	for _, re := range []*regexp.Regexp{dimRe, hasRe, bracketRe} {
		for _, m := range re.FindAllStringSubmatch(src, -1) {
			add(dimension{entity: m[1], name: m[2]})
		}
	}
	return out
}

var (
	principals = [][2]string{{"User", "alice"}, {"User", "bob"}, {"Group", "admins"}}
	actions    = []string{"read", "delete", "write"}
	resources  = [][2]string{{"Doc", "d1"}, {"Doc", "d2"}, {"Folder", "f"}}
)

// maxRequests caps the grid of one policy set. Above it the grid is a
// deterministic random sample, so the run stays bounded and repeatable.
const maxRequests = 6000

// request is one decision request: the principal, the action, the resource and the context.
type request struct {
	principal, resource [2]string
	action              string
	attrs               map[string]map[string]any // entity -> name -> value; the context is entity "context"
}

// grid enumerates the requests of a policy set. Each attribute takes every value of attrValues.
func grid(dims []dimension) []request {
	total := len(principals) * len(actions) * len(resources)
	for range dims {
		total *= len(attrValues)
	}
	pick := func(i int) request {
		r := request{attrs: map[string]map[string]any{"principal": {}, "resource": {}, "context": {}}}
		r.principal = principals[i%len(principals)]
		i /= len(principals)
		r.action = actions[i%len(actions)]
		i /= len(actions)
		r.resource = resources[i%len(resources)]
		i /= len(resources)
		for _, d := range dims {
			v := attrValues[i%len(attrValues)]
			i /= len(attrValues)
			if _, isAbsent := v.(absent); !isAbsent {
				r.attrs[d.entity][d.name] = v
			}
		}
		return r
	}
	var out []request
	if total <= maxRequests {
		for i := 0; i < total; i++ {
			out = append(out, pick(i))
		}
		return out
	}
	rng := rand.New(rand.NewSource(1))
	for n := 0; n < maxRequests; n++ {
		out = append(out, pick(rng.Intn(total)))
	}
	return out
}

// cedarValue converts a JSON-like value to a Cedar value.
func cedarValue(v any) cedar.Value {
	switch x := v.(type) {
	case int:
		return cedar.Long(int64(x))
	case string:
		return cedar.String(x)
	case bool:
		return cedar.Boolean(x)
	case []any:
		items := make([]cedar.Value, 0, len(x))
		for _, e := range x {
			items = append(items, cedarValue(e))
		}
		return cedar.NewSet(items...)
	case map[string]any:
		m := cedar.RecordMap{}
		for k, e := range x {
			m[cedar.String(k)] = cedarValue(e)
		}
		return cedar.NewRecord(m)
	}
	panic(fmt.Sprintf("no Cedar value for %T", v))
}

func cedarRecord(attrs map[string]any) cedar.Record {
	m := cedar.RecordMap{}
	for k, v := range attrs {
		m[cedar.String(k)] = cedarValue(v)
	}
	return cedar.NewRecord(m)
}

// cedarDecide asks cedar-go and returns its decision and the number of policies that errored.
func cedarDecide(ps *cedar.PolicySet, r request) (cedar.Decision, int) {
	pe := cedar.NewEntityUID(cedar.EntityType(r.principal[0]), cedar.String(r.principal[1]))
	re := cedar.NewEntityUID(cedar.EntityType(r.resource[0]), cedar.String(r.resource[1]))
	ents := cedar.EntityMap{
		pe: cedar.Entity{UID: pe, Attributes: cedarRecord(r.attrs["principal"])},
		re: cedar.Entity{UID: re, Attributes: cedarRecord(r.attrs["resource"])},
	}
	req := cedar.Request{
		Principal: pe,
		Action:    cedar.NewEntityUID("Action", cedar.String(r.action)),
		Resource:  re,
		Context:   cedarRecord(r.attrs["context"]),
	}
	d, diag := ps.IsAuthorized(ents, req)
	return d, len(diag.Errors)
}

// draftInput is the decision input of the request in the AuthZEN shape (the default mapping).
func draftInput(r request) map[string]any {
	return map[string]any{
		"subject":  map[string]any{"type": r.principal[0], "id": r.principal[1], "properties": r.attrs["principal"]},
		"action":   map[string]any{"name": r.action},
		"resource": map[string]any{"type": r.resource[0], "id": r.resource[1], "properties": r.attrs["resource"]},
		"context":  r.attrs["context"],
	}
}

// draftDecide evaluates the draft on the input of the request, as the runtime does with JSON.
func draftDecide(t *testing.T, pol *core.Policy, in map[string]any) core.Output {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var input map[string]any
	if err := dec.Decode(&input); err != nil {
		t.Fatal(err)
	}
	return pol.Evaluate(input)
}

type tally struct {
	sets, requests, errored, errAllowed, errAllowedIndeterminate, errDenied, errDeniedIndeterminate int
	failures                                                                                        int
}

func (tl *tally) fail(t *testing.T, format string, args ...any) {
	tl.failures++
	if tl.failures <= 20 {
		t.Errorf(format, args...)
	}
}

// TestCedarAgainstCedarGo translates each policy set of testdata/cedar and checks
// the draft against cedar-go on a grid of requests:
//   - when no policy errors, the draft is FIRED with the outcome Cedar decides
//     (Allow is ALLOW, Deny is DENY, and no policy applying is the default DENY)
//     and no rule is INDETERMINATE;
//   - when a policy errors, the draft is DENY, and when Cedar allowed it, the
//     draft is INDETERMINATE: the fail-closed difference of CEDAR_ERROR_SKIPPED.
func TestCedarAgainstCedarGo(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "cedar", "*.cedar"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus: %v", err)
	}
	eng := engine.Single{Engine: celgo.MustNew()}
	var tl tally
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".cedar")
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			ps, err := cedar.NewPolicySetFromBytes(name, src)
			if err != nil {
				t.Fatalf("cedar-go does not parse the file: %v", err)
			}
			res, err := importer.Cedar(src, importer.CedarMapping{PolicyID: "corpus-" + name}, importer.Options{})
			if err != nil {
				t.Fatal(err)
			}
			p := res.Policies[0]
			if p.Document == nil {
				t.Fatalf("refused: %+v", p.Refusals)
			}
			pol, issues := core.Compile(p.Document, eng, core.Options{})
			if pol == nil || issues.HasErrors() {
				t.Fatalf("the draft does not compile: %v", issues)
			}
			tl.sets++
			for _, r := range grid(dimensionsOf(string(src))) {
				tl.requests++
				checkRequest(t, &tl, ps, pol, r)
			}
		})
	}
	t.Logf("policy sets: %d, requests: %d, requests where a Cedar policy errored: %d",
		tl.sets, tl.requests, tl.errored)
	t.Logf("errored and Cedar allowed: %d (draft INDETERMINATE: %d), errored and Cedar denied: %d (draft INDETERMINATE: %d)",
		tl.errAllowed, tl.errAllowedIndeterminate, tl.errDenied, tl.errDeniedIndeterminate)
	if tl.failures > 0 {
		t.Errorf("%d requests differ from cedar-go", tl.failures)
	}
}

func checkRequest(t *testing.T, tl *tally, ps *cedar.PolicySet, pol *core.Policy, r request) {
	t.Helper()
	decision, errs := cedarDecide(ps, r)
	in := draftInput(r)
	out := draftDecide(t, pol, in)
	label := fmt.Sprintf("%v %s on %v with %s", r.principal, r.action, r.resource, describe(r.attrs))
	cedarAllow := decision == cedar.Allow
	if errs == 0 {
		want := "DENY"
		if cedarAllow {
			want = "ALLOW"
		}
		if out.Status != "FIRED" || out.Outcome != want || out.Trace.Indeterminate != nil {
			tl.fail(t, "%s: cedar-go has no error and decides %s; the draft is %s %v (indeterminate: %v)",
				label, want, out.Status, out.Outcome, out.Trace.Indeterminate)
		}
		return
	}
	tl.errored++
	indeterminate := out.Trace.Indeterminate != nil
	if out.Outcome != "DENY" {
		tl.fail(t, "%s: cedar-go errs and the draft allows (%s): a fail-open", label, out.Status)
	}
	if cedarAllow {
		tl.errAllowed++
		if indeterminate {
			tl.errAllowedIndeterminate++
		} else {
			tl.fail(t, "%s: cedar-go errs and allows; the draft must be INDETERMINATE, got %s %v", label, out.Status, out.Outcome)
		}
		return
	}
	tl.errDenied++
	if indeterminate {
		tl.errDeniedIndeterminate++
	}
}

// describe lists the attributes of a request for a message, sorted.
func describe(attrs map[string]map[string]any) string {
	var parts []string
	for _, e := range []string{"principal", "resource", "context"} {
		var keys []string
		for k := range attrs[e] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s.%s=%v", e, k, attrs[e][k]))
		}
	}
	return strings.Join(parts, " ")
}
