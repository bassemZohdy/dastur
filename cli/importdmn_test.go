package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/cli"
)

// FEAT-018.2: dastur import --from dmn sends a DMN file to Studio and
// prints the report of its decisions.

const dmnDir = "../studio-api/testdata/dmn/"

func TestImportDMN(t *testing.T) {
	to := newStudio(t)
	two := filepath.Join(dmnDir, "two-decisions.dmn")

	// Dry run: the lines of each decision, and nothing stored.
	code, out, errOut := run(t, to, "import", "--from", "dmn", "--dry-run", two)
	if code != cli.ExitOK || !strings.Contains(out, "tier-discount: created") || !strings.Contains(out, "large-order: created") || !strings.Contains(out, "Dry run") {
		t.Fatalf("dry run: %d %s %s", code, out, errOut)
	}
	if code, out, _ := run(t, to, "export"); code != cli.ExitOK || strings.Contains(out, "tier-discount") {
		t.Fatalf("a dry run stored something: %d %s", code, out)
	}

	// The import: two drafts, and the warnings of each policy.
	code, out, errOut = run(t, to, "import", "--from", "dmn", two)
	if code != cli.ExitOK || !strings.Contains(out, "Imported 2 draft(s)") || !strings.Contains(out, "warning: tier-discount: EQUIVALENCE_NOT_CHECKED") {
		t.Fatalf("import: %d %s %s", code, out, errOut)
	}

	// The same file again is a conflict, which fails and stores nothing new.
	if code, out, _ := run(t, to, "import", "--from", "dmn", two); code != cli.ExitFailed || !strings.Contains(out, "tier-discount: conflict") {
		t.Errorf("conflict: %d %s", code, out)
	}
	if code, out, _ := run(t, to, "import", "--from", "dmn", "--on-existing", "skip", two); code != cli.ExitOK || !strings.Contains(out, "tier-discount: skipped") {
		t.Errorf("skip: %d %s", code, out)
	}
}

// A refused decision fails the command (1), and the others are still drafts.
func TestImportDMNRefusedDecision(t *testing.T) {
	to := newStudio(t)
	file := filepath.Join(dmnDir, "one-refused.dmn")

	code, out, errOut := run(t, to, "import", "--from", "dmn", file)
	if code != cli.ExitFailed {
		t.Fatalf("exit %d, want %d: %s %s", code, cli.ExitFailed, out, errOut)
	}
	if !strings.Contains(out, "any-hits: refused") || !strings.Contains(out, "refused: any-hits: ") || !strings.Contains(out, "Imported 1 draft(s)") {
		t.Errorf("report: %s", out)
	}
	if code, out, _ := run(t, to, "export", "tier-discount"); code != cli.ExitOK || !strings.Contains(out, "tier-discount") {
		t.Errorf("the translated decision is a draft: %d %s", code, out)
	}
	if code, _, _ := run(t, to, "export", "any-hits"); code != cli.ExitError {
		t.Errorf("a refused decision is not stored: %d", code)
	}
}

func TestImportDMNJSONReport(t *testing.T) {
	to := newStudio(t)
	code, out, errOut := run(t, to, "import", "--from", "dmn", "--dry-run", "--json", filepath.Join(dmnDir, "two-decisions.dmn"))
	if code != cli.ExitOK || !strings.Contains(out, `"subset": "dmn/1"`) || !strings.Contains(out, `"language": "dmn"`) {
		t.Errorf("json: %d %s %s", code, out, errOut)
	}
}

func TestImportDMNUsage(t *testing.T) {
	to := newStudio(t)
	two := filepath.Join(dmnDir, "two-decisions.dmn")
	if code, _, errOut := run(t, to, "import", "--from", "xml", two); code != cli.ExitError || !strings.Contains(errOut, "dmn") {
		t.Errorf("unknown --from: %d %s", code, errOut)
	}
	if code, _, errOut := run(t, to, "import", "--namespace", "pricing", two); code != cli.ExitError || !strings.Contains(errOut, "--from dmn") {
		t.Errorf("--namespace without --from dmn: %d %s", code, errOut)
	}
	if code, _, _ := run(t, to, "import", "--from", "dmn", filepath.Join(dmnDir, "missing.dmn")); code != cli.ExitError {
		t.Errorf("missing file: %d", code)
	}
}
