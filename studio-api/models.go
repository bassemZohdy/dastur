package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/model"
)

// ---- model declarations (FEAT-021.8, the model management design) ---------

// ActionModelSave is the audit action of a new version of a declaration.
const ActionModelSave = "model.save"

const maxModelBytes = 64 << 10

// declarations reads the latest version of every declaration. One stored in
// a form this build does not read is left out, so that it cannot take the
// others away. docs are the same declarations as the bundle carries them,
// sorted by name.
func (s *Service) declarations(tx Tx) (map[string]*model.Declaration, []map[string]any, error) {
	stored, err := tx.Models()
	if err != nil {
		return nil, nil, err
	}
	decls := make(map[string]*model.Declaration, len(stored))
	docs := make([]map[string]any, 0, len(stored))
	for _, raw := range stored {
		d, err := model.Parse(raw)
		if err != nil {
			continue
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil {
			continue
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
	err := s.Store.Update(ctx, func(tx Tx) error {
		var err error
		d, _, err = s.putModel(ctx, tx, d, false)
		return err
	})
	if err != nil {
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
		if sameDeclaration(prev, d) {
			return prev, false, nil
		}
		d.Version = prev.Version + 1
	}
	if err := tx.PutModel(d.Name, d.Version, mustJSONBytes(d)); err != nil {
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
