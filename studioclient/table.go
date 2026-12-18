package studioclient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bassemZohdy/dastur/core"
)

// A decision table to and from CSV (FEAT-013.2). The format is core's
// (core/tablecsv.go); here are the two calls on Studio.

// draftDocument reads the draft of the policy, or its latest version when
// it has no draft. Numbers stay as they are written.
func (c *Client) draftDocument(id string) (map[string]any, int, error) {
	var draft draftView
	if _, err := c.Call(http.MethodGet, policyPath(id)+"/draft", nil, &draft); err != nil {
		return nil, 0, err
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(draft.Document))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, 0, fmt.Errorf("the document Studio has for %s: %w", id, err)
	}
	return doc, draft.Revision, nil
}

// ExportTable writes the rows of the policy's decision table as CSV, and
// says how many rows there are.
func (c *Client) ExportTable(id string) ([]byte, int, error) {
	doc, _, err := c.draftDocument(id)
	if err != nil {
		return nil, 0, err
	}
	body, _ := doc["body"].(map[string]any)
	raw, err := core.TableCSV(body)
	rows, _ := body["rows"].([]any)
	return raw, len(rows), err
}

// TableImported is what ImportTable did.
type TableImported struct {
	Rows     int
	Revision int
	// Errors are the validation errors of the saved draft.
	Errors []string
}

// ImportTable puts the rows of the CSV in place of the rows of the policy's
// decision table and saves the draft. A policy without a draft gets one
// started from its latest version. Nothing is published.
func (c *Client) ImportTable(id string, data []byte) (*TableImported, error) {
	doc, revision, err := c.draftDocument(id)
	if err != nil {
		return nil, err
	}
	body, _ := doc["body"].(map[string]any)
	rows, err := core.TableFromCSV(data, body)
	if err != nil {
		return nil, err
	}
	saved, errs, err := c.saveDraft(id, doc, revision)
	if err != nil {
		return nil, err
	}
	return &TableImported{Rows: rows, Revision: saved, Errors: errs}, nil
}
