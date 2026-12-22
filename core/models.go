package core

import (
	"strings"

	"github.com/bassemZohdy/dastur/core/evaluator"
	"github.com/bassemZohdy/dastur/core/model"
)

// applyModel checks a leaf against the declaration of the model it names
// (FEAT-021.5). The evaluator's name is the model's name. A leaf whose
// evaluator has no declaration is not touched: it behaves as before. path
// is where the evaluator is named in the document, and labels are the
// classify labels asked of it (nil for a fallback).
func (l *leafEval) applyModel(opts Options, path string, labels []string, fail func(code, path, format string, a ...any)) {
	d := opts.Models[l.name]
	if d == nil {
		return
	}
	l.disabled = d.Disabled
	l.decl = d
	l.declMap, _ = PlainJSON(d).(map[string]any)
	switch {
	case d.Kind == "llm" && l.typ != evaluator.TypeAgent:
		fail("MODEL_TYPE", path, "model %s is an llm and is used as a leaf of type agent, not %s", l.name, l.typ)
	case d.Kind == "system-one" && l.typ != evaluator.TypeClassifier:
		fail("MODEL_TYPE", path, "model %s is a system-one model and is used as a leaf of type classifier, not %s", l.name, l.typ)
	}
	// The whole input is never sent to a declared model (ADR-046): the leaf
	// says what is, with send, or with classify where it asks for scores.
	if l.send == nil && l.classify == nil {
		fail("MODEL_SEND_REQUIRED", path, "%s is a declared model: a leaf that uses it names the input fields it is sent (send), and the whole input is not sent to it", l.name)
	}
	if d.Locality == "external" {
		a := d.ExternalApproval
		if a == nil || strings.TrimSpace(a.RequestedBy) == "" || strings.TrimSpace(a.ApprovedBy) == "" ||
			strings.EqualFold(strings.TrimSpace(a.RequestedBy), strings.TrimSpace(a.ApprovedBy)) {
			fail("MODEL_EXTERNAL_APPROVAL", path, "model %s is external, and a policy that uses it needs the approval of two different people (externalApproval) in its declaration", l.name)
		}
	}
	if d.Kind == "system-one" {
		for _, label := range labels {
			if !questionLabel(d, label) {
				fail("MODEL_QUESTION", path, "label %s is not a question of model %s, or question:option of one", label, l.name)
			}
		}
	}
}

// questionLabel says whether a label is a question of the declaration, or
// question:option for a choice (its options) or a scale (its levels).
func questionLabel(d *model.Declaration, label string) bool {
	id, opt, hasOpt := strings.Cut(label, ":")
	for _, q := range d.Questions {
		if q.ID != id {
			continue
		}
		if !hasOpt {
			return true
		}
		var choices []string
		switch q.Type {
		case "choice":
			choices = q.Options
		case "scale":
			choices = q.Levels
		}
		for _, c := range choices {
			if c == opt {
				return true
			}
		}
		return false
	}
	return false
}
