package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core"
)

// Import and export of policies (TASK-031). The file is an envelope that
// carries the documents, their saved test cases and the shared outcome
// types they name. Publishing history, the audit log and what runs in an
// environment are not exported, and an import never publishes: it creates
// drafts, which the usual validation, review and publish steps then take.

// FormatExport is the value of "format" in an export file.
const FormatExport = "dastur.export/v1"

// ActionImport is the audit action of a draft that an import created or
// replaced.
const ActionImport = "policy.import"

// What an import does with a policy that already exists.
const (
	OnExistingFail    = "fail"
	OnExistingSkip    = "skip"
	OnExistingReplace = "replace"
)

// The results of an import, per policy.
const (
	ImportCreated  = "created"
	ImportReplaced = "replaced"
	ImportSkipped  = "skipped"
	ImportConflict = "conflict"
	ImportInvalid  = "invalid"
	ImportRefused  = "refused" // a decision or rule outside the subset of its language (from=dmn, cedar or rego)
)

// The results of an import, per shared outcome type.
const (
	TypeCreated   = "created"   // registered
	TypeExists    = "exists"    // the Registry has this definition already
	TypeDiffers   = "differs"   // the Registry has another definition, which stays
	TypeForbidden = "forbidden" // missing, and the caller may not configure
	TypeInvalid   = "invalid"
)

// The results of an import, per custom profile (TypeCreated, TypeForbidden
// and TypeInvalid as above).
const (
	ProfileReplaced  = "replaced"
	ProfileUnchanged = "unchanged"
)

const maxImportPolicies = 500

type (
	// ExportEnvelope is an export file.
	ExportEnvelope struct {
		Format       string                `json:"format"`
		ExportedAt   time.Time             `json:"exportedAt"`
		Policies     []ExportedPolicy      `json:"policies"`
		OutcomeTypes []ExportedOutcomeType `json:"outcomeTypes"`
		// Profiles are the custom profiles (stored data); left out when
		// there are none or they were not asked for.
		Profiles []json.RawMessage `json:"profiles,omitempty"`
		// Models are the model declarations (latest versions): all of them
		// in an export of all policies, else those the policies name. A
		// reader that does not know the member ignores it.
		Models []json.RawMessage `json:"models,omitempty"`
		// Namespaces and Environments are this Studio's configuration, for
		// comparison only: an import never writes them.
		Namespaces   []Namespace `json:"namespaces"`
		Environments []string    `json:"environments"`
	}
	// ExportedPolicy is one policy of an export: the draft if there is
	// one, else the latest published version (Source says which).
	ExportedPolicy struct {
		Document json.RawMessage   `json:"document"`
		Tests    []json.RawMessage `json:"tests"`
		Source   string            `json:"source,omitempty"`
	}
	// ExportedOutcomeType is a shared outcome type that an exported
	// policy names.
	ExportedOutcomeType struct {
		Name        string         `json:"name"`
		Description string         `json:"description,omitempty"`
		Definition  map[string]any `json:"definition"`
	}

	// ImportOptions: OnExisting is fail, skip or replace; DryRun reports
	// what would happen and changes nothing.
	ImportOptions struct {
		OnExisting string
		DryRun     bool
		// IncludeProfiles also imports the custom profiles of the file.
		IncludeProfiles bool
	}
	// ImportPermissions is what the caller may do. The service leaves the
	// reading of roles to the transport.
	ImportPermissions struct {
		CanWrite     func(namespace string) bool
		CanConfigure bool // configure without a namespace limit
	}
	// ImportReport is the answer to an import.
	ImportReport struct {
		DryRun bool `json:"dryRun"`
		// Applied: the drafts and outcome types were stored. An import is
		// all or nothing: one conflict or invalid policy stops it.
		Applied      bool               `json:"applied"`
		Policies     []ImportResult     `json:"policies"`
		OutcomeTypes []ImportTypeResult `json:"outcomeTypes"`
		Profiles     []ImportTypeResult `json:"profiles"`
		// Models: each declaration of the file is stored as the next
		// version of its model when it differs.
		Models []ImportTypeResult `json:"models"`
		// Warnings are not errors: what differs between the file's
		// namespaces and environments and this Studio's, and profiles that
		// were left alone.
		Warnings []string `json:"warnings"`
		// Source is set for an import of another language (from=dmn, cedar or rego).
		Source *ImportSource `json:"source,omitempty"`
	}
	ImportResult struct {
		ID      string       `json:"id"`
		Action  string       `json:"action"`
		Message string       `json:"message,omitempty"`
		Issues  []core.Issue `json:"issues,omitempty"`
		Tests   int          `json:"tests"`
		// Warnings and Refusals come from a translation (from=dmn, cedar or rego): what the
		// draft keeps and states, and what put the decision out of the subset.
		Warnings []ImportFinding `json:"warnings,omitempty"`
		Refusals []ImportFinding `json:"refusals,omitempty"`
	}
	ImportTypeResult struct {
		Name    string `json:"name"`
		Action  string `json:"action"`
		Message string `json:"message,omitempty"`
	}
	// ImportSource names the language and subset version of a translated import.
	ImportSource struct {
		Language string `json:"language"`
		Subset   string `json:"subset"`
	}
	// ImportFinding is one warning or refusal of a translation. At names the element of the source file.
	ImportFinding struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		At      string `json:"at"`
	}
)

// outcomeTypeRef is the shared outcome type a document names, if any.
func outcomeTypeRef(doc []byte) string {
	var d struct {
		OutcomeType map[string]any `json:"outcomeType"`
	}
	if json.Unmarshal(doc, &d) != nil {
		return ""
	}
	name, _ := d.OutcomeType["ref"].(string)
	return name
}

// Export returns the policies in an envelope: those of ids, or every
// policy canRead allows when ids is empty. A policy that does not exist is
// NOT_FOUND; one the caller may not read is FORBIDDEN.
// With profiles, the custom profiles are in it too.
func (s *Service) Export(ctx context.Context, ids []string, canRead func(namespace string) bool, profiles bool) (*ExportEnvelope, *Error) {
	out := &ExportEnvelope{Format: FormatExport, ExportedAt: s.now(), Policies: []ExportedPolicy{}, OutcomeTypes: []ExportedOutcomeType{},
		Namespaces: append([]Namespace{}, s.Namespaces...), Environments: s.environments()}
	err := s.Store.View(ctx, func(tx Tx) error {
		explicit := len(ids) > 0
		if !explicit {
			var err error
			if ids, err = tx.PolicyIDs(); err != nil {
				return err
			}
		}
		types, err := s.outcomeTypes(tx)
		if err != nil {
			return err
		}
		seen, named := map[string]bool{}, map[string]bool{}
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			p, err := exportedPolicy(tx, id)
			if err != nil {
				return err
			}
			if p == nil {
				return errf(CodeNotFound, "policy '%s' does not exist", id)
			}
			if ns := namespaceOfDocument(p.Document); !canRead(ns) {
				if explicit {
					return forbiddenIn(PermRead, ns)
				}
				continue
			}
			out.Policies = append(out.Policies, *p)
			if ref := outcomeTypeRef(p.Document); ref != "" {
				named[ref] = true
			}
		}
		for name := range named {
			if o, ok := types[name]; ok {
				out.OutcomeTypes = append(out.OutcomeTypes, ExportedOutcomeType{Name: name, Description: o.Description, Definition: o.definition()})
			}
		}
		sort.Slice(out.OutcomeTypes, func(i, j int) bool { return out.OutcomeTypes[i].Name < out.OutcomeTypes[j].Name })
		if err := s.exportModels(tx, out, explicit); err != nil {
			return err
		}
		if profiles {
			stored, err := tx.Profiles()
			if err != nil {
				return err
			}
			pids := make([]string, 0, len(stored))
			for id := range stored {
				pids = append(pids, id)
			}
			sort.Strings(pids)
			for _, id := range pids {
				out.Profiles = append(out.Profiles, stored[id])
			}
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// exportedPolicy reads a policy for export; nil when it does not exist.
func exportedPolicy(tx Tx, id string) (*ExportedPolicy, error) {
	draft, err := tx.Draft(id)
	if err != nil {
		return nil, err
	}
	var doc, tests json.RawMessage
	var source string
	if draft != nil {
		doc, tests, source = draft.Document, draft.Tests, "draft"
	} else {
		latest, err := latestOf(tx, id)
		if err != nil || latest == nil {
			return nil, err
		}
		if doc, err = draftOf(latest.Document); err != nil {
			return nil, err
		}
		tests, source = latest.Tests, fmt.Sprintf("version %d", latest.Version)
	}
	view, err := testsView(id, tests)
	if err != nil {
		return nil, err
	}
	return &ExportedPolicy{Document: doc, Tests: view.Tests, Source: source}, nil
}

// importEntry is one policy of an import file, as far as it could be read.
type importEntry struct {
	id       string
	document json.RawMessage
	tests    json.RawMessage // {"tests":[...]}; nil when the file gave none
	problem  *core.Issue     // why the entry cannot be imported at all
	nTests   int
	source   *translation // set for an entry translated from another language
}

// importExtras are the members of an envelope beyond policies and outcome
// types: profiles to store, and namespaces and environments to compare.
type importExtras struct {
	profiles                       []json.RawMessage
	models                         []json.RawMessage
	namespaces                     []json.RawMessage
	environments                   []string
	hasNamespaces, hasEnvironments bool
}

type importTypeEntry struct {
	name string
	raw  json.RawMessage // OutcomeType JSON
	err  string
}

// parseImport reads the three forms an import takes: an envelope, one
// policy document, or an array of documents (or of envelope entries). A
// file that is none of them is MALFORMED_REQUEST; a single entry that is
// wrong is reported for that entry only.
func (s *Service) parseImport(raw json.RawMessage) ([]importEntry, []importTypeEntry, importExtras, *Error) {
	var extras importExtras
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, nil, extras, errf(CodeMalformed, "a JSON request body is required")
	}
	var items []json.RawMessage
	var types []ExportedOutcomeType
	switch raw[0] {
	case '[':
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, nil, extras, errf(CodeMalformed, "the import is not a JSON array")
		}
	case '{':
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(raw, &probe); err != nil {
			return nil, nil, extras, errf(CodeMalformed, "the import is not a JSON object")
		}
		if _, ok := probe["format"]; ok {
			// Members that this reader does not know are ignored, so that
			// the format can grow; the entries below stay strict.
			var env struct {
				Format       string                `json:"format"`
				ExportedAt   json.RawMessage       `json:"exportedAt"`
				Policies     []json.RawMessage     `json:"policies"`
				OutcomeTypes []ExportedOutcomeType `json:"outcomeTypes"`
				Profiles     []json.RawMessage     `json:"profiles"`
				Models       []json.RawMessage     `json:"models"`
				Namespaces   []json.RawMessage     `json:"namespaces"`
				Environments []string              `json:"environments"`
			}
			if err := json.Unmarshal(raw, &env); err != nil {
				return nil, nil, extras, errf(CodeMalformed, "the export file does not match its format: %s", trimJSONError(err))
			}
			if env.Format != FormatExport {
				return nil, nil, extras, errf(CodeMalformed, "unsupported format %q: this Studio reads %q", env.Format, FormatExport)
			}
			if env.Policies == nil {
				return nil, nil, extras, errf(CodeMalformed, "the export file has no 'policies'")
			}
			items, types = env.Policies, env.OutcomeTypes
			extras = importExtras{profiles: env.Profiles, models: env.Models, namespaces: env.Namespaces, environments: env.Environments, hasNamespaces: probe["namespaces"] != nil, hasEnvironments: probe["environments"] != nil}
		} else if _, ok := probe["id"]; ok {
			items = []json.RawMessage{raw}
		} else {
			return nil, nil, extras, errf(CodeMalformed, "the import is neither an export file ('format'), nor a policy document ('id'), nor an array of them")
		}
	default:
		return nil, nil, extras, errf(CodeMalformed, "the import must be a JSON object or array")
	}
	if len(items) > maxImportPolicies {
		return nil, nil, extras, errf(CodeTooLarge, "an import takes at most %d policies, this has %d", maxImportPolicies, len(items))
	}
	entries := make([]importEntry, 0, len(items))
	seen := map[string]bool{}
	for i, it := range items {
		e := s.parseEntry(i, it)
		if e.problem == nil && seen[e.id] {
			e.problem = &core.Issue{Severity: "error", Code: "DUPLICATE_ID", Path: "/id", Message: fmt.Sprintf("the file holds the policy '%s' twice", e.id)}
		}
		seen[e.id] = true
		entries = append(entries, e)
	}
	tys := make([]importTypeEntry, 0, len(types))
	for _, t := range types {
		def := map[string]any{"name": t.Name}
		if t.Description != "" {
			def["description"] = t.Description
		}
		for k, v := range t.Definition {
			def[k] = v
		}
		tys = append(tys, importTypeEntry{name: t.Name, raw: mustJSONBytes(def)})
	}
	return entries, tys, extras, nil
}

func trimJSONError(err error) string {
	return firstLineOf(errors.New(err.Error()))
}

// parseEntry reads one element: a policy document, or {document, tests}.
func (s *Service) parseEntry(i int, raw json.RawMessage) importEntry {
	e := importEntry{id: fmt.Sprintf("#%d", i+1)}
	bad := func(code, format string, a ...any) importEntry {
		e.problem = &core.Issue{Severity: "error", Code: code, Path: "", Message: fmt.Sprintf(format, a...)}
		return e
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return bad("MALFORMED", "entry %d is not a JSON object", i+1)
	}
	e.document = raw
	if d, ok := probe["document"]; ok {
		var entry struct {
			Document json.RawMessage `json:"document"`
			Tests    json.RawMessage `json:"tests"`
			Source   json.RawMessage `json:"source"`
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&entry); err != nil {
			return bad("MALFORMED", "entry %d does not match the export format: %s", i+1, trimJSONError(err))
		}
		e.document = d
		if entry.Tests != nil {
			e.tests = mustJSONBytes(map[string]any{"tests": json.RawMessage(entry.Tests)})
		}
	}
	doc, ee := s.decodeDocument(e.document)
	if ee != nil {
		code := "MALFORMED"
		if ee.Code == CodeTooLarge {
			code = "TOO_LARGE"
		}
		return bad(code, "entry %d: %s", i+1, ee.Message)
	}
	id, _ := doc["id"].(string)
	if !validID(id) {
		return bad("MALFORMED", "entry %d: document.id must be lower-case letters, digits and single hyphens, starting with a letter, at most %d characters", i+1, maxPolicyIDChars)
	}
	e.id = id
	if e.tests != nil {
		if s.MaxPolicyBytes > 0 && len(e.tests) > s.MaxPolicyBytes {
			return bad("TOO_LARGE", "the test cases of '%s' are larger than %d bytes", id, s.MaxPolicyBytes)
		}
		cases, err := core.ParseTestCases("tests.json", e.tests)
		if err != nil {
			return bad("TESTS", "the test cases of '%s' are not valid: %s", id, strings.TrimPrefix(err.Error(), "tests.json: "))
		}
		e.nTests = len(cases)
	}
	return e
}

var errImportRollback = errors.New("the import is not applied")

// storedSomething reports whether the import stored a draft, an outcome type,
// a model or a profile: what applied tells (ImportReport). An import that only
// refuses, skips or leaves unchanged its units stores nothing.
func storedSomething(rep *ImportReport) bool {
	for _, p := range rep.Policies {
		if p.Action == ImportCreated || p.Action == ImportReplaced {
			return true
		}
	}
	for _, list := range [][]ImportTypeResult{rep.OutcomeTypes, rep.Models, rep.Profiles} {
		for _, t := range list {
			if t.Action == TypeCreated || t.Action == ProfileReplaced {
				return true
			}
		}
	}
	return false
}

// Import creates or replaces drafts from an import file. It checks every
// policy with the validation a draft is saved with and a publish demands,
// and stores nothing unless all of them pass (or are skipped); with
// DryRun it stores nothing at all. It never publishes.
func (s *Service) Import(ctx context.Context, raw json.RawMessage, opt ImportOptions, perm ImportPermissions) (*ImportReport, *Error) {
	opt, e := checkImportOptions(opt)
	if e != nil {
		return nil, e
	}
	entries, types, extras, e := s.parseImport(raw)
	if e != nil {
		return nil, e
	}
	return s.runImport(ctx, entries, types, extras, opt, perm)
}

// checkImportOptions fills in the default onExisting and refuses an unknown one.
func checkImportOptions(opt ImportOptions) (ImportOptions, *Error) {
	if opt.OnExisting == "" {
		opt.OnExisting = OnExistingFail
	}
	if opt.OnExisting != OnExistingFail && opt.OnExisting != OnExistingSkip && opt.OnExisting != OnExistingReplace {
		return opt, errf(CodeMalformed, "onExisting is fail, skip or replace")
	}
	return opt, nil
}

// runImport stores the entries of an import, or judges them with DryRun,
// under the rules that every import obeys (see Import).
func (s *Service) runImport(ctx context.Context, entries []importEntry, types []importTypeEntry, extras importExtras, opt ImportOptions, perm ImportPermissions) (*ImportReport, *Error) {
	rep := &ImportReport{DryRun: opt.DryRun, Policies: []ImportResult{}, OutcomeTypes: []ImportTypeResult{}, Profiles: []ImportTypeResult{}, Models: []ImportTypeResult{}, Warnings: s.configWarnings(extras)}
	problems := false
	err := s.Store.Update(ctx, func(tx Tx) error {
		rep.Policies, rep.OutcomeTypes, rep.Profiles, rep.Models, problems = nil, nil, nil, nil, false
		// The shared outcome types go first, so that the policies that
		// name them are validated against them.
		stored, err := tx.OutcomeTypes()
		if err != nil {
			return err
		}
		for _, t := range types {
			r := ImportTypeResult{Name: t.name}
			o, e := s.parseOutcomeType(t.name, t.raw)
			switch cur, exists := s.storedOutcomeType(stored, t.name); {
			case e != nil:
				r.Action, r.Message = TypeInvalid, e.Message
			case exists && reflect.DeepEqual(roundTrip(cur.definition()), roundTrip(o.definition())):
				r.Action = TypeExists
			case exists:
				r.Action, r.Message = TypeDiffers, "this Studio has another definition under this name; it stays as it is"
			case !perm.CanConfigure:
				r.Action, r.Message = TypeForbidden, "the type is not registered here and registering one needs the permission 'configure' without a namespace limit"
			default:
				if err := tx.PutOutcomeType(t.name, mustJSONBytes(o)); err != nil {
					return err
				}
				if err := s.audit(ctx, tx, ActionOutcomeTypeSave, "", map[string]any{"outcomeType": t.name, "replaced": false, "definition": o.definition(), "imported": true}); err != nil {
					return err
				}
				r.Action = TypeCreated
			}
			if r.Action == TypeInvalid || r.Action == TypeForbidden {
				problems = true
			}
			rep.OutcomeTypes = append(rep.OutcomeTypes, r)
		}
		// Declarations go before the policies that use them, so that the
		// policies are validated against them.
		if rep.Models, problems, err = s.importModels(ctx, tx, extras.models, opt, perm, problems); err != nil {
			return err
		}
		if opt.IncludeProfiles {
			if rep.Profiles, problems, err = s.importProfiles(ctx, tx, extras.profiles, perm, problems); err != nil {
				return err
			}
		}
		for _, en := range entries {
			r, err := s.importEntry(ctx, tx, en, opt, perm)
			if err != nil {
				return err
			}
			if r.Action == ImportConflict || r.Action == ImportInvalid {
				problems = true
			}
			rep.Policies = append(rep.Policies, r)
		}
		if problems || opt.DryRun {
			return errImportRollback
		}
		return nil
	})
	if err != nil && !errors.Is(err, errImportRollback) {
		return nil, internal(err)
	}
	rep.Applied = err == nil && storedSomething(rep)
	if rep.Policies == nil {
		rep.Policies = []ImportResult{}
	}
	if rep.OutcomeTypes == nil {
		rep.OutcomeTypes = []ImportTypeResult{}
	}
	if rep.Profiles == nil {
		rep.Profiles = []ImportTypeResult{}
	}
	if rep.Models == nil {
		rep.Models = []ImportTypeResult{}
	}
	if !opt.IncludeProfiles && len(extras.profiles) > 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("the file has %d custom profile(s), which were left alone: import with includeProfiles=true to store them", len(extras.profiles)))
	}
	return rep, nil
}

func (s *Service) storedOutcomeType(stored map[string]json.RawMessage, name string) (OutcomeType, bool) {
	var o OutcomeType
	raw, ok := stored[name]
	if !ok || json.Unmarshal(raw, &o) != nil {
		return o, false
	}
	return o, true
}

// roundTrip normalizes a value to what JSON decoding makes of it.
func roundTrip(v any) any {
	var out any
	_ = json.Unmarshal(mustJSONBytes(v), &out)
	return out
}

// importEntry judges one policy and, when it passes, stores its draft.
func (s *Service) importEntry(ctx context.Context, tx Tx, en importEntry, opt ImportOptions, perm ImportPermissions) (ImportResult, error) {
	r := ImportResult{ID: en.id, Tests: en.nTests}
	fail := func(action, code, path, format string, a ...any) (ImportResult, error) {
		r.Action = action
		r.Issues = []core.Issue{{Severity: "error", Code: code, Path: path, Message: fmt.Sprintf(format, a...)}}
		r.Message = r.Issues[0].Message
		return r, nil
	}
	if en.source != nil {
		r.Warnings = en.source.warnings
		if len(en.source.refusals) > 0 {
			// Not a problem of the import: the other units of the file go on.
			r.Action, r.Refusals = ImportRefused, en.source.refusals
			r.Message = en.source.refusedMessage()
			return r, nil
		}
	}
	if en.problem != nil {
		r.Action, r.Issues, r.Message = ImportInvalid, []core.Issue{*en.problem}, en.problem.Message
		return r, nil
	}
	doc, _ := s.decodeDocument(en.document)
	ns := namespaceOfDocument(en.document)
	if !perm.CanWrite(ns) {
		return fail(ImportInvalid, "FORBIDDEN", "/namespace", "%s", forbiddenIn(PermWrite, ns).Message)
	}
	cur, err := tx.Draft(en.id)
	if err != nil {
		return r, err
	}
	latest, err := latestOf(tx, en.id)
	if err != nil {
		return r, err
	}
	exists := cur != nil || latest != nil
	if exists {
		switch opt.OnExisting {
		case OnExistingFail:
			return fail(ImportConflict, "CONFLICT", "", "policy '%s' already exists; import with onExisting=skip or replace to go on", en.id)
		case OnExistingSkip:
			r.Action, r.Message = ImportSkipped, "the policy already exists"
			return r, nil
		}
		fixed, _, err := policyNamespace(tx, en.id)
		if err != nil {
			return r, err
		}
		if fixed != ns {
			return fail(ImportInvalid, "NAMESPACE_CHANGE", "/namespace", "the namespace of a policy is set when it is created: '%s' is %s here, the file says %s", en.id, quotedOrNone(fixed), quotedOrNone(ns))
		}
		if !perm.CanWrite(fixed) {
			return fail(ImportInvalid, "FORBIDDEN", "/namespace", "%s", forbiddenIn(PermWrite, fixed).Message)
		}
	}
	_, v := s.compileTx(tx, doc)
	r.Issues = v.Issues
	if !v.Valid {
		r.Action, r.Message = ImportInvalid, fmt.Sprintf("the document has errors: %s", invalid(v, "it").Message)
		return r, nil
	}
	d := Draft{PolicyID: en.id, Revision: 1, Document: en.document, Tests: en.tests, Valid: true, UpdatedAt: s.now()}
	switch {
	case cur != nil:
		d.Revision, d.BasedOnVersion = cur.Revision+1, cur.BasedOnVersion
		if d.Tests == nil {
			d.Tests = cur.Tests
		}
	case latest != nil:
		d.BasedOnVersion = latest.Version
		if d.Tests == nil {
			d.Tests = latest.Tests
		}
	}
	if err := tx.PutDraft(d); err != nil {
		return r, err
	}
	r.Action = ImportCreated
	if exists {
		r.Action = ImportReplaced
		if err := s.outdateReviews(ctx, tx, en.id, 0, "the draft was replaced by an import after the request"); err != nil {
			return r, err
		}
	}
	details := map[string]any{"result": r.Action, "revision": d.Revision, "valid": true, "testCases": en.nTests}
	if en.source != nil {
		details["language"], details["subset"] = en.source.language, en.source.subset
		if en.source.unit != "" {
			details["decision"] = en.source.unit
		}
		details["warnings"] = en.source.warnings
	}
	return r, s.audit(ctx, tx, ActionImport, en.id, details)
}

// importProfiles creates or replaces the custom profiles of a file, as PUT
// /v1/profiles/{id} does, and says what it did to each.
func (s *Service) importProfiles(ctx context.Context, tx Tx, profiles []json.RawMessage, perm ImportPermissions, problems bool) ([]ImportTypeResult, bool, error) {
	stored, err := tx.Profiles()
	if err != nil {
		return nil, problems, err
	}
	out := make([]ImportTypeResult, 0, len(profiles))
	for i, raw := range profiles {
		var head struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(raw, &head)
		r := ImportTypeResult{Name: head.ID}
		if r.Name == "" {
			r.Name = fmt.Sprintf("#%d", i+1)
		}
		var p config.Profile
		var perr error
		switch {
		case !perm.CanConfigure:
			r.Action, r.Message = TypeForbidden, "storing a profile needs the permission 'configure' without a namespace limit"
		case s.MaxPolicyBytes > 0 && len(raw) > s.MaxPolicyBytes:
			r.Action, r.Message = TypeInvalid, fmt.Sprintf("the profile is larger than %d bytes", s.MaxPolicyBytes)
		case head.ID == "" || !validID(head.ID):
			r.Action, r.Message = TypeInvalid, "the profile has no valid id"
		case s.fixedProfile(head.ID):
			r.Action, r.Message = TypeInvalid, "this is a built-in profile or comes from the profiles directory, and cannot be replaced through the API"
		default:
			if p, perr = config.ParseProfile(head.ID, raw); perr != nil {
				r.Action, r.Message = TypeInvalid, perr.Error()
			}
		}
		if r.Action == "" {
			cur, exists := stored[p.ID]
			switch {
			case exists && reflect.DeepEqual(roundTrip(json.RawMessage(cur)), roundTrip(json.RawMessage(raw))):
				r.Action = ProfileUnchanged
			default:
				if err := tx.PutProfile(p.ID, raw); err != nil {
					return nil, problems, err
				}
				if err := s.audit(ctx, tx, ActionProfileSave, "", map[string]any{"profile": p.ID, "imported": true}); err != nil {
					return nil, problems, err
				}
				r.Action = TypeCreated
				if exists {
					r.Action = ProfileReplaced
				}
			}
		}
		if r.Action == TypeInvalid || r.Action == TypeForbidden {
			problems = true
		}
		out = append(out, r)
	}
	return out, problems, nil
}

// configWarnings compares the namespaces and environments of a file with
// this Studio's configuration, and names each difference. They are not
// stored by an import: the operator owns them.
func (s *Service) configWarnings(x importExtras) []string {
	out := []string{}
	if x.hasNamespaces {
		theirs := map[string]any{}
		var order []string
		for _, raw := range x.namespaces {
			var v map[string]any
			if json.Unmarshal(raw, &v) != nil {
				continue
			}
			id, _ := v["id"].(string)
			theirs[id] = v
			order = append(order, id)
		}
		ours := map[string]any{}
		for _, n := range s.Namespaces {
			ours[n.ID] = roundTrip(n)
		}
		for _, id := range order {
			switch o, ok := ours[id]; {
			case !ok:
				out = append(out, fmt.Sprintf("namespace '%s' is in the file but not configured here: its policies are invalid here until the operator adds it", id))
			case !reflect.DeepEqual(o, theirs[id]):
				out = append(out, fmt.Sprintf("namespace '%s' is defined differently here (description, constraints or review)", id))
			}
		}
		for _, n := range s.Namespaces {
			if _, ok := theirs[n.ID]; !ok {
				out = append(out, fmt.Sprintf("namespace '%s' is configured here but not in the file", n.ID))
			}
		}
	}
	if x.hasEnvironments && !slices.Equal(x.environments, s.environments()) {
		here, before := s.environments(), len(out)
		for _, e := range x.environments {
			if !slices.Contains(here, e) {
				out = append(out, fmt.Sprintf("environment '%s' is in the file but not configured here", e))
			}
		}
		for _, e := range here {
			if !slices.Contains(x.environments, e) {
				out = append(out, fmt.Sprintf("environment '%s' is configured here but not in the file", e))
			}
		}
		if len(out) == before {
			out = append(out, fmt.Sprintf("the environments are in another order: the file has %s, this Studio has %s", strings.Join(x.environments, ", "), strings.Join(here, ", ")))
		}
	}
	return out
}
