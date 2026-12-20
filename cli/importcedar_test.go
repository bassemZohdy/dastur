package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/cli"
)

// FEAT-018.5: dastur import --from cedar sends a Cedar policy set to Studio,
// with the id of its draft and the mapping of its request.

const cedarDir = "../studio-api/importer/cedarcheck/testdata/cedar/"

func TestImportCedar(t *testing.T) {
	to := newStudio(t)
	access := cedarDir + "access.cedar"

	code, out, errOut := run(t, to, "import", "--from", "cedar", "--policy-id", "docs-access", "--dry-run", access)
	if code != cli.ExitOK || !strings.Contains(out, "docs-access: created") || !strings.Contains(out, "warning: docs-access: CEDAR_ERROR_SKIPPED") || !strings.Contains(out, "Dry run") {
		t.Fatalf("dry run: %d %s %s", code, out, errOut)
	}
	if code, out, _ := run(t, to, "export"); code != cli.ExitOK || strings.Contains(out, "docs-access") {
		t.Fatalf("a dry run stored something: %d %s", code, out)
	}
	code, out, errOut = run(t, to, "import", "--from", "cedar", "--policy-id", "docs-access", access)
	if code != cli.ExitOK || !strings.Contains(out, "Imported 1 draft(s)") {
		t.Fatalf("import: %d %s %s", code, out, errOut)
	}
	if code, out, _ := run(t, to, "import", "--from", "cedar", "--policy-id", "docs-access", access); code != cli.ExitFailed || !strings.Contains(out, "docs-access: conflict") {
		t.Errorf("conflict: %d %s", code, out)
	}
	if code, out, _ := run(t, to, "import", "--from", "cedar", "--policy-id", "docs-access", "--on-existing", "skip", access); code != cli.ExitOK || !strings.Contains(out, "docs-access: skipped") {
		t.Errorf("skip: %d %s", code, out)
	}
}

// A mapping file, as JSON or as YAML, gives the paths of the request. Its
// policyId must agree with --policy-id when both are given.
func TestImportCedarMappingFile(t *testing.T) {
	dir := t.TempDir()
	access := cedarDir + "access.cedar"
	jsonMap := write(t, dir, "mapping.json", `{"principal": {"id": "who.key"}}`)
	yamlMap := write(t, dir, "mapping.yaml", "principal:\n  id: who.key\n")
	agreeing := write(t, dir, "agree.json", `{"policyId": "docs-access", "principal": {"id": "who.key"}}`)
	conflicting := write(t, dir, "other.json", `{"policyId": "other-id"}`)

	to := newStudio(t)
	for id, m := range map[string]string{"cedar-json": jsonMap, "cedar-yaml": yamlMap} {
		if code, out, errOut := run(t, to, "import", "--from", "cedar", "--policy-id", id, "--mapping", m, "--dry-run", access); code != cli.ExitOK || !strings.Contains(out, id+": created") {
			t.Errorf("mapping %s: %d %s %s", m, code, out, errOut)
		}
	}
	if code, out, errOut := run(t, to, "import", "--from", "cedar", "--mapping", agreeing, "--dry-run", access); code != cli.ExitOK || !strings.Contains(out, "docs-access: created") {
		t.Errorf("the mapping's policyId: %d %s %s", code, out, errOut)
	}
	if code, _, errOut := run(t, to, "import", "--from", "cedar", "--policy-id", "docs-access", "--mapping", conflicting, access); code != cli.ExitError || !strings.Contains(errOut, "differ") {
		t.Errorf("--policy-id and the mapping's policyId differ: %d %s", code, errOut)
	}
}

func TestImportCedarRefusedAndSyntaxError(t *testing.T) {
	to := newStudio(t)
	code, out, errOut := run(t, to, "import", "--from", "cedar", "--policy-id", "docs-access", "../studio-api/importer/testdata/cedar/refused-scope.cedar")
	if code != cli.ExitFailed || !strings.Contains(out, "docs-access: refused") || !strings.Contains(out, "refused: docs-access: SCOPE_IN") {
		t.Errorf("refused set: %d %s %s", code, out, errOut)
	}
	if code, out, _ := run(t, to, "export", "docs-access"); code != cli.ExitError {
		t.Errorf("a refused set stores nothing: %d %s", code, out)
	}
	if code, _, errOut := run(t, to, "import", "--from", "cedar", "--policy-id", "docs-access", "../studio-api/importer/testdata/cedar/syntax.cedar"); code != cli.ExitError || !strings.Contains(errOut, "line") {
		t.Errorf("syntax error: %d %s", code, errOut)
	}
}

func TestImportCedarUsage(t *testing.T) {
	to := newStudio(t)
	access := cedarDir + "access.cedar"
	if code, _, errOut := run(t, to, "import", "--from", "cedar", access); code != cli.ExitError || !strings.Contains(errOut, "--policy-id") {
		t.Errorf("no policy id: %d %s", code, errOut)
	}
	if code, _, errOut := run(t, to, "import", "--from", "dmn", "--policy-id", "x", access); code != cli.ExitError || !strings.Contains(errOut, "--from cedar") {
		t.Errorf("--policy-id for DMN: %d %s", code, errOut)
	}
	if code, _, errOut := run(t, to, "import", "--from", "xml", access); code != cli.ExitError || !strings.Contains(errOut, "cedar") {
		t.Errorf("unknown --from: %d %s", code, errOut)
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run(t, to, "import", "--from", "cedar", "--policy-id", "x", "--mapping", bad, access); code != cli.ExitError {
		t.Errorf("a mapping that is not JSON: %d", code)
	}
}
