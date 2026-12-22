package core

import (
	"errors"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Violation is one way an input does not match a policy's inputSchema. Path
// locates the field, for example "/tier"; it is "" for the whole input.
// Message says what is wrong. Both are plain data, so no validator library
// type crosses the port (ADR-015, FR-6.13).
type Violation struct {
	Path    string
	Message string
}

// InputSchema is an inputSchema compiled for validation.
type InputSchema interface {
	// Violations lists how input does not match the schema, in the order
	// Core reports them: the first one is the message of an INVALID_INPUT
	// decision. It returns nil when the input matches. It is safe for
	// concurrent use.
	Violations(input map[string]any) []Violation
}

// InputValidator is the input-validator port (FR-6.13, ADR-015). Compile
// checks an inputSchema and compiles it into an InputSchema. A schema that
// cannot be compiled is an error, and the policy is INVALID_INPUT_SCHEMA.
// The default is the JSON Schema implementation (draft 2020-12, self-contained,
// spec/policy.md "Input schema"); Options.InputValidator replaces it, for
// example with a test double.
type InputValidator interface {
	// Compile compiles schema, the inputSchema of a policy document.
	Compile(schema map[string]any) (InputSchema, error)
}

// jsonSchemaValidator is the production InputValidator.
type jsonSchemaValidator struct{}

// Compile compiles schema with the JSON Schema library.
func (jsonSchemaValidator) Compile(schema map[string]any) (InputSchema, error) {
	s, err := compileSchema(schema)
	if err != nil {
		return nil, err
	}
	return jsonSchemaInput{s: s}, nil
}

// jsonSchemaInput is an inputSchema compiled by the JSON Schema library.
type jsonSchemaInput struct{ s *jsonschema.Schema }

// Violations validates input and reports each leaf violation, in the order
// the library reports them, without duplicates.
func (j jsonSchemaInput) Violations(input map[string]any) []Violation {
	err := j.s.Validate(input)
	if err == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []Violation{{Message: err.Error()}}
	}
	leaves := schemaLeaves(ve)
	out := make([]Violation, 0, len(leaves))
	for _, l := range leaves {
		out = append(out, Violation{Path: l.path, Message: l.message})
	}
	return out
}

// violationText is the message of a violation as a decision reports it: its
// first line, prefixed with the path when there is one.
func violationText(v Violation) string {
	s := v.Message
	if v.Path != "" {
		s = v.Path + ": " + s
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
