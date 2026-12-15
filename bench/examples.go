package bench

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/engine/celgo"
)

// ExamplesOptions selects the examples scenario.
type ExamplesOptions struct {
	Dir      string        // folder with *.policy.json and *.policy.tests.json
	Sizes    []int         // rules per scaled policy
	Time     time.Duration // measured time per case
	Progress io.Writer
}

// ExamplesCase is the result of one policy at one size, indexed and scanned.
type ExamplesCase struct {
	Policy    string
	Rules     int    // rules in the policy as measured
	Scaled    bool   // false: the policy as shipped
	Note      string // why a size could not be measured
	Inputs    int    // test inputs the timing loops over
	Traced    float64
	IndexedNs float64 // per decision
	ScannedNs float64
	Mismatch  string // indexed and scanned answered differently: a bug
}

// ExamplesReport is the outcome of the examples scenario.
type ExamplesReport struct {
	Cases []ExamplesCase
	Time  time.Duration
}

var eqString = regexp.MustCompile(`==\s*"([^"]*)"`)

// cloneable reports whether a rule can be cloned into rules that never match
// the inputs of the original: a conjunction (no ||) with an equality of a
// string, whose constant the clone changes.
func cloneable(r any) (map[string]any, bool) {
	m, ok := r.(map[string]any)
	if !ok {
		return nil, false
	}
	when, _ := m["when"].(string)
	if when == "" || strings.Contains(when, "||") || !eqString.MatchString(when) {
		return nil, false
	}
	return m, true
}

// Scale returns a copy of doc with n rules: clones of its cloneable rules
// with distinct ids and distinct string constants in their equalities, placed
// before the policy's own rules so that every decision passes all of them.
// ok is false when the policy cannot be scaled (not a rule set, no cloneable
// rule, or already n rules or more).
func Scale(doc map[string]any, n int) (map[string]any, bool) {
	body, _ := doc["body"].(map[string]any)
	if body == nil || body["kind"] != "ruleSet" {
		return nil, false
	}
	rules, _ := body["rules"].([]any)
	var pool []map[string]any
	for _, r := range rules {
		if m, ok := cloneable(r); ok {
			pool = append(pool, m)
		}
	}
	if len(pool) == 0 || n <= len(rules) {
		return nil, false
	}
	out := make([]any, 0, n)
	for k := 0; len(out) < n-len(rules); k++ {
		src := pool[k%len(pool)]
		c := map[string]any{}
		for key, v := range src {
			c[key] = v
		}
		c["id"] = fmt.Sprintf("%v-clone-%05d", src["id"], k)
		c["when"] = eqString.ReplaceAllString(src["when"].(string), fmt.Sprintf(`== "$1~c%d"`, k))
		out = append(out, c)
	}
	out = append(out, rules...)
	nb := map[string]any{}
	for key, v := range body {
		nb[key] = v
	}
	nb["rules"] = out
	nd := map[string]any{}
	for key, v := range doc {
		nd[key] = v
	}
	nd["body"] = nb
	return nd, true
}

// RunExamples loads the example policies and times decisions with and
// without the rule index.
func RunExamples(o ExamplesOptions) (*ExamplesReport, error) {
	if o.Time <= 0 {
		o.Time = 200 * time.Millisecond
	}
	files, err := filepath.Glob(filepath.Join(o.Dir, "*.policy.json"))
	if err != nil || len(files) == 0 {
		return nil, fmt.Errorf("no *.policy.json in %q", o.Dir)
	}
	sort.Strings(files)
	docs := map[string]map[string]any{}
	inputs := map[string][]map[string]any{}
	var ids []string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		doc, err := core.ParseDocument(f, raw)
		if err != nil {
			return nil, err
		}
		id, _ := doc["id"].(string)
		docs[id] = doc
		ids = append(ids, id)
		traw, err := os.ReadFile(strings.TrimSuffix(f, ".json") + ".tests.json")
		if err != nil {
			return nil, err
		}
		cases, err := core.ParseTestCases(f, traw)
		if err != nil {
			return nil, err
		}
		for _, c := range cases {
			inputs[id] = append(inputs[id], c.Input)
		}
	}
	rep := &ExamplesReport{Time: o.Time}
	compile := func(doc map[string]any, noIndex bool) (*core.Policy, error) {
		l := &core.Linker{
			Engines: engine.Single{Engine: celgo.MustNew()},
			Options: core.Options{NoRuleIndex: noIndex},
			Lookup: func(id string) (map[string]any, error) {
				if id == doc["id"] {
					return doc, nil
				}
				return docs[id], nil
			},
		}
		p, issues := l.Compile(doc)
		if issues.HasErrors() {
			return nil, fmt.Errorf("%v: %v", doc["id"], issues)
		}
		return p, nil
	}
	measure := func(id string, doc map[string]any, scaled bool, rules int) (ExamplesCase, error) {
		c := ExamplesCase{Policy: id, Rules: rules, Scaled: scaled, Inputs: len(inputs[id])}
		idx, err := compile(doc, false)
		if err != nil {
			return c, err
		}
		scan, err := compile(doc, true)
		if err != nil {
			return c, err
		}
		in := inputs[id]
		var traced int
		for _, x := range in {
			a, b := idx.Evaluate(x), scan.Evaluate(x)
			if !reflect.DeepEqual(a, b) && c.Mismatch == "" {
				c.Mismatch = fmt.Sprintf("indexed and scanned differ for input %v", x)
			}
			traced += len(a.Trace.Evaluated)
		}
		c.Traced = float64(traced) / float64(len(in))
		time1 := func(p *core.Policy) float64 {
			var n int
			start := time.Now()
			for time.Since(start) < o.Time || n == 0 {
				for _, x := range in {
					p.Evaluate(x)
				}
				n += len(in)
			}
			return float64(time.Since(start).Nanoseconds()) / float64(n)
		}
		time1(idx) // warm-up
		c.IndexedNs, c.ScannedNs = time1(idx), time1(scan)
		return c, nil
	}
	for _, id := range ids {
		if len(inputs[id]) == 0 {
			continue
		}
		doc := docs[id]
		body, _ := doc["body"].(map[string]any)
		base := 1
		if rules, ok := body["rules"].([]any); ok {
			base = len(rules)
		} else if rows, ok := body["rows"].([]any); ok {
			base = len(rows)
		}
		if o.Progress != nil {
			fmt.Fprintf(o.Progress, "examples: %s\n", id)
		}
		c, err := measure(id, doc, false, base)
		if err != nil {
			return nil, err
		}
		rep.Cases = append(rep.Cases, c)
		for _, n := range o.Sizes {
			sd, ok := Scale(doc, n)
			if !ok {
				continue
			}
			if o.Progress != nil {
				fmt.Fprintf(o.Progress, "examples: %s at %d rules\n", id, n)
			}
			c, err := measure(id, sd, true, n)
			if err != nil {
				return nil, err
			}
			rep.Cases = append(rep.Cases, c)
		}
	}
	return rep, nil
}

// Mismatches lists the cases where indexed and scanned evaluation differed.
func (r *ExamplesReport) Mismatches() []string {
	var out []string
	for _, c := range r.Cases {
		if c.Mismatch != "" {
			out = append(out, fmt.Sprintf("%s, %d rules: %s", c.Policy, c.Rules, c.Mismatch))
		}
	}
	return out
}

// Markdown renders the report.
func (r *ExamplesReport) Markdown(hardware string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Example policies, with and without the rule index\n\n%s\n\n", hardware)
	fmt.Fprintf(&b, "Each figure is the mean over every test input of the policy (a pass over all inputs repeated for %s per case), in process, through `core.Policy.Evaluate` with the trace built. ns/rule is ns per decision divided by the rules traced in that decision (a rule the index rules out is traced as NOT_APPLICABLE, so the count is the same with and without the index). Rows marked scaled have clones of the policy's own rules in front of its rules, with distinct ids and distinct string constants in their equalities, so that they never match the test inputs.\n\n", r.Time)
	b.WriteString("| Policy | Rules | Scaled | Rules traced | Indexed ns/decision | Scanned ns/decision | Indexed ns/rule | Scanned ns/rule | Indexed vs scanned |\n|---|---|---|---|---|---|---|---|---|\n")
	for _, c := range r.Cases {
		tr := c.Traced
		if tr < 1 {
			tr = 1
		}
		fmt.Fprintf(&b, "| %s | %d | %v | %.1f | %.0f | %.0f | %.0f | %.0f | %.2fx |\n", c.Policy, c.Rules, map[bool]string{false: "no", true: "yes"}[c.Scaled],
			c.Traced, c.IndexedNs, c.ScannedNs, c.IndexedNs/tr, c.ScannedNs/tr, c.ScannedNs/c.IndexedNs)
	}
	return b.String()
}
