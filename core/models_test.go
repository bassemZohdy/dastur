package core_test

import (
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/evaluator"
	"github.com/bassemZohdy/dastur/core/model"
)

func decls(ds ...*model.Declaration) map[string]*model.Declaration {
	m := map[string]*model.Declaration{}
	for _, d := range ds {
		m[d.Name] = d
	}
	return m
}

// llmSend is the send part a leaf that uses a declared llm must have.
const llmSend = "\n      send: [message.text]"

func llmDecl(name string) *model.Declaration {
	return &model.Declaration{Name: name, Version: 1, Kind: "llm", Locality: "internal", PinnedModel: "jev-latest"}
}

func triageDecl(name string) *model.Declaration {
	return &model.Declaration{Name: name, Version: 1, Kind: "system-one", Locality: "internal", PinnedModel: "triage-2026-01",
		Questions: []model.Question{
			{ID: "is-urgent", Type: "yes-no"},
			{ID: "department", Type: "choice", Options: []string{"billing", "sales"}},
		}}
}

func modelLeaf(name, typ, extra string) string {
	return "      evaluator: " + name + "\n      type: " + typ + "\n      timeout: 50ms" + extra
}

func classifyLabels(name string, labels ...string) string {
	s := "\n      classify:\n        text: message.text\n        labels:"
	for _, l := range labels {
		s += "\n          - {label: " + l + ", atLeast: 0.8, then: {outcome: DENY, reason: Why}}"
	}
	return modelLeaf(name, "classifier", s)
}

func compileModel(t *testing.T, leaf, mode string, ms map[string]*model.Declaration, fakes ...evaluator.Evaluator) (*core.Policy, core.Issues) {
	t.Helper()
	return core.Compile(leafPolicy(leaf, mode), cel, core.Options{Models: ms, Evaluators: evaluator.NewRegistry(fakes...)})
}

func hasCode(issues core.Issues, code string) bool {
	for _, i := range issues {
		if i.Code == code {
			return true
		}
	}
	return false
}

func TestModelTypeMustMatchTheKind(t *testing.T) {
	cases := []struct {
		name string
		leaf string
		want string
	}{
		{"llm as agent", modelLeaf("jev", "agent", llmSend), ""},
		{"llm as classifier", classifyLabels("jev", "is-urgent"), "MODEL_TYPE"},
		{"system-one as classifier", classifyLabels("triage", "is-urgent"), ""},
		{"system-one as agent", modelLeaf("triage", "agent", ""), "MODEL_TYPE"},
		{"system-one as engine", modelLeaf("triage", "engine", ""), "MODEL_TYPE"},
	}
	ms := decls(llmDecl("jev"), triageDecl("triage"))
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			typ := "agent"
			if strings.Contains(c.leaf, "type: classifier") {
				typ = "classifier"
			} else if strings.Contains(c.leaf, "type: engine") {
				typ = "engine"
			}
			f := &fake{typ: typ}
			p, issues := compileModel(t, c.leaf, "advisory", ms, named{f, "jev"}, named{f, "triage"})
			if c.want == "" {
				if p == nil {
					t.Fatal(issues)
				}
				return
			}
			if p != nil || !hasCode(issues, c.want) {
				t.Fatalf("want %s, got %v", c.want, issues)
			}
		})
	}
}

func TestModelQuestionLabels(t *testing.T) {
	f := &fake{typ: evaluator.TypeClassifier}
	ms := decls(triageDecl("triage"))
	for _, c := range []struct {
		labels []string
		bad    bool
	}{
		{[]string{"is-urgent"}, false},
		{[]string{"department:billing", "is-urgent"}, false},
		{[]string{"department"}, false},
		{[]string{"unknown"}, true},
		{[]string{"department:legal"}, true},
		{[]string{"is-urgent:yes"}, true},
	} {
		p, issues := compileModel(t, classifyLabels("triage", c.labels...), "enforce", ms, named{f, "triage"})
		if c.bad && (p != nil || !hasCode(issues, "MODEL_QUESTION")) {
			t.Errorf("%v: want MODEL_QUESTION, got %v", c.labels, issues)
		}
		if !c.bad && p == nil {
			t.Errorf("%v: %v", c.labels, issues)
		}
	}
}

func TestExternalModelNeedsApproval(t *testing.T) {
	f := &fake{typ: evaluator.TypeAgent}
	ext := llmDecl("jev")
	ext.Locality = "external"
	leaf := modelLeaf("jev", "agent", llmSend)
	if p, issues := compileModel(t, leaf, "advisory", decls(ext), named{f, "jev"}); p != nil || !hasCode(issues, "MODEL_EXTERNAL_APPROVAL") {
		t.Fatalf("no approval: %v", issues)
	}
	ext.ExternalApproval = &model.Approval{RequestedBy: "dana", ApprovedBy: "dana"}
	if p, issues := compileModel(t, leaf, "advisory", decls(ext), named{f, "jev"}); p != nil || !hasCode(issues, "MODEL_EXTERNAL_APPROVAL") {
		t.Fatalf("same person: %v", issues)
	}
	ext.ExternalApproval = &model.Approval{RequestedBy: "dana", ApprovedBy: "rae"}
	if p, issues := compileModel(t, leaf, "advisory", decls(ext), named{f, "jev"}); p == nil {
		t.Fatalf("approved: %v", issues)
	}
	// An external fallback needs it as well.
	in := llmDecl("jev")
	bk := llmDecl("backup")
	bk.Locality = "external"
	fb := &fake{typ: evaluator.TypeAgent}
	leaf = modelLeaf("jev", "agent", llmSend+"\n      onUnavailable: {mode: fallback, fallback: backup}")
	if p, issues := compileModel(t, leaf, "advisory", decls(in, bk), named{f, "jev"}, named{fb, "backup"}); p != nil || !hasCode(issues, "MODEL_EXTERNAL_APPROVAL") {
		t.Fatalf("external fallback: %v", issues)
	}
}

func TestDisabledModelResolvesThroughOnUnavailable(t *testing.T) {
	f := &fake{typ: evaluator.TypeAgent}
	f.set(deny)
	d := llmDecl("jev")
	d.Disabled = true
	for _, c := range []struct {
		extra, status string
	}{
		{"", "INDETERMINATE"},
		{"\n      onUnavailable: {mode: fixed, outcome: ALLOW, reason: Off}", "FIRED"},
		{"\n      onUnavailable: {mode: skip}", "NOT_APPLICABLE"},
	} {
		p, issues := compileModel(t, modelLeaf("jev", "agent", llmSend+c.extra), "advisory", decls(d), named{f, "jev"})
		if p == nil {
			t.Fatal(issues)
		}
		out := p.Evaluate(map[string]any{})
		if n := out.Trace.Evaluated[0]; string(n.Status) != c.status || (c.status != "INDETERMINATE" && !n.Unavailable) {
			t.Errorf("%q: %+v", c.extra, n)
		}
	}
	if f.calls.Load() != 0 {
		t.Errorf("a disabled model was asked %d times", f.calls.Load())
	}
}

func TestUndeclaredEvaluatorIsUnchangedAndUnusedDeclarationLoads(t *testing.T) {
	f := &fake{typ: evaluator.TypeEngine}
	if p, issues := compileLeaf(t, engineLeaf, "enforce", evaluator.NewRegistry(f)); p == nil {
		t.Fatal(issues)
	}
	ms := decls(llmDecl("jev"), triageDecl("triage"))
	p, issues := core.Compile(leafPolicy(engineLeaf, "enforce"), cel, core.Options{Models: ms, Evaluators: evaluator.NewRegistry(f)})
	if p == nil {
		t.Fatal(issues)
	}
}

func TestFallbackIsALeaf(t *testing.T) {
	f := &fake{typ: evaluator.TypeEngine}
	b := &fake{typ: evaluator.TypeEngine}
	leaf := engineLeaf + "\n      onUnavailable: {mode: fallback, fallback: backup-engine}"
	p, issues := compileLeaf(t, leaf, "enforce", evaluator.NewRegistry(f, named{b, "backup-engine"}))
	if p == nil {
		t.Fatal(issues)
	}
	ls := p.Leaves()
	if len(ls) != 2 || ls[0].Evaluator != "risk-engine" || ls[1].Evaluator != "backup-engine" || ls[1].Type != "engine" {
		t.Errorf("leaves %+v", ls)
	}
}
