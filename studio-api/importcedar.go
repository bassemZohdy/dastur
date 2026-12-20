package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// The Cedar import (FEAT-018.5, ADR-044, subset cedar/1): one Cedar policy
// set is one draft. Unlike a DMN file, a Cedar file names no policy, and the
// request of a Cedar import needs the mapping of its request, so the body is
// JSON: {"source": "<the policy set>", "mapping": {...}}.

// cedarRequest is the body of a Cedar import.
type cedarRequest struct {
	Source  *string               `json:"source"`
	Mapping importer.CedarMapping `json:"mapping"`
}

// ImportCedar creates or replaces the draft of a Cedar policy set. The
// options and the permissions are those of Import. A policy set outside the
// subset is reported as refused; a body that is not the request, a syntax
// error and a mapping that is not valid are MALFORMED_REQUEST; a set over a
// limit is REQUEST_TOO_LARGE. Nothing is stored for any of them.
func (s *Service) ImportCedar(ctx context.Context, body json.RawMessage, namespace string, opt ImportOptions, perm ImportPermissions) (*ImportReport, *Error) {
	opt, e := checkImportOptions(opt)
	if e != nil {
		return nil, e
	}
	var req cedarRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, errf(CodeMalformed, "the body must be a JSON object with 'source' (the Cedar policy set as text) and 'mapping': %s", strings.TrimPrefix(err.Error(), "json: "))
	}
	if req.Source == nil {
		return nil, errf(CodeMalformed, "'source' is required: the Cedar policy set as text")
	}
	if req.Mapping.PolicyID == "" {
		return nil, errf(CodeMalformed, "mapping.policyId is required: a Cedar file names no policy, so the import needs the id of its draft")
	}
	res, err := importer.Cedar([]byte(*req.Source), req.Mapping, importer.Options{MaxBytes: s.MaxPolicyBytes})
	if err != nil {
		return nil, translationError(cedarLanguage, err)
	}
	entries := make([]importEntry, 0, len(res.Policies))
	for _, p := range res.Policies {
		// A Cedar file names no unit: the draft is the policy set.
		t := &translation{language: cedarLanguage, subset: res.SubsetVersion, warnings: findings(p.Warnings), refusals: findings(p.Refusals)}
		entries = append(entries, translatedEntry(p, t, namespace))
	}
	return s.importTranslated(ctx, entries, cedarLanguage, res.SubsetVersion, opt, perm)
}
