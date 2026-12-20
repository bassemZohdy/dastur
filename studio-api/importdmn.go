package studio

import (
	"context"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// The DMN import (FEAT-018.2, ADR-044): a DMN file is translated by the
// importer, one policy per decision, and the translated policies go through
// the shared translated import (importtranslated.go).

// ImportDMN creates or replaces drafts from a DMN file. namespace, when not
// empty, is the namespace of every draft (a DMN file names none). The
// options and the permissions are those of Import; includeProfiles does not
// apply, because a DMN file has no profiles.
// It returns an error (CodeMalformed or CodeTooLarge) when the bytes are not
// a DMN file or a file-level limit of the importer is exceeded; nothing is
// stored then.
func (s *Service) ImportDMN(ctx context.Context, file []byte, namespace string, opt ImportOptions, perm ImportPermissions) (*ImportReport, *Error) {
	opt, e := checkImportOptions(opt)
	if e != nil {
		return nil, e
	}
	res, err := importer.DMN(file, importer.Options{MaxBytes: s.MaxPolicyBytes})
	if err != nil {
		return nil, translationError(dmnLanguage, err)
	}
	entries := make([]importEntry, 0, len(res.Policies))
	for _, p := range res.Policies {
		t := &translation{language: dmnLanguage, subset: res.SubsetVersion, unit: p.Source, warnings: findings(p.Warnings), refusals: findings(p.Refusals)}
		entries = append(entries, translatedEntry(p, t, namespace))
	}
	return s.importTranslated(ctx, entries, dmnLanguage, res.SubsetVersion, opt, perm)
}
