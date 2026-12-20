package studio

import (
	"context"
	"fmt"
	"strings"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// The DMN import (FEAT-018.2, ADR-044): a DMN file is translated by the
// importer, one policy per decision, and the translated policies go through
// the JSON import's own path (validation, namespaces, permissions, onExisting,
// the all-or-nothing store). A decision outside the subset is reported as
// refused and does not stop the others. The importer never publishes.

// dmnLanguage is the source language of a DMN import, as the report and the audit entry name it.
const dmnLanguage = "dmn"

// dmnSource is what a translated entry keeps from its translation.
type dmnSource struct {
	decision string          // the id of the decision in the file
	subset   string          // the subset version of the importer, e.g. dmn/1
	warnings []ImportFinding // what the draft keeps and states
	refusals []ImportFinding // why the decision is outside the subset; a refused entry has no document
}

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
		return nil, dmnError(err)
	}
	rep, e := s.runImport(ctx, s.dmnEntries(res, namespace), nil, importExtras{}, opt, perm)
	if e != nil {
		return nil, e
	}
	rep.Source = &ImportSource{Language: dmnLanguage, Subset: res.SubsetVersion}
	return rep, nil
}

// dmnError names a translation error for the caller. The importer's limits
// read "over the limit"; anything else says the bytes are not DMN.
func dmnError(err error) *Error {
	msg := strings.TrimPrefix(err.Error(), "importer: ")
	if strings.Contains(msg, "over the limit") {
		return errf(CodeTooLarge, "%s", msg)
	}
	return errf(CodeMalformed, "the file is not a DMN file this Studio can import: %s", msg)
}

// dmnEntries turns the translated decisions into import entries, in file
// order. A translated document gets the namespace of the import.
func (s *Service) dmnEntries(res importer.Result, namespace string) []importEntry {
	out := make([]importEntry, 0, len(res.Policies))
	for _, p := range res.Policies {
		en := importEntry{id: p.ID, dmn: &dmnSource{
			decision: p.Source, subset: res.SubsetVersion,
			warnings: findings(p.Warnings), refusals: findings(p.Refusals),
		}}
		switch {
		case p.Document == nil:
			// Refused: no document, and importEntry reports it.
		case !validID(p.ID):
			en.problem = &core.Issue{Severity: "error", Code: "MALFORMED", Path: "/id", Message: fmt.Sprintf("the decision '%s' has no valid policy id", p.Source)}
		default:
			if namespace != "" {
				p.Document["namespace"] = namespace
			}
			en.document = mustJSONBytes(p.Document)
		}
		out = append(out, en)
	}
	return out
}

// findings converts the importer's findings; the empty list is not nil, so
// that an audit entry carries an array.
func findings(in []importer.Finding) []ImportFinding {
	out := make([]ImportFinding, 0, len(in))
	for _, f := range in {
		out = append(out, ImportFinding{Code: f.Code, Message: f.Message, At: f.At})
	}
	return out
}
