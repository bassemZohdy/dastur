package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/model"
)

// ---- model declarations (FEAT-021.8, the model management design) ---------

// ActionModelSave is the audit action of a new version of a declaration.
const ActionModelSave = "model.save"

const maxModelBytes = 64 << 10

// declarations reads the latest version of every declaration. One stored in
// a form this build does not read is an error that names it: building a
// bundle without a declaration that policies may depend on would change
// what they do. docs are the same declarations as the bundle carries them,
// sorted by name.
func (s *Service) declarations(tx Tx) (map[string]*model.Declaration, []map[string]any, error) {
	stored, err := tx.Models()
	if err != nil {
		return nil, nil, err
	}
	decls := make(map[string]*model.Declaration, len(stored))
	docs := make([]map[string]any, 0, len(stored))
	for _, raw := range stored {
		name := nameOf(raw)
		if name == "" {
			name = "(unnamed)"
		}
		d, err := model.Parse(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("the stored model %s cannot be read: %w", name, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, nil, fmt.Errorf("the stored model %s cannot be read: %w", name, err)
		}
		decls[d.Name] = d
		docs = append(docs, doc)
	}
	return decls, docs, nil
}

// ListModels returns the latest version of every declaration, by name.
func (s *Service) ListModels(ctx context.Context) ([]*model.Declaration, *Error) {
	out := []*model.Declaration{}
	err := s.Store.View(ctx, func(tx Tx) error {
		stored, err := tx.Models()
		if err != nil {
			return err
		}
		for _, raw := range stored {
			if d, err := model.Parse(raw); err == nil {
				out = append(out, d)
			}
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// GetModel returns the latest version of a declaration.
func (s *Service) GetModel(ctx context.Context, name string) (*model.Declaration, *Error) {
	var out *model.Declaration
	err := s.Store.View(ctx, func(tx Tx) error {
		raw, err := tx.Model(name)
		if err != nil || raw == nil {
			return err
		}
		out, _ = model.Parse(raw)
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	if out == nil {
		return nil, errf(CodeNotFound, "there is no model '%s'", name)
	}
	return out, nil
}

// parseModel reads a request body as the declaration called name. The
// version is Studio's to assign, so one in the body is not used.
func parseModel(name string, raw json.RawMessage) (*model.Declaration, *Error) {
	if len(raw) > maxModelBytes {
		return nil, errf(CodeTooLarge, "the model declaration is larger than %d KiB", maxModelBytes>>10)
	}
	d, err := model.Parse(raw)
	if err != nil {
		return nil, errf(CodeMalformed, "%s", err.Error())
	}
	if d.Name == "" {
		d.Name = name
	}
	if d.Name != name {
		return nil, errf(CodeMalformed, "the declaration is named '%s' and the path says '%s'", d.Name, name)
	}
	d.Version = 1
	if issues := d.Validate(); len(issues) > 0 {
		v := Validation{}
		for _, is := range issues {
			v.Issues = append(v.Issues, core.Issue{Severity: "error", Code: is.Code, Path: "/" + is.Path, Message: is.Message})
		}
		return nil, invalid(v, "the model declaration")
	}
	return d, nil
}

// refuseApproval is the finding for a declaration that brings its own
// approval. Studio records it when a different person approves (ADR-033's
// pattern for agentEnforcement), so one author cannot approve a model by
// writing two names.
func refuseApproval() *Error {
	return invalid(Validation{Issues: core.Issues{{Severity: "error", Code: "EXTERNAL_APPROVAL", Path: "/externalApproval",
		Message: "externalApproval is added by Studio when a different person approves the model (POST /v1/models/{name}/approve-external); remove it from the declaration"}}}, "the model declaration")
}

// sameDeclaration reports whether two declarations say the same, whatever
// their versions.
func sameDeclaration(a, b *model.Declaration) bool {
	x, y := *a, *b
	x.Version, y.Version = 0, 0
	return reflect.DeepEqual(roundTrip(x), roundTrip(y))
}

// PutModel stores a declaration as the next version of the model. A body
// that says what the latest version says stores nothing and returns that
// version, so that putting the same files again changes nothing.
func (s *Service) PutModel(ctx context.Context, name string, raw json.RawMessage) (*model.Declaration, *Error) {
	d, e := parseModel(name, raw)
	if e != nil {
		return nil, e
	}
	if d.ExternalApproval != nil {
		return nil, refuseApproval()
	}
	err := s.Store.Update(ctx, func(tx Tx) error {
		var err error
		d, _, err = s.putModel(ctx, tx, d, false)
		return err
	})
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return nil, e
		}
		return nil, internal(err)
	}
	return d, nil
}

// putModel stores d as the next version unless the latest says the same;
// stored says which.
func (s *Service) putModel(ctx context.Context, tx Tx, d *model.Declaration, imported bool) (_ *model.Declaration, stored bool, err error) {
	cur, err := tx.Model(d.Name)
	if err != nil {
		return nil, false, err
	}
	d.Version = 1
	if cur != nil {
		prev, err := model.Parse(cur)
		if err != nil {
			return nil, false, fmt.Errorf("the stored model %s: %w", d.Name, err)
		}
		// Putting what the latest version says changes nothing, and keeps
		// its approval; anything else is a new version without one.
		same := *prev
		if d.ExternalApproval == nil {
			same.ExternalApproval = nil
		}
		if sameDeclaration(&same, d) {
			return prev, false, nil
		}
		d.Version = prev.Version + 1
	}
	if e := s.checkModelUsers(tx, d); e != nil {
		return nil, false, e
	}
	if err := tx.PutModel(d.Name, d.Version, actorOf(ctx), mustJSONBytes(d)); err != nil {
		return nil, false, err
	}
	details := map[string]any{"model": d.Name, "version": d.Version, "kind": d.Kind, "locality": d.Locality, "disabled": d.Disabled}
	if imported {
		details["imported"] = true
	}
	return d, true, s.audit(ctx, tx, ActionModelSave, "", details)
}

// exportModels adds the declarations to an export: all of them for an
// export of every policy, and for named policies those their leaves name.
func (s *Service) exportModels(tx Tx, out *ExportEnvelope, explicit bool) error {
	stored, err := tx.Models()
	if err != nil {
		return err
	}
	named := map[string]bool{}
	if explicit {
		for _, p := range out.Policies {
			var doc map[string]any
			if json.Unmarshal(p.Document, &doc) != nil {
				continue
			}
			for _, l := range evaluatorLeaves(doc["body"], "/body") {
				named[l.name] = true
			}
		}
	}
	for _, raw := range stored {
		if !explicit || named[nameOf(raw)] {
			out.Models = append(out.Models, raw)
		}
	}
	return nil
}

func nameOf(raw json.RawMessage) string {
	var h struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &h)
	return h.Name
}

// importModels stores the declarations of a file. A declaration that says
// what the latest version says is unchanged; one that differs becomes the
// next version with onExisting=replace, and is left alone otherwise.
func (s *Service) importModels(ctx context.Context, tx Tx, models []json.RawMessage, opt ImportOptions, perm ImportPermissions, problems bool) ([]ImportTypeResult, bool, error) {
	out := make([]ImportTypeResult, 0, len(models))
	for i, raw := range models {
		r := ImportTypeResult{Name: nameOf(raw)}
		if r.Name == "" {
			r.Name = fmt.Sprintf("#%d", i+1)
		}
		d, e := parseModel(r.Name, raw)
		switch {
		case !perm.CanWrite(""):
			r.Action, r.Message = TypeForbidden, "storing a model needs the permission 'write' without a namespace limit"
		case e != nil:
			r.Action, r.Message = TypeInvalid, e.Message
			if e.Details != nil {
				r.Message = fmt.Sprintf("%s: %v", e.Message, e.Details["issues"])
			}
		default:
			cur, err := tx.Model(d.Name)
			if err != nil {
				return nil, problems, err
			}
			// An approval is kept only when this Studio already has the
			// same declaration with the same approval (an export of this
			// Studio coming back); it is never taken from a file otherwise.
			if d.ExternalApproval != nil {
				prev, perr := (*model.Declaration)(nil), error(nil)
				if cur != nil {
					prev, perr = model.Parse(cur)
				}
				if perr != nil || prev == nil || !sameDeclaration(prev, d) {
					e := refuseApproval()
					r.Action, r.Message = TypeInvalid, fmt.Sprintf("%s: %v", e.Message, e.Details["issues"])
					problems = true
					out = append(out, r)
					continue
				}
			}
			if cur != nil && opt.OnExisting != OnExistingReplace {
				prev, perr := model.Parse(cur)
				switch {
				case perr == nil && sameDeclaration(prev, d):
					r.Action = ProfileUnchanged
				default:
					r.Action, r.Message = TypeDiffers, "this Studio has another declaration under this name; import with onExisting=replace to store the file's as the next version"
				}
				break
			}
			_, stored, err := s.putModel(ctx, tx, d, true)
			var refused *Error
			if errors.As(err, &refused) {
				r.Action, r.Message = TypeInvalid, refused.Message
				if refused.Details != nil {
					r.Message = fmt.Sprintf("%s: %v", refused.Message, refused.Details["issues"])
				}
				problems = true
				out = append(out, r)
				continue
			}
			if err != nil {
				return nil, problems, err
			}
			switch {
			case !stored:
				r.Action = ProfileUnchanged
			case cur != nil:
				r.Action = ProfileReplaced
			default:
				r.Action = TypeCreated
			}
		}
		if r.Action == TypeInvalid || r.Action == TypeForbidden {
			problems = true
		}
		out = append(out, r)
	}
	return out, problems, nil
}

// ActionModelApprove is the audit action of the approval of an external model.
const ActionModelApprove = "model.approve-external"

// ApproveExternalModel records the approval of an external model by the
// caller, as a new version: the person who stored the latest version asked
// for it, the caller approves it, and they must be different people. A later
// change to the declaration is a new version without the approval. The
// approver names the version they read; if the latest stored version is
// another (it changed since), the approval is refused with CONFLICT. The
// check is in the same transaction as the write.
func (s *Service) ApproveExternalModel(ctx context.Context, name string, version int) (*model.Declaration, *Error) {
	var out *model.Declaration
	err := s.Store.Update(ctx, func(tx Tx) error {
		cur, err := tx.Model(name)
		if err != nil {
			return err
		}
		if cur == nil {
			return errf(CodeNotFound, "there is no model '%s'", name)
		}
		prev, err := model.Parse(cur)
		if err != nil {
			return fmt.Errorf("the stored model %s: %w", name, err)
		}
		if prev.Version != version {
			return errf(CodeConflict, "the latest version of model '%s' is %d, not %d; read it and approve that version", name, prev.Version, version)
		}
		if prev.Locality != "external" {
			return errf(CodeNotExternal, "model '%s' is internal; only an external model needs an approval", name)
		}
		if prev.ExternalApproval != nil {
			out = prev
			return nil
		}
		if !s.PeopleKnown {
			return errf(CodeConflict, "approving a model needs a second person; with a shared token or without authentication Studio cannot tell people apart (studio.auth.mode oidc)")
		}
		author, err := tx.ModelAuthor(name)
		if err != nil {
			return err
		}
		actor := actorOf(ctx)
		if author == "" || strings.EqualFold(author, actor) {
			return errf(CodeSelfApproval, "you stored this version of '%s'; it needs the approval of a second person", name)
		}
		d := *prev
		d.Version = prev.Version + 1
		d.ExternalApproval = &model.Approval{RequestedBy: author, ApprovedBy: actor}
		if e := s.checkModelUsers(tx, &d); e != nil {
			return e
		}
		if err := tx.PutModel(name, d.Version, actor, mustJSONBytes(&d)); err != nil {
			return err
		}
		out = &d
		return s.audit(ctx, tx, ActionModelApprove, "", map[string]any{"model": name, "version": d.Version, "requestedBy": author, "approvedBy": actor})
	})
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return nil, e
		}
		return nil, internal(err)
	}
	return out, nil
}

// usesModel says whether a policy document has a leaf that names the model.
func usesModel(doc map[string]any, name string) bool {
	for _, l := range evaluatorLeaves(doc["body"], "/body") {
		if l.name == name {
			return true
		}
	}
	return false
}

// checkModelUsers refuses a declaration that would stop a policy from
// compiling: every version answering in any environment, and every draft,
// that uses the model is compiled against the declarations as they would
// be with d. One that compiled with the declarations as they are and would
// not with d is the reason; a policy that is already broken is not blamed on
// this edit. The refusal carries the Core code and names the policy.
func (s *Service) checkModelUsers(tx Tx, d *model.Declaration) *Error {
	current, _, err := s.declarations(tx)
	if err != nil {
		return internal(err)
	}
	proposed := make(map[string]*model.Declaration, len(current)+1)
	for k, v := range current {
		proposed[k] = v
	}
	proposed[d.Name] = d

	types, err := s.outcomeTypes(tx)
	if err != nil {
		return internal(err)
	}
	compile := func(env string, active map[string]int, doc map[string]any, models map[string]*model.Declaration) (*core.Policy, core.Issues, error) {
		opts := core.Options{MaxRules: s.MaxRules, OutcomeTypes: map[string]map[string]any{}, Evaluators: s.Evaluators, AgentReviewPending: true, Models: models}
		for name, o := range types {
			opts.OutcomeTypes[name] = o.definition()
		}
		var lookupErr error
		linker := &core.Linker{Engines: s.Engines, Options: opts, Lookup: func(id string) (map[string]any, error) {
			version := active[id]
			if version == 0 {
				return nil, nil
			}
			v, err := tx.Version(id, version)
			if err != nil || v == nil {
				lookupErr = err
				return nil, err
			}
			if modeOf(v.Document) == core.ModeShadow {
				if behind, err := s.answeringBehind(tx, env, id, version); err != nil {
					return nil, err
				} else if behind != 0 {
					if v, err = tx.Version(id, behind); err != nil || v == nil {
						return nil, err
					}
				}
			}
			return core.ParseDocument(id+".json", v.Document)
		}}
		p, issues := linker.Compile(doc)
		return p, issues, lookupErr
	}
	var found core.Issues
	seen := map[string]bool{}
	check := func(label, env string, active map[string]int, doc map[string]any) error {
		direct := usesModel(doc, d.Name)
		if !direct && !hasPolicyRef(doc["body"]) {
			return nil
		}
		pBefore, before, err := compile(env, active, doc, current)
		if err != nil {
			return err
		}
		pAfter, after, err := compile(env, active, doc, proposed)
		if err != nil {
			return err
		}
		if !direct && !referencesUse(pAfter, d.Name) && !referencesUse(pBefore, d.Name) {
			return nil
		}
		if !before.HasErrors() {
			for _, is := range after {
				if is.Severity == "error" {
					found = append(found, core.Issue{Severity: "error", Code: is.Code, Path: "/", Message: fmt.Sprintf("%s would stop compiling with this declaration (%s): %s", label, is.Path, is.Message)})
				}
			}
		}
		// The namespace's constraints on models (external, onUnavailable)
		// are judged against the declarations too, also for a policy that
		// did not compile before (a draft waiting for this approval): an
		// edit that makes a policy break them is refused, as a publish of
		// it would be. What already broke them under the current
		// declarations is not blamed on this edit.
		was := map[string]bool{}
		for _, i := range s.namespaceIssues(doc, pBefore, current) {
			was[i.Code+"|"+i.Path+"|"+i.Message] = true
		}
		for _, i := range s.namespaceIssues(doc, pAfter, proposed) {
			if i.Severity != "error" || (i.Code != "NAMESPACE_MODEL_EXTERNAL" && i.Code != "NAMESPACE_ON_UNAVAILABLE") || was[i.Code+"|"+i.Path+"|"+i.Message] {
				continue
			}
			found = append(found, core.Issue{Severity: "error", Code: i.Code, Path: "/", Message: fmt.Sprintf("%s would break its namespace with this declaration (%s): %s", label, i.Path, i.Message)})
		}
		return nil
	}
	for _, env := range s.environments() {
		active, err := tx.Active(env)
		if err != nil {
			return internal(err)
		}
		ids := make([]string, 0, len(active))
		for id := range active {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			versions := []int{active[id]}
			if v, err := tx.Version(id, active[id]); err == nil && v != nil && modeOf(v.Document) == core.ModeShadow {
				if behind, err := s.answeringBehind(tx, env, id, active[id]); err == nil && behind != 0 {
					versions = append(versions, behind)
				}
			}
			for _, version := range versions {
				key := fmt.Sprintf("%s@%d/%s", id, version, env)
				if seen[key] {
					continue
				}
				seen[key] = true
				v, err := tx.Version(id, version)
				if err != nil {
					return internal(err)
				}
				if v == nil {
					continue
				}
				doc, err := core.ParseDocument(id+".json", v.Document)
				if err != nil {
					continue
				}
				if err := check(fmt.Sprintf("policy %s version %d (active in %s)", id, version, env), env, active, doc); err != nil {
					return internal(err)
				}
			}
		}
	}
	ids, err := tx.PolicyIDs()
	if err != nil {
		return internal(err)
	}
	first := s.firstEnvironment()
	active, err := tx.Active(first)
	if err != nil {
		return internal(err)
	}
	for _, id := range ids {
		draft, err := tx.Draft(id)
		if err != nil {
			return internal(err)
		}
		if draft == nil {
			continue
		}
		doc, err := core.ParseDocument(id+".json", draft.Document)
		if err != nil {
			continue
		}
		if err := check(fmt.Sprintf("the draft of policy %s", id), first, active, doc); err != nil {
			return internal(err)
		}
	}
	if len(found) > 0 {
		return invalid(Validation{Issues: found}, "the model declaration")
	}
	return nil
}

// referencesUse says whether a policy reaches a leaf that names the model
// through the policies it refers to, to any depth.
func referencesUse(p *core.Policy, name string) bool {
	if p == nil {
		return false
	}
	seen := map[*core.Policy]bool{}
	var walk func(refs []*core.Policy) bool
	walk = func(refs []*core.Policy) bool {
		for _, r := range refs {
			if seen[r] {
				continue
			}
			seen[r] = true
			if usesModel(r.Doc, name) || walk(r.References()) {
				return true
			}
		}
		return false
	}
	return walk(p.References())
}
