// Package model is the declaration of a model (FEAT-021.2, the model
// management design, "Two halves of a model"). A declaration says what a
// model is and what it is asked: its kind, locality, pinned version, typed
// questions and the defaults a leaf is given when it is added. It travels in
// the signed bundle. Where the model is and how to reach it is the node's
// binding, and it is not part of this package.
package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/bassemZohdy/dastur/spec"
)

// Question is one typed question a system-one model answers. Type is
// "yes-no", "choice" or "scale". A choice has Options; a scale has Levels.
type Question struct {
	ID           string   `json:"id"`
	Type         string   `json:"type"`
	Instructions string   `json:"instructions,omitempty"`
	Options      []string `json:"options,omitempty"`
	Levels       []string `json:"levels,omitempty"`
}

// Breaker is the circuit breaker a leaf gets by default (as in a policy leaf).
type Breaker struct {
	Failures int    `json:"failures"`
	Cooldown string `json:"cooldown,omitempty"`
}

// Defaults are copied into a leaf when the leaf is added (ADR-030).
type Defaults struct {
	Timeout       string   `json:"timeout,omitempty"`
	Breaker       *Breaker `json:"breaker,omitempty"`
	OnUnavailable string   `json:"onUnavailable,omitempty"`
}

// Approval is the recorded approval of an external model: two different
// people (ADR-033's pattern for agentEnforcement).
type Approval struct {
	RequestedBy string `json:"requestedBy"`
	ApprovedBy  string `json:"approvedBy"`
	Review      string `json:"review,omitempty"`
}

// Declaration is a model declared for the policies that use it.
type Declaration struct {
	Name             string     `json:"name"`
	Version          int        `json:"version"`
	Kind             string     `json:"kind"`     // "llm" | "system-one"
	Locality         string     `json:"locality"` // "internal" | "external"
	PinnedModel      string     `json:"pinnedModel"`
	Questions        []Question `json:"questions,omitempty"`
	Defaults         Defaults   `json:"defaults,omitempty"`
	Disabled         bool       `json:"disabled,omitempty"`
	ExternalApproval *Approval  `json:"externalApproval,omitempty"`
	Notes            string     `json:"notes,omitempty"`
}

// Issue is one finding of Validate. Code is stable; Path names the field.
type Issue struct {
	Code    string
	Path    string
	Message string
}

// Parse decodes a declaration from YAML or JSON (JSON is YAML). Unknown
// fields are refused.
func Parse(raw []byte) (*Declaration, error) {
	v, err := spec.Decode("model.yaml", raw)
	if err != nil {
		return nil, err
	}
	if _, ok := v.(map[string]any); !ok {
		return nil, errors.New("a model declaration must be a mapping")
	}
	j, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(j)))
	dec.DisallowUnknownFields()
	var d Declaration
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("model declaration: %w", err)
	}
	return &d, nil
}

var (
	nameRe     = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	durationRe = regexp.MustCompile(`^[0-9]+(ms|s)$`)
	aliases    = map[string]bool{"jev-latest": true, "jev-preview": true}
)

var (
	kinds      = map[string]bool{"llm": true, "system-one": true}
	localities = map[string]bool{"internal": true, "external": true}
	qTypes     = map[string]bool{"yes-no": true, "choice": true, "scale": true}
	onUnavail  = map[string]bool{"indeterminate": true, "skip": true, "fixed": true, "fallback": true}
)

// Validate returns every finding; nil means the declaration is valid. It
// checks what the schema checks and what the schema cannot: unique question
// ids and a pin that is not an alias. A declaration that is valid here may
// still be refused by a policy that uses it (Core, FEAT-021.5).
func (d *Declaration) Validate() []Issue {
	var issues []Issue
	add := func(code, path, format string, a ...any) {
		issues = append(issues, Issue{Code: code, Path: path, Message: fmt.Sprintf(format, a...)})
	}

	if !nameRe.MatchString(d.Name) || len(d.Name) > 64 {
		add("MODEL_NAME", "name", "name must be lowercase kebab-case, at most 64 characters")
	}
	if d.Version < 1 {
		add("MODEL_VERSION", "version", "version must be at least 1")
	}
	if !kinds[d.Kind] {
		add("MODEL_KIND", "kind", "kind must be llm or system-one, not %q", d.Kind)
	}
	if !localities[d.Locality] {
		add("MODEL_LOCALITY", "locality", "locality must be internal or external, not %q", d.Locality)
	}

	switch {
	case d.PinnedModel == "" || len(d.PinnedModel) > 64:
		add("MODEL_PIN", "pinnedModel", "pinnedModel must name a versioned model id")
	case d.Kind == "system-one" && aliases[d.PinnedModel]:
		add("MODEL_ALIAS_PIN", "pinnedModel", "a system-one model pins a versioned id, not the alias %q", d.PinnedModel)
	}

	if d.Kind == "system-one" && len(d.Questions) == 0 {
		add("MODEL_NO_QUESTIONS", "questions", "a system-one model needs at least one question")
	}
	seen := map[string]bool{}
	for i, q := range d.Questions {
		p := fmt.Sprintf("questions[%d]", i)
		if !nameRe.MatchString(q.ID) || len(q.ID) > 64 {
			add("MODEL_QUESTION_ID", p+".id", "question id must be lowercase kebab-case")
		} else if seen[q.ID] {
			add("MODEL_QUESTION_DUPLICATE", p+".id", "question id %q is used twice", q.ID)
		}
		seen[q.ID] = true
		if !qTypes[q.Type] {
			add("MODEL_QUESTION_TYPE", p+".type", "question type must be yes-no, choice or scale, not %q", q.Type)
			continue
		}
		switch q.Type {
		case "choice":
			if len(q.Levels) > 0 {
				add("MODEL_QUESTION_SHAPE", p, "a choice question has options, not levels")
			}
			if len(q.Options) < 2 {
				add("MODEL_OPTIONS", p+".options", "a choice question needs at least two options")
			}
		case "scale":
			if len(q.Options) > 0 {
				add("MODEL_QUESTION_SHAPE", p, "a scale question has levels, not options")
			}
			if len(q.Levels) < 2 {
				add("MODEL_LEVELS", p+".levels", "a scale question needs at least two levels")
			}
		case "yes-no":
			if len(q.Options) > 0 || len(q.Levels) > 0 {
				add("MODEL_QUESTION_SHAPE", p, "a yes-no question has neither options nor levels")
			}
		}
	}

	if d.Defaults.Timeout != "" && !validDuration(d.Defaults.Timeout) {
		add("MODEL_TIMEOUT", "defaults.timeout", "timeout must be a positive duration such as 800ms or 2s")
	}
	if b := d.Defaults.Breaker; b != nil {
		if b.Failures < 1 || b.Failures > 1000 {
			add("MODEL_BREAKER", "defaults.breaker.failures", "breaker failures must be 1 to 1000")
		}
		if b.Cooldown != "" && !validDuration(b.Cooldown) {
			add("MODEL_BREAKER", "defaults.breaker.cooldown", "breaker cooldown must be a duration such as 30s")
		}
	}
	if d.Defaults.OnUnavailable != "" && !onUnavail[d.Defaults.OnUnavailable] {
		add("MODEL_ON_UNAVAILABLE", "defaults.onUnavailable", "onUnavailable must be indeterminate, skip, fixed or fallback")
	}

	if a := d.ExternalApproval; a != nil {
		switch {
		case strings.TrimSpace(a.RequestedBy) == "" || strings.TrimSpace(a.ApprovedBy) == "":
			add("MODEL_APPROVAL", "externalApproval", "an approval names who requested it and who approved it")
		case strings.EqualFold(strings.TrimSpace(a.RequestedBy), strings.TrimSpace(a.ApprovedBy)):
			add("MODEL_APPROVAL", "externalApproval", "the approval needs two different people")
		}
	}
	return issues
}

// validDuration accepts the schema's form and requires a positive value.
func validDuration(s string) bool {
	if !durationRe.MatchString(s) {
		return false
	}
	d, err := time.ParseDuration(s)
	return err == nil && d > 0
}
