package sdk_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The SDKs take the product's version (ADR-037): versions.sh passes on the
// repository and fails, naming the file, when a declaration differs from
// VERSION.
func TestVersionsScript(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("bash", "versions.sh", root).CombinedOutput(); err != nil {
		t.Fatalf("the repository's SDKs disagree with VERSION: %v\n%s", err, out)
	}

	declarations := []string{
		"sdk/typescript/package.json",
		"sdk/python/pyproject.toml",
		"sdk/python/policy_manager/__init__.py",
		"sdk/java/pom.xml",
	}
	dir := t.TempDir()
	for _, f := range append([]string{"VERSION"}, declarations...) {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte("9.9.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", "versions.sh", dir).CombinedOutput()
	if err == nil {
		t.Fatalf("a VERSION that differs from the declarations must fail:\n%s", out)
	}
	for _, f := range declarations {
		if !strings.Contains(string(out), f) {
			t.Errorf("the failure does not name %s:\n%s", f, out)
		}
	}
}
