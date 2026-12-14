// Package examples holds the example policies of the repository and the test
// that keeps them true. It is test-only: no binary imports it.
package examples

import (
	"encoding/json"
	"reflect"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/engine/celgo"
	"github.com/bassemZohdy/policy-manager/spec"
)

const policySuffix = ".policy.json"

// policyFiles lists the example policies, sorted.
func policyFiles(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*" + policySuffix)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	if len(files) < 12 {
		t.Fatalf("expected at least 12 example policies, found %d", len(files))
	}
	return files
}

// testsFile is where pm looks for the test cases of a policy file: the name
// without its extension, plus .tests.json (cli/cli.go testsFile).
func testsFile(policy string) string {
	return strings.TrimSuffix(policy, ".json") + ".tests.json"
}

func TestExamples(t *testing.T) {
	files := policyFiles(t)
	schema, err := spec.Schema(spec.PolicySchema)
	if err != nil {
		t.Fatal(err)
	}
	docs := map[string]map[string]any{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := core.ParseDocument(f, raw)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		id, _ := doc["id"].(string)
		if id == "" || docs[id] != nil {
			t.Fatalf("%s: the id %q is missing or used twice", f, id)
		}
		docs[id] = doc
	}
	// The references of an example are looked up among the examples, as pm
	// does among the files of a directory.
	linker := &core.Linker{
		Engines: engine.Single{Engine: celgo.MustNew()},
		Lookup:  func(id string) (map[string]any, error) { return docs[id], nil },
	}
	for _, f := range files {
		t.Run(strings.TrimSuffix(f, policySuffix), func(t *testing.T) {
			raw, _ := os.ReadFile(f)
			doc, _ := core.ParseDocument(f, raw)
			if err := schema.Validate(any(doc)); err != nil {
				t.Fatalf("not valid against policy.schema.json: %v", err)
			}
			if d, _ := doc["description"].(string); len(d) < 20 {
				t.Errorf("a description that says what the policy is for is missing")
			}
			if _, has := doc["version"]; has {
				t.Errorf("version is assigned by Studio and does not belong in an example")
			}
			p, issues := linker.Compile(doc)
			if issues.HasErrors() {
				t.Fatalf("does not compile: %v", issues)
			}
			testRaw, err := os.ReadFile(testsFile(f))
			if err != nil {
				t.Fatalf("saved test cases are missing: %v", err)
			}
			cases, err := core.ParseTestCases(testsFile(f), testRaw)
			if err != nil {
				t.Fatal(err)
			}
			if len(cases) < 3 {
				t.Fatalf("expected at least 3 test cases, found %d", len(cases))
			}
			rep := p.RunTests(cases)
			if !rep.Passed {
				t.Errorf("%d of %d test cases failed:\n%s", rep.Failed, rep.Total, rep.Summary())
			}
		})
	}
}

// Every test file belongs to a policy, and every file of the folder is named
// in the README index.
func TestFolderIsComplete(t *testing.T) {
	policies := map[string]bool{}
	for _, f := range policyFiles(t) {
		policies[f] = true
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatalf("README.md is missing: %v", err)
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		if !strings.Contains(string(readme), name) {
			t.Errorf("%s is not referenced in README.md", name)
		}
		if strings.HasSuffix(name, ".tests.json") {
			if !policies[strings.TrimSuffix(name, ".tests.json")+".json"] {
				t.Errorf("%s has no policy file beside it", name)
			}
		} else if name == bundleFile {
			continue
		} else if !policies[name] {
			t.Errorf("%s is neither a policy (*%s), a test file nor the import bundle", name, policySuffix)
		}
	}
}

// bundleFile is every example in one export file, for Studio's Import and
// `pm import`. project-guardrail is left out: it refers to
// company-guardrail, which has to be published in the target first.
const bundleFile = "all-examples.export.json"

// The bundle holds the documents and test cases of the files, no more and no
// less, so that it cannot drift from them.
func TestBundleMatchesTheFiles(t *testing.T) {
	raw, err := os.ReadFile(bundleFile)
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Format   string `json:"format"`
		Policies []struct {
			Document map[string]any   `json:"document"`
			Tests    []map[string]any `json:"tests"`
		} `json:"policies"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	if env.Format != "policy-manager.export/v1" {
		t.Errorf("format %q", env.Format)
	}
	inBundle := map[string]bool{}
	for _, p := range env.Policies {
		id, _ := p.Document["id"].(string)
		inBundle[id] = true
		file := id + policySuffix
		var doc map[string]any
		b, err := os.ReadFile(file)
		if err != nil {
			t.Errorf("%s: %v", id, err)
			continue
		}
		json.Unmarshal(b, &doc)
		if !reflect.DeepEqual(doc, p.Document) {
			t.Errorf("%s: the document in %s differs from %s", id, bundleFile, file)
		}
		var tests struct {
			Tests []map[string]any `json:"tests"`
		}
		b, _ = os.ReadFile(strings.TrimSuffix(file, ".json") + ".tests.json")
		json.Unmarshal(b, &tests)
		if !reflect.DeepEqual(tests.Tests, p.Tests) {
			t.Errorf("%s: the test cases in %s differ from the tests file", id, bundleFile)
		}
	}
	for _, f := range policyFiles(t) {
		id := strings.TrimSuffix(f, policySuffix)
		if !inBundle[id] && id != "project-guardrail" {
			t.Errorf("%s is not in %s", f, bundleFile)
		}
	}
}
