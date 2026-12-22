package studio

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// The import of a file in another language (ADR-044): a translator turns the
// file into policies, and the policies go through the JSON import's own path.
// Every language has one entry point (ImportDMN, ImportCedar, ImportRego) and shares this
// file, so that the report, the audit entry and the origin read the same for
// each. A refused unit does not stop the others, and the importer never publishes.

// The languages an import reads, as the report and the audit entry name them.
const (
	dmnLanguage   = "dmn"
	cedarLanguage = "cedar"
	regoLanguage  = "rego"
)

// translation is what an import entry keeps from its translation.
type translation struct {
	language string          // dmn, cedar or rego
	subset   string          // the subset version the translation followed, e.g. dmn/1
	unit     string          // the unit of the file the draft came from: a DMN decision or a Rego rule; empty when the file names none
	warnings []ImportFinding // what the draft keeps and states
	refusals []ImportFinding // why the unit is outside the subset; a refused entry has no document
}

// refusedMessage says, for a refused entry, why it is not imported.
func (t *translation) refusedMessage() string {
	switch t.language {
	case cedarLanguage:
		return "the policy set is outside the subset of the language and is not imported"
	case regoLanguage:
		return "the rule is outside the subset of the language and is not imported"
	}
	return "the decision is outside the subset of the language and is not imported"
}

// translatedEntry turns one translated policy into an import entry. The
// document of a translated policy gets the namespace of the import, when it
// has one. A refused policy has no document: the import reports it.
func translatedEntry(p importer.Policy, t *translation, namespace string) importEntry {
	en := importEntry{id: p.ID, source: t}
	switch {
	case p.Document == nil:
		// Refused: no document, and importEntry reports the refusals.
	case !validID(p.ID):
		en.problem = &core.Issue{Severity: "error", Code: "MALFORMED", Path: "/id", Message: fmt.Sprintf("the unit '%s' has no valid policy id", p.Source)}
	default:
		if namespace != "" {
			p.Document["namespace"] = namespace
		}
		en.document = mustJSONBytes(p.Document)
	}
	return en
}

// importTranslated stores the entries of a translated import, and names the
// language and the subset in the report.
func (s *Service) importTranslated(ctx context.Context, entries []importEntry, language, subset string, opt ImportOptions, perm ImportPermissions) (*ImportReport, *Error) {
	rep, e := s.runImport(ctx, entries, nil, importExtras{}, opt, perm)
	if e != nil {
		return nil, e
	}
	rep.Source = &ImportSource{Language: language, Subset: subset}
	return rep, nil
}

// translationError names an error of a translator for the caller. A file over
// a limit of the importer is REQUEST_TOO_LARGE, and nothing else is: any other
// error says the file is not in the language, with the translator's message.
func translationError(language string, err error) *Error {
	msg := strings.TrimPrefix(err.Error(), "importer: ")
	if errors.Is(err, importer.ErrLimit) {
		return errf(CodeTooLarge, "%s", msg)
	}
	return errf(CodeMalformed, "this is not a %s this Studio can import: %s", languageLabel(language), msg)
}

// languageLabel names a language for a message.
func languageLabel(language string) string {
	switch language {
	case dmnLanguage:
		return "DMN file"
	case cedarLanguage:
		return "Cedar policy set"
	case regoLanguage:
		return "Rego module"
	}
	return language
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
