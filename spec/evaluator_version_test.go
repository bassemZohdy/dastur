package spec

import (
	"strings"
	"testing"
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
		{"the limit of 64 characters", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":"` + strings.Repeat("v", 64) + `"}`, true},
		{"without an evaluator", `{"rule":"r","status":"FIRED","evaluatorVersion":"rev-7"}`, false},
		{"a space in it", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":"rev 7"}`, false},
		{"a line break in it", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":"rev\n7"}`, false},
		{"65 characters", `{"rule":"r","status":"FIRED","evaluator":"risk-engine","evaluatorType":"engine","evaluatorVersion":"` + strings.Repeat("v", 65) + `"}`, false},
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
