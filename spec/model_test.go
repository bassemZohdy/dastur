package spec

import (
	"strings"
	"testing"
)

// The model declaration examples follow the policy examples: every valid
// file passes spec/model.schema.json, and every invalid file fails the layer
// that expect.yaml names (schema, or semantic: the Go validator rejects it).
func TestValidModelExamples(t *testing.T) {
	s, err := Schema(ModelSchema)
	if err != nil {
		t.Fatal(err)
	}
	files := listDocs(t, "examples/models/valid")
	if len(files) < 3 {
		t.Fatalf("expected at least 3 valid model examples, found %d", len(files))
	}
	for _, f := range files {
		doc, err := ReadDoc(f)
		if err != nil {
			t.Errorf("%v", err)
			continue
		}
		if err := s.Validate(doc); err != nil {
			t.Errorf("%s should be valid: %v", f, err)
		}
	}
}

func TestInvalidModelExamples(t *testing.T) {
	s, err := Schema(ModelSchema)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := ReadDoc("examples/models/invalid/expect.yaml")
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{}
	for _, c := range manifest.(map[string]any)["cases"].([]any) {
		m := c.(map[string]any)
		expected["examples/models/invalid/"+m["file"].(string)] = m["layer"].(string)
	}
	seen := map[string]bool{}
	schemaCases := 0
	for _, f := range listDocs(t, "examples/models/invalid") {
		if strings.HasSuffix(f, "/expect.yaml") {
			continue
		}
		seen[f] = true
		layer, ok := expected[f]
		if !ok {
			t.Errorf("%s has no entry in expect.yaml", f)
			continue
		}
		doc, err := ReadDoc(f)
		if err != nil {
			t.Errorf("%v", err)
			continue
		}
		err = s.Validate(doc)
		switch layer {
		case "schema":
			schemaCases++
			if err == nil {
				t.Errorf("%s must be rejected by the model schema", f)
			}
		case "semantic":
			if err != nil {
				t.Errorf("%s is a semantic case and must pass the schema: %v", f, err)
			}
		default:
			t.Errorf("%s: unknown layer %q", f, layer)
		}
	}
	for f := range expected {
		if !seen[f] {
			t.Errorf("expect.yaml lists %s, which does not exist", f)
		}
	}
	if schemaCases < 5 {
		t.Errorf("expected at least 5 schema-layer invalid model examples, found %d", schemaCases)
	}
}
