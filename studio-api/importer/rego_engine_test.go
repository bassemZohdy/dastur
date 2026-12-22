package importer_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// regoOrdering is one ordering comparison of a corpus module, written by hand
// as the oracle of its INDETERMINATE answers: the input path it orders and
// the JSON kind of its literal, number or string.
type regoOrdering struct {
	path []string
	kind string
}

// regoOrderings lists the ordering comparisons of each corpus module that has
// one. A draft is INDETERMINATE only when an input value on one of these paths
// has another JSON kind than the literal (Rego orders it, the draft cannot).
var regoOrderings = map[string][]regoOrdering{
	"compare.rego": {{[]string{"n"}, "number"}},
	"chain.rego":   {{[]string{"n"}, "number"}},
	"order.rego":   {{[]string{"age"}, "number"}, {[]string{"name"}, "string"}},
	"numbers.rego": {{[]string{"v"}, "number"}},
}

// regoGrid is the JSON text of the values each input key takes in the grid.
// A key is also left out, which is the missing case.
var regoGrid = []string{
	`null`, `true`, `false`, `0`, `1`, `1.0`, `2`, `2.5`, `-3`, `9`, `10`, `10.5`, `100`, `0.5`, `1.5`,
	`""`, `"a"`, `"m"`, `"x"`, `"18"`, `"a\tb"`, `"1.0"`,
	`[]`, `["x"]`, `[1]`,
	`{}`, `{"role": "x"}`, `{"role": ["role"]}`, `{"active": true}`, `{"n": 1}`, `{"h": true}`, `{"c": 1}`,
	`{"n": "x", "h": false}`, `{"role": "admin"}`, `{"n": 1.0}`,
}

// regoDiffCounts is what the differential test counts for a module or the corpus.
type regoDiffCounts struct {
	modules, units, refused, comparisons, matched, indeterminate, undefined, truth, falsity int
}

// regoPackage is the package name of a module.
var regoPackage = regexp.MustCompile(`(?m)^package ([A-Za-z0-9_.]+)`)

// TestRegoAgainstOPA compares every translated unit of the corpus with Open
// Policy Agent, on a generated grid of inputs. The answers must agree on
// undefined, true and false, except that the draft may be INDETERMINATE for
// an input with a value of another kind on an ordering path (the documented
// difference, spec/import-rego.md). OPA is DASTUR_TEST_OPA or opa on the PATH;
// without one the test is skipped. A named binary that cannot run fails.
func TestRegoAgainstOPA(t *testing.T) {
	bin := os.Getenv("DASTUR_TEST_OPA")
	if bin == "" {
		found, err := exec.LookPath("opa")
		if err != nil {
			t.Skip("no opa binary: set DASTUR_TEST_OPA or put opa on the PATH")
		}
		bin = found
	}
	if out, err := exec.Command(bin, "version").CombinedOutput(); err != nil {
		t.Fatalf("the opa binary %s does not run: %v: %s", bin, err, out)
	}
	files, err := filepath.Glob(filepath.Join("testdata", "rego", "diff", "*.rego"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus under testdata/rego/diff: %v", err)
	}
	var total regoDiffCounts
	for _, f := range files {
		c := regoDifferential(t, bin, f)
		total.modules++
		total.units += c.units
		total.refused += c.refused
		total.comparisons += c.comparisons
		total.matched += c.matched
		total.indeterminate += c.indeterminate
		total.undefined += c.undefined
		total.truth += c.truth
		total.falsity += c.falsity
	}
	t.Logf("rego differential against %s: modules=%d units=%d refused=%d comparisons=%d matched=%d INDETERMINATE(explained by an ordering on another type)=%d",
		bin, total.modules, total.units, total.refused, total.comparisons, total.matched, total.indeterminate)
	t.Logf("opa answers over the compared inputs: undefined=%d true=%d false=%d", total.undefined, total.truth, total.falsity)
}

// regoDifferential runs one module: one opa eval for all its translated units
// and all the grid inputs, then one comparison per unit and input.
func regoDifferential(t *testing.T, bin, file string) regoDiffCounts {
	t.Helper()
	var c regoDiffCounts
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(file)
	pkg := regoPackage.FindSubmatch(src)
	if pkg == nil {
		t.Fatalf("%s: no package", name)
	}
	res, err := importer.Rego(src, importer.Options{})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	type unit struct {
		name string
		pol  *core.Policy
	}
	var units []unit
	var keys []string
	for _, p := range res.Policies {
		c.units++
		if p.Document == nil {
			c.refused++
			continue
		}
		units = append(units, unit{strings.TrimPrefix(p.Source, string(pkg[1])+"."), compile(t, p.Document)})
		if len(keys) == 0 {
			keys = inputKeys(p.Document)
		}
	}
	if len(units) == 0 {
		return c
	}
	c.modules = 1
	cases := regoGridCases(keys)
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "module.rego"), src)
	mustWrite(t, filepath.Join(dir, "dastur_cases.json"), []byte(casesDocument(cases)))
	names := make([]string, 0, len(units))
	for _, u := range units {
		names = append(names, strconv.Quote(u.name))
	}
	harness := fmt.Sprintf(`package harness

results[unit][i] := x if {
	some unit in [%s]
	some i, inp in data.dastur_cases
	x := data.%s[unit] with input as inp
}
`, strings.Join(names, ", "), string(pkg[1]))
	mustWrite(t, filepath.Join(dir, "harness.rego"), []byte(harness))
	answers := regoOPAAnswers(t, bin, dir)
	orderings := regoOrderings[name]
	for _, u := range units {
		for i, text := range cases {
			c.comparisons++
			want, defined := answers[u.name][strconv.Itoa(i)]
			out := decide(t, u.pol, text)
			compareAnswer(t, &c, name+" "+u.name+" "+text, out, want, defined, orderings, text)
		}
	}
	return c
}

// compareAnswer checks one answer of the draft against OPA and counts it.
// An INDETERMINATE draft must be explained by an ordering on another kind.
func compareAnswer(t *testing.T, c *regoDiffCounts, where string, out core.Output, want, defined bool, orderings []regoOrdering, text string) {
	t.Helper()
	switch {
	case !defined:
		c.undefined++
	case want:
		c.truth++
	default:
		c.falsity++
	}
	switch out.Status {
	case core.NotApplicable:
		if defined {
			t.Errorf("%s: the draft is NOT_APPLICABLE and OPA answers %v", where, want)
			return
		}
		c.matched++
	case core.Fired:
		got, ok := out.Outcome.(bool)
		if !defined || !ok || got != want {
			t.Errorf("%s: the draft answers %v and OPA answers %v (defined %v)", where, out.Outcome, want, defined)
			return
		}
		c.matched++
	case core.Indeterminate:
		if !regoExplains(orderings, decodeCase(t, text)) {
			t.Errorf("%s: the draft is INDETERMINATE with no ordering on another kind in the input (OPA %v, defined %v)", where, want, defined)
			return
		}
		c.indeterminate++
	default:
		t.Errorf("%s: unexpected status %s", where, out.Status)
	}
}

// regoExplains is true when an input value on an ordering path has another kind than the literal.
func regoExplains(orderings []regoOrdering, input map[string]any) bool {
	for _, o := range orderings {
		v, ok := regoLookup(input, o.path)
		if !ok {
			continue
		}
		_, isNumber := v.(json.Number)
		_, isString := v.(string)
		if (o.kind == "number" && !isNumber) || (o.kind == "string" && !isString) {
			return true
		}
	}
	return false
}

// regoLookup walks the path through nested objects of a decoded input.
func regoLookup(input map[string]any, path []string) (any, bool) {
	var cur any = input
	for _, k := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[k]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// decodeCase reads one input the way decide does, with numbers kept as json.Number.
func decodeCase(t *testing.T, text string) map[string]any {
	t.Helper()
	var in map[string]any
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(&in); err != nil {
		t.Fatalf("input %s: %v", text, err)
	}
	return in
}

// regoOPAAnswers evaluates the harness with opa eval and returns the answers by unit and input index.
// A missing entry is undefined.
func regoOPAAnswers(t *testing.T, bin, dir string) map[string]map[string]bool {
	t.Helper()
	var out bytes.Buffer
	cmd := exec.Command(bin, "eval", "--format", "json", "--data", dir, "data.harness.results")
	cmd.Stdout = &out
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("opa eval in %s: %v: %s", dir, err, out.String())
	}
	var reply struct {
		Result []struct {
			Expressions []struct {
				Value map[string]map[string]any `json:"value"`
			} `json:"expressions"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil || len(reply.Result) != 1 || len(reply.Result[0].Expressions) != 1 {
		t.Fatalf("opa eval answer: %v: %s", err, out.String())
	}
	answers := map[string]map[string]bool{}
	for unit, byIndex := range reply.Result[0].Expressions[0].Value {
		answers[unit] = map[string]bool{}
		for i, v := range byIndex {
			b, ok := v.(bool)
			if !ok {
				t.Fatalf("opa answer for %s[%s] is %v, not a boolean", unit, i, v)
			}
			answers[unit][i] = b
		}
	}
	return answers
}

// inputKeys lists the top-level keys of a draft's input schema, sorted.
func inputKeys(doc map[string]any) []string {
	props := doc["inputSchema"].(map[string]any)["properties"].(map[string]any)
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// regoGridCases builds every combination of the grid values over the keys, a
// key left out being the missing value. Each case is a JSON object text.
func regoGridCases(keys []string) []string {
	options := len(regoGrid) + 1
	total := 1
	for range keys {
		total *= options
	}
	cases := make([]string, 0, total)
	for n := 0; n < total; n++ {
		var parts []string
		rest := n
		for _, k := range keys {
			idx := rest % options
			rest /= options
			if idx == 0 {
				continue
			}
			kq, _ := json.Marshal(k)
			parts = append(parts, string(kq)+": "+regoGrid[idx-1])
		}
		cases = append(cases, "{"+strings.Join(parts, ", ")+"}")
	}
	return cases
}

// casesDocument is the data document the harness reads: the cases by index.
func casesDocument(cases []string) string {
	var b strings.Builder
	b.WriteString(`{"dastur_cases": {`)
	for i, c := range cases {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q: %s", strconv.Itoa(i), c)
	}
	b.WriteString("}}")
	return b.String()
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
