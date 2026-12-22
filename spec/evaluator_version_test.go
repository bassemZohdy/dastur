package spec

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// An output whose evaluator leaf carries evaluatorVersion matches the
// output contract; a version with no evaluator, or outside the token
// pattern, does not.
func TestOutputEvaluatorVersionSchema(t *testing.T) {
	schema, err := Schema(OutputSchema)
	if err != nil {
		t.Fatal(err)
	}
	output := func(node string) []byte {
		return []byte(`{"status":"FIRED","outcome":"DENY","obligations":[],"trace":{"policy":"p","version":1,"bundle":"draft","mode":"enforce","defaultApplied":false,"onIndeterminateApplied":false,"evaluated":[` + node + `]}}`)
	}
	cases := []struct {
		name, node string
		valid      bool
	}{
		{"with evaluator and version", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":"rev-7"}`, true},
		{"the limit of 128 characters", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":"` + strings.Repeat("v", 128) + `"}`, true},
		{"a model id with one slash", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":"meta-llama/Llama-3.1-8B-Instruct"}`, true},
		{"a double slash", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":"a//b"}`, false},
		{"without an evaluator", `{"rule":"r","status":"FIRED","evaluatorVersion":"rev-7"}`, false},
		{"a space in it", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":"rev 7"}`, false},
		{"a line break in it", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":"rev\n7"}`, false},
		{"129 characters", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":"` + strings.Repeat("v", 129) + `"}`, false},
		{"empty", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":""}`, false},
	}
	for _, c := range cases {
		v, err := Decode("out.json", output(c.node))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if err := schema.Validate(v); (err == nil) != c.valid {
			t.Errorf("%s: valid=%v, want %v: %v", c.name, err == nil, c.valid, err)
		}
	}
}

// The version pattern and its limit are one constant in core/evaluator, the
// one the trace checks with. Both schemas state the same pattern and limit,
// so a schema that drifts from the constant fails here.
func TestVersionPatternIsTheSameInEverySchema(t *testing.T) {
	type property struct {
		Pattern   string `json:"pattern"`
		MaxLength int    `json:"maxLength"`
	}
	check := func(file string, path ...string) {
		t.Helper()
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		node := any(doc)
		for _, key := range path {
			m, ok := node.(map[string]any)
			if !ok {
				t.Fatalf("%s: no %s", file, strings.Join(path, "/"))
			}
			node = m[key]
		}
		b, _ := json.Marshal(node)
		var p property
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatal(err)
		}
		if p.Pattern != evaluator.VersionPattern || p.MaxLength != evaluator.MaxVersionLength {
			t.Errorf("%s: pattern %q and maxLength %d; want the constant of core/evaluator: %q and %d",
				file, p.Pattern, p.MaxLength, evaluator.VersionPattern, evaluator.MaxVersionLength)
		}
	}
	check("output.schema.json", "$defs", "traceNode", "properties", "evaluatorVersion")
	check("evaluators.schema.json", "$defs", "evaluator", "properties", "version")
}
