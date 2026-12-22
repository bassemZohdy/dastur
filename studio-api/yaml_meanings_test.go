package studio

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/bassemZohdy/dastur/spec"
)

// The YAML the Studio UI reads (FR-2.2) means what the Go side means for a
// YAML policy file: the same cases are read here through spec.Decode and by
// the UI's parser (studio-ui/test/rawformat.test.mjs). The cases are in
// studio-ui/test/testdata/yaml-meanings.json.
func TestYAMLMeaningsMatchTheUI(t *testing.T) {
	raw, err := os.ReadFile("../studio-ui/test/testdata/yaml-meanings.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name  string          `json:"name"`
		YAML  string          `json:"yaml"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		got, err := spec.Decode("case.yaml", []byte(c.YAML))
		if err != nil {
			t.Errorf("%s: %v", c.Name, err)
			continue
		}
		gotJSON, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		var g, w any
		if err := json.Unmarshal(gotJSON, &g); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(c.Value, &w); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(g, w) {
			t.Errorf("%s: Go reads %s, the expected value is %s", c.Name, gotJSON, c.Value)
		}
	}
}

// A bare date is the one place the two readers differ. The UI keeps
// 2026-12-22 as text, as the policy design decided (FR-2.2); Go's YAML reader
// turns it into a timestamp. This test records the difference, so that a
// change on either side is seen here.
func TestBareDateIsTimestampInGoButTextInTheUI(t *testing.T) {
	got, err := spec.Decode("case.yaml", []byte("a: 2026-12-22\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "2026-12-22T00:00:00Z"; got.(map[string]any)["a"] != want {
		t.Errorf("Go reads a bare date as %v, expected %s", got.(map[string]any)["a"], want)
	}
}

// A plain merge key (<<) is merged by Go's reader. The UI refuses it rather
// than read it as text (studio-ui/test/rawformat.test.mjs), so the difference
// is recorded here.
func TestMergeKeyIsMergedByGo(t *testing.T) {
	got, err := spec.Decode("case.yaml", []byte("base: &b {k: 1}\nx: {<<: *b, j: 2}\n"))
	if err != nil {
		t.Fatal(err)
	}
	x, err := json.Marshal(got.(map[string]any)["x"])
	if err != nil {
		t.Fatal(err)
	}
	if string(x) != `{"j":2,"k":1}` {
		t.Errorf("Go reads the merge key as %s", x)
	}
}
