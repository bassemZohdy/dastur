package importer_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// TestRegoAcceptsNoFileOPARejects checks every module of testdata/rego/shapes
// with `opa check`. A file that OPA rejects must be an error from Rego, or have
// no draft for any unit: the importer never makes a draft from a file that is
// not Rego. Skipped without an opa binary, as TestRegoAgainstOPA is; a named
// binary that cannot run fails.
func TestRegoAcceptsNoFileOPARejects(t *testing.T) {
	bin := os.Getenv("DASTUR_TEST_OPA")
	if bin == "" {
		found, err := exec.LookPath("opa")
		if err != nil {
			t.Skip("no opa binary: set DASTUR_TEST_OPA or put opa on the PATH")
		}
		bin = found
	}
	if out, err := exec.Command(bin, "version").CombinedOutput(); err != nil {
		t.Fatalf("the opa binary %s does not run: %v: %s", bin, err, out)
	}
	files, err := filepath.Glob(filepath.Join("testdata", "rego", "shapes", "*.rego"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no shapes under testdata/rego/shapes: %v", err)
	}
	var rejected, accepted, refusedAsError, refusedAsNoDraft int
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if exec.Command(bin, "check", f).Run() == nil {
			accepted++
			continue
		}
		rejected++
		res, err := importer.Rego(src, importer.Options{})
		if err != nil {
			refusedAsError++
			continue
		}
		for _, p := range res.Policies {
			if p.Document != nil {
				t.Errorf("%s: OPA rejects the file and the importer makes a draft for %s", filepath.Base(f), p.Source)
			}
		}
		refusedAsNoDraft++
	}
	t.Logf("shapes: files=%d OPA accepts=%d OPA rejects=%d (importer error=%d, no draft=%d)", len(files), accepted, rejected, refusedAsError, refusedAsNoDraft)
}
