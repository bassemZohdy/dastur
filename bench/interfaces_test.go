package bench

import (
	"strings"
	"testing"
	"time"
)

// The interfaces scenario measures every adapter beside HTTP and gRPC, and
// each must answer the same policy with the same decision (NFR-15, ADR-016).
func TestInterfacesScenario(t *testing.T) {
	if testing.Short() {
		t.Skip("runs real listeners for a few seconds")
	}
	rep, err := RunInterfaces(Options{Sizes: []int{10}, Duration: 200 * time.Millisecond, Warmup: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"http", "grpc", "http (unix socket)", "grpc (unix socket)", "authzen", "guardrail", "opa", "admission", "ext_authz"}
	if len(rep.Cases) != len(want) {
		t.Fatalf("%d cases, want %d", len(rep.Cases), len(want))
	}
	for i, e := range rep.Cases {
		if e.Interface != want[i] {
			t.Errorf("case %d is %s, want %s", i, e.Interface, want[i])
		}
		if e.Requests == 0 || e.Errors != 0 {
			t.Errorf("%s: %d requests, %d errors: %s", e.Interface, e.Requests, e.Errors, e.FirstError)
		}
	}
	md := rep.Markdown("test")
	for _, s := range []string{"Interfaces, one caller", "vs HTTP", "| ext_authz | 10 |", "| http (unix socket) | 10 |"} {
		if !strings.Contains(md, s) {
			t.Errorf("the report lacks %q:\n%s", s, md)
		}
	}
}

// The shape of a policy follows the input the adapter gives it: AuthZEN and
// admission nest the transfer, ext_authz gives strings. Every shape must
// refuse the request the bench sends and match only the last rule.
func TestInterfacePolicyShapes(t *testing.T) {
	for _, shape := range []string{"plain", "context", "object", "strings"} {
		doc := shapedPolicy(shape, 3, 1)
		rules := doc["body"].(map[string]any)["rules"].([]any)
		if len(rules) != 3 {
			t.Fatalf("%s: %d rules, want 3", shape, len(rules))
		}
		if last := rules[2].(map[string]any)["when"].(string); !strings.Contains(last, "c2") {
			t.Errorf("%s: the last rule does not name the request: %s", shape, last)
		}
		if doc["inputSchema"] == nil {
			t.Errorf("%s: no input schema", shape)
		}
	}
}
