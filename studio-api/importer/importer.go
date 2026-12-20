// Package importer translates the decision tables of a DMN file into policy
// drafts (ADR-044, the subset dmn/1 written in spec/import-dmn.md).
//
// The translation is one way and never publishes: each draft is a policy
// document for the caller to validate and review like any other draft. A
// decision that uses a construct outside the subset is refused as a whole,
// and its document is nil. The package reads only the bytes it is given: it
// opens no file, makes no network call and runs no expression.
package importer

import (
	"bytes"
	"errors"
	"fmt"
)

// SubsetVersion names the subset this package translates. Every import
// records it (ADR-044, Versioning).
const SubsetVersion = "dmn/1"

// WarningCodes are the codes a draft can carry: a difference the draft keeps
// and states. Each one is named in spec/import-dmn.md.
var WarningCodes = []string{
	"ID_NORMALIZED", "ROW_ID_NORMALIZED", "ROW_ID_GENERATED", "EXTENSION_IGNORED",
	"AUTHORITY_REQUIREMENT_IGNORED", "INPUT_TYPE_UNSTATED", "UNIQUE_OVERLAP", "PRIORITY_COMPUTED",
	"MULTIPLE_OUTPUTS_OBJECT", "INVALID_INPUT_INDETERMINATE", "EQUIVALENCE_NOT_CHECKED",
}

// RefusalCodes are the codes that refuse a decision: a construct outside the
// subset, or one whose effect on decisions cannot be stated. Each one is named
// in spec/import-dmn.md.
var RefusalCodes = []string{
	"DECISION_NOT_TABLE", "REQUIRED_DECISION", "KNOWLEDGE_REQUIREMENT", "DESCRIPTION_TOO_LONG",
	"ID_NOT_NORMALIZABLE", "ID_TOO_LONG", "ID_DUPLICATE",
	"HIT_POLICY_UNKNOWN", "HIT_POLICY_ANY", "HIT_POLICY_RULE_ORDER", "HIT_POLICY_OUTPUT_ORDER",
	"COLLECT_AGGREGATOR", "AGGREGATION_NOT_SUPPORTED", "PRIORITY_NEEDS_OUTPUT_VALUES",
	"PRIORITY_OUTPUT_VALUE_UNKNOWN", "DEFAULT_OUTPUT", "NO_OUTPUTS", "TOO_MANY_COLUMNS", "RULE_SHAPE",
	"ROW_ID_NOT_NORMALIZABLE", "ROW_ID_DUPLICATE",
	"INPUT_EXPRESSION_NOT_PATH", "INPUT_NAME_RESERVED", "INPUT_TYPE_NOT_SUPPORTED",
	"INPUT_PATH_CONFLICT", "INPUT_VARIABLE_OVERRIDE",
	"OUTPUT_TYPE_MISSING", "OUTPUT_TYPE_NOT_SUPPORTED", "OUTPUT_NOT_LITERAL", "OUTPUT_TYPE_MISMATCH",
	"OUTPUT_NAME_MISSING", "OUTPUT_NAME_DUPLICATE",
	"CELL_NOT_IN_SUBSET", "CELL_TYPE_MISMATCH", "STRING_ORDER_NOT_SUPPORTED", "EXPRESSION_TOO_LONG",
}

// Options are the limits of one import. A zero field takes its default.
type Options struct {
	// MaxBytes is the largest file accepted. Default 1 MiB.
	MaxBytes int
	// MaxDepth is the deepest element nesting accepted while reading the XML. Default 64.
	MaxDepth int
	// MaxDecisions is the number of decisions a file may hold. Default 100.
	MaxDecisions int
	// MaxRules is the number of rules a file may hold, over all its tables. Default 2000.
	MaxRules int
	// MaxColumns is the number of inputs one table may have. A table over it
	// is refused. Default 50.
	MaxColumns int
}

func (o Options) withDefaults() Options {
	if o.MaxBytes <= 0 {
		o.MaxBytes = 1 << 20
	}
	if o.MaxDepth <= 0 {
		o.MaxDepth = 64
	}
	if o.MaxDecisions <= 0 {
		o.MaxDecisions = 100
	}
	if o.MaxRules <= 0 {
		o.MaxRules = 2000
	}
	if o.MaxColumns <= 0 {
		o.MaxColumns = 50
	}
	return o
}

// Result is the outcome of one import: one Policy per decision of the file,
// in file order, whether it was translated or refused.
type Result struct {
	SubsetVersion string
	Policies      []Policy
}

// Policy is the translation of one decision.
type Policy struct {
	// ID is the id the policy would get: the decision's id under the id rule of policies.
	ID string
	// Source is the id of the decision in the file.
	Source string
	// Document is the policy document. It is nil when the decision is refused.
	Document map[string]any
	// Warnings are the differences the document keeps and states.
	Warnings []Finding
	// Refusals are the constructs outside the subset. Any refusal leaves Document nil.
	Refusals []Finding
}

// Finding is one warning or refusal. At names the element of the file it is about.
type Finding struct {
	Code    string
	Message string
	At      string
}

// report collects the findings of one decision.
type report struct {
	warnings []Finding
	refusals []Finding
}

func (r *report) warn(code, at, format string, args ...any) {
	r.warnings = append(r.warnings, Finding{Code: code, Message: fmt.Sprintf(format, args...), At: at})
}

func (r *report) refuse(code, at, format string, args ...any) {
	r.refusals = append(r.refusals, Finding{Code: code, Message: fmt.Sprintf(format, args...), At: at})
}

// DMN translates the decision tables of one DMN file. It returns an error
// only when the bytes are not a DMN file or a file-level limit is exceeded;
// anything else is a finding of its decision.
//
// Untrusted input: the size, the nesting depth, the number of decisions and
// the number of rules are capped. The XML reader does not expand entities,
// and a DOCTYPE is refused. The work is linear in the size of the file, so no
// time limit is needed; a limit that is still hit is an error.
func DMN(file []byte, opts Options) (Result, error) {
	o := opts.withDefaults()
	if len(file) > o.MaxBytes {
		return Result{}, limitf("importer: the file is %d bytes, over the limit of %d", len(file), o.MaxBytes)
	}
	root, err := parseTree(bytes.NewReader(file), o.MaxDepth)
	if err != nil {
		return Result{}, err
	}
	if root.name.Local != "definitions" || !dmnNamespaces[root.name.Space] {
		return Result{}, fmt.Errorf("importer: not a DMN file: the root element is %s in namespace %q", root.name.Local, root.name.Space)
	}
	decisions := root.named("decision")
	if len(decisions) > o.MaxDecisions {
		return Result{}, limitf("importer: %d decisions, over the limit of %d", len(decisions), o.MaxDecisions)
	}
	if n := countRules(decisions); n > o.MaxRules {
		return Result{}, limitf("importer: %d rules, over the limit of %d", n, o.MaxRules)
	}
	res := Result{SubsetVersion: SubsetVersion, Policies: []Policy{}}
	seen := map[string]bool{}
	for _, d := range decisions {
		res.Policies = append(res.Policies, translateDecision(d, o, seen))
	}
	return res, nil
}

// dmnNamespaces are the MODEL namespaces of DMN 1.1 to 1.5 that the reader
// accepts. Elements are read in the namespace of their root, so the same
// subset applies to each version.
var dmnNamespaces = map[string]bool{
	"http://www.omg.org/spec/DMN/20151101/dmn.xsd": true, // DMN 1.1
	"http://www.omg.org/spec/DMN/20180521/MODEL/":  true, // DMN 1.2
	"https://www.omg.org/spec/DMN/20191111/MODEL/": true, // DMN 1.3
	"https://www.omg.org/spec/DMN/20211108/MODEL/": true, // DMN 1.4
	"https://www.omg.org/spec/DMN/20230324/MODEL/": true, // DMN 1.5
}

func countRules(decisions []*element) int {
	n := 0
	for _, d := range decisions {
		for _, t := range d.named("decisionTable") {
			n += len(t.named("rule"))
		}
	}
	return n
}

// ErrLimit is the error of a file that is over a limit of a reader: its size,
// its nesting, its decisions, its rules or its policies. A file that is not in
// the language is another error. Test with errors.Is(err, ErrLimit).
var ErrLimit = errors.New("a limit of the importer is exceeded")

// limitError is a limit error with its message, which matches ErrLimit.
type limitError struct{ msg string }

func (e limitError) Error() string        { return e.msg }
func (e limitError) Is(target error) bool { return target == ErrLimit }

// limitf makes a limit error from a format and its arguments.
func limitf(format string, args ...any) error { return limitError{fmt.Sprintf(format, args...)} }
