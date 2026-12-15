package studioclient

import (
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
}

// ImportResult is one policy of an import.
type ImportResult struct {
	ID      string `json:"id"`
	Action  string `json:"action"` // created, replaced, skipped, conflict or invalid
	Message string `json:"message,omitempty"`
	Issues  []struct {
		Severity string `json:"severity"`
		Code     string `json:"code"`
		Path     string `json:"path"`
		Message  string `json:"message"`
	} `json:"issues,omitempty"`
	Tests int `json:"tests"`
}

// ImportTypeResult is one shared outcome type of an import.
type ImportTypeResult struct {
	Name    string `json:"name"`
	Action  string `json:"action"` // created, exists, differs, forbidden or invalid; for a profile: created, replaced, unchanged, forbidden or invalid
	Message string `json:"message,omitempty"`
}

// Failed reports whether the import has a policy that conflicts or is
// invalid, or an outcome type that cannot be registered: Studio then
// stores nothing.
func (r *ImportReport) Failed() bool {
	for _, p := range r.Policies {
		if p.Action == "conflict" || p.Action == "invalid" {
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
