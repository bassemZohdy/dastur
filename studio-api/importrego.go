package studio

import (
	"context"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// The Rego import (FEAT-026.2, ADR-044, subset rego/1): a Rego module is
// translated by the importer, one policy per rule name, and the translated
// policies go through the shared translated import (importtranslated.go).

// ImportRego creates or replaces drafts from a Rego module. namespace, when
// not empty, is the namespace of every draft. The module names its own units
// (<package>.<rule>), so there is no mapping and no policy id. The options and
// the permissions are those of Import; includeProfiles does not apply.
// It returns an error (CodeMalformed or CodeTooLarge) when the bytes are not
// a Rego module or a file-level limit of the importer is exceeded; nothing is
// stored then.
func (s *Service) ImportRego(ctx context.Context, file []byte, namespace string, opt ImportOptions, perm ImportPermissions) (*ImportReport, *Error) {
	opt, e := checkImportOptions(opt)
	if e != nil {
		return nil, e
	}
	res, err := importer.Rego(file, importer.Options{MaxBytes: s.MaxPolicyBytes})
	if err != nil {
		return nil, translationError(regoLanguage, err)
	}
	entries := make([]importEntry, 0, len(res.Policies))
	for _, p := range res.Policies {
		t := &translation{language: regoLanguage, subset: res.SubsetVersion, unit: p.Source, warnings: findings(p.Warnings), refusals: findings(p.Refusals)}
		entries = append(entries, translatedEntry(p, t, namespace))
	}
	return s.importTranslated(ctx, entries, regoLanguage, res.SubsetVersion, opt, perm)
}
