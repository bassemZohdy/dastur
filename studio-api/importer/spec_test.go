package importer_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// The written subset names every warning and every refusal the code can give,
// so a reader of spec/import-dmn.md knows each one (done when of FEAT-018.1).
func TestSubsetDocumentNamesEveryCode(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "import-dmn.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	for _, code := range append(append([]string{}, importer.WarningCodes...), importer.RefusalCodes...) {
		if !strings.Contains(doc, "`"+code+"`") {
			t.Errorf("spec/import-dmn.md does not name %s", code)
		}
	}
}
