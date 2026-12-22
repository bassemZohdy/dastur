package studioclient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// The import and export of policies (TASK-031): the client side of
// GET /v1/export and POST /v1/import. The file format is
// spec/studio-api.openapi.yaml, ExportEnvelope.

// ImportReport is what Studio says an import did, or with a dry run would
// do.
type ImportReport struct {
	DryRun       bool               `json:"dryRun"`
	Applied      bool               `json:"applied"`
	Policies     []ImportResult     `json:"policies"`
	OutcomeTypes []ImportTypeResult `json:"outcomeTypes"`
	Profiles     []ImportTypeResult `json:"profiles"`
	// Warnings are not errors: differences in the namespaces and
	// environments, and profiles that were left alone.
	Warnings []string `json:"warnings"`
	// Source is set for an import of another language (from=dmn, cedar or rego).
	Source *ImportSource `json:"source,omitempty"`
}

// ImportSource names the language and the subset version of a translated import.
type ImportSource struct {
	Language string `json:"language"`
	Subset   string `json:"subset"`
}

// ImportFinding is one warning or refusal of a translation.
type ImportFinding struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	At      string `json:"at"`
}

// ImportResult is one policy of an import.
type ImportResult struct {
	ID      string `json:"id"`
	Action  string `json:"action"` // created, replaced, skipped, conflict, invalid or refused
	Message string `json:"message,omitempty"`
	Issues  []struct {
		Severity string `json:"severity"`
		Code     string `json:"code"`
		Path     string `json:"path"`
		Message  string `json:"message"`
	} `json:"issues,omitempty"`
	Tests    int             `json:"tests"`
	Warnings []ImportFinding `json:"warnings,omitempty"`
	Refusals []ImportFinding `json:"refusals,omitempty"`
}

// ImportTypeResult is one shared outcome type of an import.
type ImportTypeResult struct {
	Name    string `json:"name"`
	Action  string `json:"action"` // created, exists, differs, forbidden or invalid; for a profile: created, replaced, unchanged, forbidden or invalid
	Message string `json:"message,omitempty"`
}

// Failed reports whether the import has a policy that conflicts or is
// invalid, or a decision that was refused, or an outcome type that cannot
// be registered. Studio then stores none of the translated policies that
// conflict or are invalid; a refused decision does not undo the others.
func (r *ImportReport) Failed() bool {
	for _, p := range r.Policies {
		if p.Action == "conflict" || p.Action == "invalid" || p.Action == "refused" {
			return true
		}
	}
	for _, t := range append(append([]ImportTypeResult{}, r.OutcomeTypes...), r.Profiles...) {
		if t.Action == "forbidden" || t.Action == "invalid" {
			return true
		}
	}
	return false
}

// Lines renders the report, one line per policy and outcome type, with the
// errors Studio found under the policy that has them.
func (r *ImportReport) Lines() []string {
	var out []string
	for _, t := range r.OutcomeTypes {
		line := fmt.Sprintf("outcome type %s: %s", t.Name, t.Action)
		if t.Message != "" {
			line += " (" + t.Message + ")"
		}
		out = append(out, line)
	}
	for _, t := range r.Profiles {
		line := fmt.Sprintf("profile %s: %s", t.Name, t.Action)
		if t.Message != "" {
			line += " (" + t.Message + ")"
		}
		out = append(out, line)
	}
	for _, p := range r.Policies {
		line := fmt.Sprintf("%s: %s", p.ID, p.Action)
		if p.Tests > 0 {
			line += fmt.Sprintf(", %d test case(s)", p.Tests)
		}
		if p.Action == "conflict" || p.Action == "skipped" {
			line += " (" + p.Message + ")"
		}
		out = append(out, line)
		for _, w := range p.Warnings {
			out = append(out, fmt.Sprintf("warning: %s: %s", p.ID, w.line()))
		}
		for _, f := range p.Refusals {
			out = append(out, fmt.Sprintf("refused: %s: %s", p.ID, f.line()))
		}
		if p.Action != "invalid" {
			continue
		}
		for _, i := range p.Issues {
			if i.Severity != "error" {
				continue
			}
			text := i.Code + ": " + i.Message
			if i.Path != "" {
				text = i.Path + " " + text
			}
			out = append(out, "  "+text)
		}
	}
	for _, w := range r.Warnings {
		out = append(out, "warning: "+w)
	}
	return out
}

// line renders a warning or refusal: CODE message (at).
func (f ImportFinding) line() string {
	if f.At == "" {
		return f.Code + " " + f.Message
	}
	return fmt.Sprintf("%s %s (%s)", f.Code, f.Message, f.At)
}

// ImportDMN sends a DMN file for an import with from=dmn: each decision of
// it becomes a draft, or is refused (see ImportResult). namespace is the
// namespace of the drafts; empty means none. onExisting and dryRun are as
// for Import.
func (c *Client) ImportDMN(file []byte, namespace, onExisting string, dryRun bool) (*ImportReport, error) {
	var rep ImportReport
	path := "/v1/import?" + importQuery("dmn", namespace, onExisting, dryRun)
	if _, err := c.send(http.MethodPost, path, "application/xml", bytes.NewReader(file), &rep); err != nil {
		return nil, err
	}
	return &rep, nil
}

// ImportCedar sends a Cedar import with from=cedar: body is the JSON
// object of spec/studio-api.openapi.yaml, CedarImportInput, the policy set
// as text and its mapping. The policy set becomes one draft, or is refused.
func (c *Client) ImportCedar(body json.RawMessage, namespace, onExisting string, dryRun bool) (*ImportReport, error) {
	var rep ImportReport
	if _, err := c.Call(http.MethodPost, "/v1/import?"+importQuery("cedar", namespace, onExisting, dryRun), body, &rep); err != nil {
		return nil, err
	}
	return &rep, nil
}

// ImportRego sends a Rego module for an import with from=rego: each rule of
// it becomes a draft, named <package>.<rule>, or is refused (see
// ImportResult). The module is text, so the body is sent as text/plain.
// namespace, onExisting and dryRun are as for ImportDMN.
func (c *Client) ImportRego(file []byte, namespace, onExisting string, dryRun bool) (*ImportReport, error) {
	var rep ImportReport
	path := "/v1/import?" + importQuery("rego", namespace, onExisting, dryRun)
	if _, err := c.send(http.MethodPost, path, "text/plain", bytes.NewReader(file), &rep); err != nil {
		return nil, err
	}
	return &rep, nil
}

// importQuery is the query of an import in a language.
func importQuery(from, namespace, onExisting string, dryRun bool) string {
	q := url.Values{"from": {from}}
	if namespace != "" {
		q.Set("namespace", namespace)
	}
	if onExisting != "" {
		q.Set("onExisting", onExisting)
	}
	if dryRun {
		q.Set("dryRun", "true")
	}
	return q.Encode()
}

// Export returns the export file of the policies, as Studio wrote it; of
// every policy the token may read when ids is empty. The custom profiles
// are in an export of all policies; profiles asks for them with named ones.
func (c *Client) Export(ids []string, profiles bool) (json.RawMessage, error) {
	q := url.Values{}
	if profiles {
		q.Set("profiles", "true")
	}
	for _, id := range ids {
		q.Add("id", id)
	}
	path := "/v1/export"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var raw json.RawMessage
	if _, err := c.Call(http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// Import sends an export file, a policy document or an array of them.
// onExisting is fail, skip or replace; empty means fail. includeProfiles
// also imports the custom profiles of the file.
func (c *Client) Import(file json.RawMessage, onExisting string, dryRun, includeProfiles bool) (*ImportReport, error) {
	q := url.Values{}
	if includeProfiles {
		q.Set("includeProfiles", "true")
	}
	if onExisting != "" {
		q.Set("onExisting", onExisting)
	}
	if dryRun {
		q.Set("dryRun", "true")
	}
	path := "/v1/import"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var rep ImportReport
	if _, err := c.Call(http.MethodPost, path, file, &rep); err != nil {
		return nil, err
	}
	return &rep, nil
}
