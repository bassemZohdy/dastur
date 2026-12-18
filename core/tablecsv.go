package core

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// A decision table as CSV (FEAT-013.2), so that its rows can be edited in a
// spreadsheet. One line per row of the table, under this header:
//
//	id,description,priority,when:<column id>...,outcome,outcomeExpr,reason,obligations
//
// A when cell is the expression of that column; empty matches anything.
// outcome is a JSON value, or plain text for a string that is not JSON;
// obligations is a JSON array. The hit policy and the labels of the columns
// are not in the file: they stay with the policy.
//
// A spreadsheet runs a cell that starts with =, +, - or @ as a formula. The
// export puts an apostrophe before such a cell (and before one that starts
// with an apostrophe), and the import takes one leading apostrophe away.

const whenPrefix = "when:"

var tableCSVFixed = []string{"id", "description", "priority", "outcome", "outcomeExpr", "reason", "obligations"}

// maxTableCSVRows bounds what an import builds from a file.
const maxTableCSVRows = 10000

func csvGuard(cell string) string {
	if cell != "" && strings.ContainsRune("=+-@\t\r'", rune(cell[0])) {
		return "'" + cell
	}
	return cell
}

func csvUnguard(cell string) string { return strings.TrimPrefix(cell, "'") }

// csvValue writes a JSON value into a cell: a string as it is, unless it
// is empty or would read back as another JSON value; anything else as JSON.
func csvValue(v any) (string, error) {
	if s, ok := v.(string); ok && s != "" && !json.Valid([]byte(s)) {
		return s, nil
	}
	raw, err := json.Marshal(v)
	return string(raw), err
}

func decodeNumberJSON(text string, into any) error {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("text after the JSON value")
	}
	return nil
}

// TableCSV writes the rows of a decision table, the body of a policy
// document, as CSV.
func TableCSV(body map[string]any) ([]byte, error) {
	if body["kind"] != "table" {
		return nil, errors.New("the policy body is not a decision table: only a table has rows to export as CSV")
	}
	var columns []string
	header := []string{"id", "description", "priority"}
	cols, _ := body["columns"].([]any)
	for _, c := range cols {
		m, _ := c.(map[string]any)
		id, _ := m["id"].(string)
		if id == "" {
			return nil, errors.New("a column of the table has no id")
		}
		columns = append(columns, id)
		header = append(header, whenPrefix+id)
	}
	header = append(header, "outcome", "outcomeExpr", "reason", "obligations")
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(header); err != nil {
		return nil, err
	}
	rows, _ := body["rows"].([]any)
	for i, r := range rows {
		row, ok := r.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("row %d of the table is not an object", i+1)
		}
		str := func(m map[string]any, key string) string { s, _ := m[key].(string); return s }
		rec := []string{str(row, "id"), str(row, "description"), ""}
		if p, has := row["priority"]; has {
			rec[2] = fmt.Sprint(p)
		}
		when, _ := row["when"].(map[string]any)
		for name := range when {
			known := false
			for _, c := range columns {
				known = known || c == name
			}
			if !known {
				return nil, fmt.Errorf("row %d (%s) has a cell for %s, which is not a column of the table", i+1, rec[0], name)
			}
		}
		for _, c := range columns {
			rec = append(rec, str(when, c))
		}
		then, _ := row["then"].(map[string]any)
		outcome, obligations := "", ""
		if v, has := then["outcome"]; has {
			text, err := csvValue(v)
			if err != nil {
				return nil, fmt.Errorf("row %d (%s): %w", i+1, rec[0], err)
			}
			outcome = text
		}
		if v, has := then["obligations"]; has {
			raw, err := json.Marshal(v)
			if err != nil {
				return nil, fmt.Errorf("row %d (%s): %w", i+1, rec[0], err)
			}
			obligations = string(raw)
		}
		rec = append(rec, outcome, str(then, "outcomeExpr"), str(then, "reason"), obligations)
		for j := range rec {
			rec[j] = csvGuard(rec[j])
		}
		if err := w.Write(rec); err != nil {
			return nil, err
		}
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

// TableFromCSV reads rows written by TableCSV, or in a spreadsheet, and
// puts them in place of the rows of the table. The columns of the table
// become the when: columns of the header, in its order; a column the table
// already has keeps its label. It returns the number of rows, and changes
// body only when the whole file was read. The expressions and outcomes are
// not checked here: that is the validation of the policy.
func TableFromCSV(data []byte, body map[string]any) (int, error) {
	if body["kind"] != "table" {
		return 0, errors.New("the policy body is not a decision table: CSV rows can be imported into a table only")
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	header, err := r.Read()
	if err == io.EOF {
		return 0, errors.New("the file is empty: the first line names the columns")
	}
	if err != nil {
		return 0, err
	}
	at := map[string]int{}
	var columns []string
	for i, h := range header {
		h = strings.TrimSpace(h)
		if _, dup := at[h]; dup {
			return 0, fmt.Errorf("the header names %s twice", h)
		}
		at[h] = i
		if name, ok := strings.CutPrefix(h, whenPrefix); ok {
			if name == "" {
				return 0, errors.New("the header has a when: column without a column id")
			}
			columns = append(columns, name)
			continue
		}
		known := false
		for _, f := range tableCSVFixed {
			known = known || f == h
		}
		if !known {
			return 0, fmt.Errorf("unknown column %q in the header: the columns are %s and when:<column id>", h, strings.Join(tableCSVFixed, ", "))
		}
	}
	if _, ok := at["id"]; !ok {
		return 0, errors.New("the header has no id column")
	}
	if len(columns) == 0 {
		return 0, errors.New("the header has no when:<column id> column: a table needs at least one")
	}
	var rows []any
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		line, _ := r.FieldPos(0)
		fail := func(format string, args ...any) (int, error) {
			return 0, fmt.Errorf("line %d: %s", line, fmt.Sprintf(format, args...))
		}
		if len(rows) == maxTableCSVRows {
			return fail("the file has more than %d rows", maxTableCSVRows)
		}
		cell := func(name string) string {
			i, ok := at[name]
			if !ok {
				return ""
			}
			return csvUnguard(rec[i])
		}
		row := map[string]any{}
		if row["id"] = strings.TrimSpace(cell("id")); row["id"] == "" {
			return fail("the row has no id")
		}
		if d := cell("description"); d != "" {
			row["description"] = d
		}
		if p := strings.TrimSpace(cell("priority")); p != "" {
			n, err := strconv.ParseInt(p, 10, 64)
			if err != nil {
				return fail("priority %q is not a whole number", p)
			}
			row["priority"] = n
		}
		when := map[string]any{}
		for _, c := range columns {
			if src := cell(whenPrefix + c); strings.TrimSpace(src) != "" {
				when[c] = src
			}
		}
		row["when"] = when
		then := map[string]any{}
		outcome, expr := cell("outcome"), cell("outcomeExpr")
		switch {
		case outcome != "" && expr != "":
			return fail("the row has both outcome and outcomeExpr: fill in one")
		case outcome == "" && expr == "":
			return fail("the row has neither outcome nor outcomeExpr (an empty text outcome is written \"\")")
		case expr != "":
			then["outcomeExpr"] = expr
		default:
			var v any = outcome
			if json.Valid([]byte(outcome)) {
				if err := decodeNumberJSON(outcome, &v); err != nil {
					return fail("outcome: %v", err)
				}
			}
			then["outcome"] = v
		}
		if reason := cell("reason"); reason != "" {
			then["reason"] = reason
		}
		if o := strings.TrimSpace(cell("obligations")); o != "" {
			var list []any
			if err := decodeNumberJSON(o, &list); err != nil {
				return fail("obligations must be a JSON array: %v", err)
			}
			then["obligations"] = list
		}
		row["then"] = then
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return 0, errors.New("the file has a header and no rows")
	}
	labels := map[string]any{}
	if old, ok := body["columns"].([]any); ok {
		for _, c := range old {
			if m, ok := c.(map[string]any); ok {
				if id, _ := m["id"].(string); id != "" {
					if l, has := m["label"]; has {
						labels[id] = l
					}
				}
			}
		}
	}
	cols := make([]any, 0, len(columns))
	for _, c := range columns {
		col := map[string]any{"id": c}
		if l, has := labels[c]; has {
			col["label"] = l
		}
		cols = append(cols, col)
	}
	body["columns"], body["rows"] = cols, rows
	return len(rows), nil
}
