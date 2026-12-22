package spec

import "testing"

// The namespaces file (studio.namespaces.file) has the form of
// spec/namespaces.schema.json, and spec/examples/namespaces.yaml is the
// example of it. Nothing checked the example until this test did.
func TestNamespacesExampleIsValid(t *testing.T) {
	s, err := Schema(NamespacesSchema)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ReadDoc("examples/namespaces.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(doc); err != nil {
		t.Errorf("examples/namespaces.yaml should be valid: %v", err)
	}
}

// A broken namespace id is refused, so the test above checks the schema and not a no-op.
func TestNamespacesSchemaRejectsBadID(t *testing.T) {
	s, err := Schema(NamespacesSchema)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{"namespaces": []any{map[string]any{"id": "Security Team"}}}
	if err := s.Validate(doc); err == nil {
		t.Error("an id with a space and capitals should be refused")
	}
}
