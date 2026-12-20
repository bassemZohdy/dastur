package importer_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// A file over a limit matches ErrLimit; a file outside the language does not.
func TestLimitErrorsMatchErrLimit(t *testing.T) {
	_, err := importer.DMN(make([]byte, 100), importer.Options{MaxBytes: 10})
	if !errors.Is(err, importer.ErrLimit) || !strings.Contains(err.Error(), "over the limit of 10") {
		t.Errorf("DMN size: %v", err)
	}
	_, err = importer.Cedar([]byte(strings.Repeat("permit (principal, action, resource);\n", 3)), importer.CedarMapping{PolicyID: "x"}, importer.Options{MaxRules: 2})
	if !errors.Is(err, importer.ErrLimit) || !strings.Contains(err.Error(), "over the limit of 2") {
		t.Errorf("Cedar policies: %v", err)
	}
	_, err = importer.Cedar(make([]byte, 100), importer.CedarMapping{PolicyID: "x"}, importer.Options{MaxBytes: 10})
	if !errors.Is(err, importer.ErrLimit) {
		t.Errorf("Cedar size: %v", err)
	}
}

func TestNotInTheLanguageIsNotALimit(t *testing.T) {
	_, err := importer.DMN([]byte("<root/>"), importer.Options{})
	if err == nil || errors.Is(err, importer.ErrLimit) {
		t.Errorf("a file that is not DMN: %v", err)
	}
	_, err = importer.Cedar([]byte("permit (principal"), importer.CedarMapping{PolicyID: "x"}, importer.Options{})
	if err == nil || errors.Is(err, importer.ErrLimit) {
		t.Errorf("a syntax error: %v", err)
	}
}
