package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/cli"
)

// FEAT-026.2: dastur import --from rego sends a Rego module to Studio and
// prints the report of its rules. The module names each policy, so the
// command takes no --policy-id and no --mapping.

const regoDir = "../studio-api/testdata/rego/"

func TestImportRego(t *testing.T) {
	to := newStudio(t)
	authz := filepath.Join(regoDir, "authz.rego")

	// Dry run: the line of each rule, and nothing stored.
	code, out, errOut := run(t, to, "import", "--from", "rego", "--dry-run", authz)
	if code != cli.ExitOK || !strings.Contains(out, "authz-allow: created") || !strings.Contains(out, "authz-large-payment: created") || !strings.Contains(out, "Dry run") {
		t.Fatalf("dry run: %d %s %s", code, out, errOut)
	}
	if code, out, _ := run(t, to, "export"); code != cli.ExitOK || strings.Contains(out, "authz-allow") {
		t.Fatalf("a dry run stored something: %d %s", code, out)
	}

	// The import: two drafts, and the warnings of each policy.
	code, out, errOut = run(t, to, "import", "--from", "rego", authz)
	if code != cli.ExitOK || !strings.Contains(out, "Imported 2 draft(s)") || !strings.Contains(out, "warning: authz-allow: EQUIVALENCE_NOT_CHECKED") {
		t.Fatalf("import: %d %s %s", code, out, errOut)
	}

	// The same module again is a conflict, which fails and stores nothing new.
	if code, out, _ := run(t, to, "import", "--from", "rego", authz); code != cli.ExitFailed || !strings.Contains(out, "authz-allow: conflict") {
		t.Errorf("conflict: %d %s", code, out)
	}
	if code, out, _ := run(t, to, "import", "--from", "rego", "--on-existing", "skip", authz); code != cli.ExitOK || !strings.Contains(out, "authz-allow: skipped") {
		t.Errorf("skip: %d %s", code, out)
	}
}

// A refused rule fails the command (1), and the other rule is still a draft.
func TestImportRegoRefusedRule(t *testing.T) {
	to := newStudio(t)
	file := filepath.Join(regoDir, "one-refused.rego")

	code, out, errOut := run(t, to, "import", "--from", "rego", file)
	if code != cli.ExitFailed {
		t.Fatalf("exit %d, want %d: %s %s", code, cli.ExitFailed, out, errOut)
	}
	if !strings.Contains(out, "authz-limit: refused") || !strings.Contains(out, "refused: authz-limit: FUNCTION") || !strings.Contains(out, "Imported 1 draft(s)") {
		t.Errorf("report: %s", out)
	}
	if code, out, _ := run(t, to, "export", "authz-allow"); code != cli.ExitOK || !strings.Contains(out, "authz-allow") {
		t.Errorf("the translated rule is a draft: %d %s", code, out)
	}
	if code, _, _ := run(t, to, "export", "authz-limit"); code != cli.ExitError {
		t.Errorf("a refused rule is not stored: %d", code)
	}
}

// A module with a syntax error is refused with its line and column, and nothing is stored.
func TestImportRegoSyntaxError(t *testing.T) {
	to := newStudio(t)
	code, _, errOut := run(t, to, "import", "--from", "rego", filepath.Join(regoDir, "broken.rego"))
	if code != cli.ExitError || !strings.Contains(errOut, "line") || !strings.Contains(errOut, "column") {
		t.Errorf("syntax error: %d %s", code, errOut)
	}
}

func TestImportRegoJSONReport(t *testing.T) {
	to := newStudio(t)
	code, out, errOut := run(t, to, "import", "--from", "rego", "--dry-run", "--json", filepath.Join(regoDir, "authz.rego"))
	if code != cli.ExitOK || !strings.Contains(out, `"subset": "rego/1"`) || !strings.Contains(out, `"language": "rego"`) {
		t.Errorf("json: %d %s %s", code, out, errOut)
	}
}

// --policy-id and --mapping name a draft or a request, which a Rego module
// does not need: the command refuses them with a message that says so.
func TestImportRegoUsage(t *testing.T) {
	to := newStudio(t)
	authz := filepath.Join(regoDir, "authz.rego")
	for _, flag := range [][]string{{"--policy-id", "x"}, {"--mapping", authz}} {
		args := append([]string{"import", "--from", "rego"}, flag...)
		args = append(args, authz)
		if code, _, errOut := run(t, to, args...); code != cli.ExitError || !strings.Contains(errOut, "rego") || !strings.Contains(errOut, "names") {
			t.Errorf("%v with rego: %d %s", flag, code, errOut)
		}
	}
	if code, _, errOut := run(t, to, "import", "--from", "xml", authz); code != cli.ExitError || !strings.Contains(errOut, "rego") {
		t.Errorf("unknown --from names rego: %d %s", code, errOut)
	}
	if code, _, errOut := run(t, to, "import", "--namespace", "pricing", authz); code != cli.ExitError || !strings.Contains(errOut, "rego") {
		t.Errorf("--namespace without --from: %d %s", code, errOut)
	}
}
