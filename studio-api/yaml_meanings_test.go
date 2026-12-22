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

// Plain scalars that the UI refuses are read by Go as other values. The
// refusal is the point of the rule; this records what Go makes of each, so a
// change on either side is seen here.
func TestRefusedPlainValuesAreReadDifferentlyByGo(t *testing.T) {
	for _, c := range []struct{ yaml, want string }{
		{"a: 0777\n", `{"a":511}`},
		{"a: 1_000\n", `{"a":1000}`},
		{"a: 0b101\n", `{"a":5}`},
		{"a: 0x_1\n", `{"a":1}`},
		{"a: -0b1\n", `{"a":-1}`},
		{"a: +0o7\n", `{"a":7}`},
		{"a: 1_\n", `{"a":1}`},
		{"a: 1_0.5\n", `{"a":10.5}`},
		{"a: 2026-12-22\n", `{"a":"2026-12-22T00:00:00Z"}`},
		{"a: 2026-12-22 10:00:00\n", `{"a":"2026-12-22T10:00:00Z"}`},
		{"a: 2026-12-22T10:00:00+02:00\n", `{"a":"2026-12-22T10:00:00+02:00"}`},
		{"a: 0b-1\n", `{"a":-1}`},
		{"a: 0o-0\n", `{"a":0}`},
		{"a: .9_1\n", `{"a":0.91}`},
		{"a: .171_19e2\n", `{"a":17.119}`},
		{"a: 2026-12-22T10:00:00+02:60\n", `{"a":"2026-12-22T10:00:00+03:00"}`},
		{"a: &1?8+9 x\n", `{"a":"?8+9 x"}`},
	} {
		got, err := spec.Decode("case.yaml", []byte(c.yaml))
		if err != nil {
			t.Fatalf("%q: %v", c.yaml, err)
		}
		gotJSON, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotJSON) != c.want {
			t.Errorf("%q: Go reads %s, recorded %s", c.yaml, gotJSON, c.want)
		}
	}
}

// The text the UI prints (studio-ui/test/testdata/yaml-printed.json, checked
// against the printer by rawformat.test.mjs) reads back in Go to the document
// it came from, as a key and as a value.
func TestPrintedTextReadsBackInGo(t *testing.T) {
	raw, err := os.ReadFile("../studio-ui/test/testdata/yaml-printed.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name    string          `json:"name"`
		Doc     json.RawMessage `json:"doc"`
		Printed string          `json:"printed"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		got, err := spec.Decode("printed.yaml", []byte(c.Printed))
		if err != nil {
			t.Errorf("%s: %v in %q", c.Name, err, c.Printed)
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
		if err := json.Unmarshal(c.Doc, &w); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(g, w) {
			t.Errorf("%s: printed %q reads as %s, not %s", c.Name, c.Printed, gotJSON, c.Doc)
		}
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
