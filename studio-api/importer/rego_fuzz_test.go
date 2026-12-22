package importer_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// regoFuzzLimit is the longest one input may take, from the importer to the
// compile of each draft in core. A slower input fails the run and names its
// size, so that a slow input is reported and not taken for a stall.
const regoFuzzLimit = 5 * time.Second

// FuzzRego checks that Rego never panics on any bytes, that its only errors
// are syntax errors and limit errors, that every draft it produces compiles
// with core, and that each input takes less than regoFuzzLimit. Run it locally with:
//
//	go test -run '^$' -fuzz FuzzRego -fuzztime 60s -parallel 1 ./studio-api/importer/
func FuzzRego(f *testing.F) {
	seeds, _ := filepath.Glob(filepath.Join("testdata", "rego", "diff", "*.rego"))
	for _, s := range seeds {
		raw, err := os.ReadFile(s)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(raw)
	}
	f.Add([]byte("package a\n\nx if { input.a == 1 }\n"))
	f.Add([]byte("package a\n\nx := true if input.b < 3 else := false if input.c in [\"x\"]\n"))
	f.Add([]byte("package a\n\ndefault x := false\n"))
	f.Add([]byte("package a\n\nx if { \"\\ud800\" == input.s }\n"))
	f.Add([]byte("package a\n\nx if {\n  input.a\n  [\"b\"]\n}\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		start := time.Now()
		res, err := importer.Rego(data, importer.Options{MaxBytes: 1 << 16})
		if err != nil {
			if !errors.Is(err, importer.ErrLimit) && !strings.Contains(err.Error(), "Rego syntax error") && !strings.Contains(err.Error(), "has no rule") {
				t.Fatalf("unexpected error: %v", err)
			}
		} else {
			for _, p := range res.Policies {
				if p.Document != nil {
					compile(t, p.Document)
				}
			}
		}
		if elapsed := time.Since(start); elapsed > regoFuzzLimit {
			t.Fatalf("an input of %d bytes took %v, over the limit of %v", len(data), elapsed, regoFuzzLimit)
		}
	})
}
