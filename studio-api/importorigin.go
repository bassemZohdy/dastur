package studio

import (
	"context"
	"encoding/json"
	"time"
)

// ImportOrigin is the latest import of a policy that came from another
// language (FEAT-018.6): what the review shows next to a diff.
type ImportOrigin struct {
	Language string          `json:"language"`
	Subset   string          `json:"subset"`
	Decision string          `json:"decision,omitempty"`
	Time     time.Time       `json:"time"`
	Actor    string          `json:"actor"`
	Revision int             `json:"revision"`
	Warnings []ImportFinding `json:"warnings"`
}

// originPage is how many audit entries of one policy are read at a time.
const originPage = 500

// ImportOriginOf returns the latest policy.import entry of a policy that
// was made by a translation (it names a language). A JSON import writes no
// language, so it does not count. A policy that exists but was never
// imported from another language gives (nil, nil): that is not an error.
// NOT_FOUND only when the policy does not exist.
func (s *Service) ImportOriginOf(ctx context.Context, id string) (*ImportOrigin, *Error) {
	var out *ImportOrigin
	err := s.Store.View(ctx, func(tx Tx) error {
		var before int64
		for out == nil {
			entries, err := tx.Audit(id, before, originPage)
			if err != nil {
				return err
			}
			for _, e := range entries {
				if out = importOriginOf(e); out != nil {
					break
				}
			}
			if len(entries) < originPage {
				break
			}
			before = entries[len(entries)-1].Seq
		}
		if out != nil {
			return nil
		}
		_, found, err := policyNamespace(tx, id)
		if err != nil {
			return err
		}
		if !found {
			return errf(CodeNotFound, "policy '%s' does not exist", id)
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// importOriginOf reads one audit entry as an origin; nil when it is not a
// translated import. The details are read through JSON, which is the same
// whether the store keeps them as values or as stored JSON.
func importOriginOf(e AuditEntry) *ImportOrigin {
	if e.Action != ActionImport {
		return nil
	}
	raw, err := json.Marshal(e.Details)
	if err != nil {
		return nil
	}
	var d struct {
		Language string          `json:"language"`
		Subset   string          `json:"subset"`
		Decision string          `json:"decision"`
		Revision int             `json:"revision"`
		Warnings []ImportFinding `json:"warnings"`
	}
	if json.Unmarshal(raw, &d) != nil || d.Language == "" {
		return nil
	}
	if d.Warnings == nil {
		d.Warnings = []ImportFinding{}
	}
	return &ImportOrigin{Language: d.Language, Subset: d.Subset, Decision: d.Decision, Time: e.Time, Actor: e.Actor, Revision: d.Revision, Warnings: d.Warnings}
}
