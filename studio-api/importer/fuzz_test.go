package importer_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// seedFiles adds every file matching the pattern under testdata as a seed of the fuzz target.
func seedFiles(f *testing.F, pattern string) {
	f.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", pattern))
	if err != nil {
		f.Fatal(err)
	}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(raw)
	}
}

// FuzzCedar checks that no Cedar file makes the translator panic, and that a
// translated document is a value the translator produced, not a partial one.
// Run with: go test -fuzz=FuzzCedar -fuzztime=60s ./importer/
func FuzzCedar(f *testing.F) {
	seedFiles(f, filepath.Join("cedar", "*"))
	f.Fuzz(func(t *testing.T, file []byte) {
		res, err := importer.Cedar(file, importer.CedarMapping{PolicyID: "fuzz"}, importer.Options{MaxBytes: 1 << 16})
		if err != nil {
			return
		}
		for _, p := range res.Policies {
			if p.Document == nil && len(p.Refusals) == 0 {
				t.Fatalf("policy %s has neither a document nor a refusal", p.ID)
			}
		}
	})
}

// FuzzDMN checks that no DMN file makes the translator panic.
// Run with: go test -fuzz=FuzzDMN -fuzztime=60s ./importer/
func FuzzDMN(f *testing.F) {
	seedFiles(f, filepath.Join("engine", "*.dmn"))
	seedFiles(f, "*.dmn")
	f.Fuzz(func(t *testing.T, file []byte) {
		res, err := importer.DMN(file, importer.Options{MaxBytes: 1 << 16})
		if err != nil {
			return
		}
		for _, p := range res.Policies {
			if p.Document == nil && len(p.Refusals) == 0 {
				t.Fatalf("policy %s has neither a document nor a refusal", p.ID)
			}
		}
	})
}
