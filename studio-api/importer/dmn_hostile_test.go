package importer_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// dmnTable returns a DMN file with one decision: one input read from path,
// one output per name, and one rule whose input entry is entry. The decision
// id is idLen characters long.
func dmnTable(path, entry string, outputs int, idLen int) []byte {
	id := strings.Repeat("d", idLen)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<definitions xmlns="https://www.omg.org/spec/DMN/20191111/MODEL/" id="h" name="h" namespace="https://dastur.example/test">
<decision id="` + id + `" name="h"><decisionTable id="t" hitPolicy="FIRST">
<input id="i0"><inputExpression id="ie0" typeRef="integer"><text>` + path + `</text></inputExpression></input>`)
	for i := 0; i < outputs; i++ {
		fmt.Fprintf(&b, `<output id="o%d"/>`, i)
	}
	b.WriteString(`<rule id="r0"><inputEntry id="c0"><text>` + entry + `</text></inputEntry>`)
	for i := 0; i < outputs; i++ {
		fmt.Fprintf(&b, `<outputEntry id="d%d"><text>"x"</text></outputEntry>`, i)
	}
	b.WriteString(`</rule></decisionTable></decision></definitions>`)
	return []byte(b.String())
}

// findingBytes is the size of the findings of a policy.
func findingBytes(fs []importer.Finding) int {
	n := 0
	for _, f := range fs {
		n += len(f.Code) + len(f.At) + len(f.Message)
	}
	return n
}

// A long dotted input path costs memory quadratic in its length (the prefixes
// of the path are joined for the schema and for each guard). It is refused.
func TestDMNLongInputPathIsRefused(t *testing.T) {
	path := strings.TrimSuffix(strings.Repeat("a.", 8000), ".")
	var res importer.Result
	var err error
	alloc, elapsed := cedarAllocated(func() {
		res, err = importer.DMN(dmnTable(path, `1`, 1, 8), importer.Options{})
	})
	if err != nil {
		t.Fatalf("DMN: %v", err)
	}
	if alloc > hostileAllocCeiling || elapsed > 10*time.Second {
		t.Errorf("allocated %d bytes in %v; want under %d bytes", alloc, elapsed, hostileAllocCeiling)
	}
	if !hasRefusal(res.Policies[0].Refusals, "INPUT_PATH_TOO_LONG") {
		t.Errorf("want INPUT_PATH_TOO_LONG, got %+v", res.Policies[0].Refusals)
	}
}

// A table with very many outputs, each refused with the long decision id in
// its finding, yields a bounded report: capped findings, each of bounded text.
func TestDMNFindingsAreBounded(t *testing.T) {
	var res importer.Result
	var err error
	alloc, elapsed := cedarAllocated(func() {
		res, err = importer.DMN(dmnTable("customer.age", `1`, 5000, 2000), importer.Options{})
	})
	if err != nil {
		t.Fatalf("DMN: %v", err)
	}
	if alloc > hostileAllocCeiling || elapsed > 10*time.Second {
		t.Errorf("allocated %d bytes in %v; want under %d bytes", alloc, elapsed, hostileAllocCeiling)
	}
	p := res.Policies[0]
	if p.Document != nil || !hasRefusal(p.Refusals, "TOO_MANY_OUTPUTS") {
		t.Errorf("want the decision refused with TOO_MANY_OUTPUTS, got %d refusals", len(p.Refusals))
	}
	if len(p.Refusals) > 101 || findingBytes(p.Refusals) > 64<<10 {
		t.Errorf("refusals: %d findings, %d bytes; want at most 101 and 64 KiB", len(p.Refusals), findingBytes(p.Refusals))
	}
}

// Outputs under the limit with a long decision id: each refusal's text is clipped.
func TestDMNLongIDIsClippedInFindings(t *testing.T) {
	res, err := importer.DMN(dmnTable("customer.age", `1`, 60, 5000), importer.Options{})
	if err != nil {
		t.Fatalf("DMN: %v", err)
	}
	for _, f := range res.Policies[0].Refusals {
		if len(f.At) > 300 || len(f.Message) > 600 {
			t.Errorf("finding %s is %d and %d characters; want the file text clipped", f.Code, len(f.At), len(f.Message))
		}
	}
}

// An entry with a list of many alternatives, each carrying the guard of the
// path, is refused as too long while it is built.
func TestDMNLongEntryIsBounded(t *testing.T) {
	entry := strings.Repeat("1,", 60000) + "2"
	var res importer.Result
	var err error
	alloc, elapsed := cedarAllocated(func() {
		res, err = importer.DMN(dmnTable("customer.age", entry, 1, 8), importer.Options{MaxBytes: 1 << 20})
	})
	if err != nil {
		t.Fatalf("DMN: %v", err)
	}
	if alloc > hostileAllocCeiling || elapsed > 10*time.Second {
		t.Errorf("allocated %d bytes in %v; want under %d bytes", alloc, elapsed, hostileAllocCeiling)
	}
	if !hasRefusal(res.Policies[0].Refusals, "EXPRESSION_TOO_LONG") {
		t.Errorf("want EXPRESSION_TOO_LONG, got %+v", res.Policies[0].Refusals)
	}
}

// hasRefusal reports whether one of the findings has the code.
func hasRefusal(fs []importer.Finding, code string) bool {
	for _, f := range fs {
		if f.Code == code {
			return true
		}
	}
	return false
}

// A long mapping path is an error of the mapping: it costs quadratic memory in the guards.
func TestCedarLongMappingPathIsRefused(t *testing.T) {
	long := strings.TrimSuffix(strings.Repeat("a.", 2000), ".")
	var err error
	alloc, elapsed := cedarAllocated(func() {
		_, err = importer.Cedar(cedarPolicy(`context has a`), importer.CedarMapping{PolicyID: "x", Context: long}, importer.Options{})
	})
	if err == nil || errors.Is(err, importer.ErrLimit) {
		t.Errorf("want a mapping error, got %v", err)
	}
	if alloc > hostileAllocCeiling || elapsed > 10*time.Second {
		t.Errorf("allocated %d bytes in %v; want under %d bytes", alloc, elapsed, hostileAllocCeiling)
	}
}

// A decision with more findings than the list keeps still carries the standing
// warning EQUIVALENCE_NOT_CHECKED, as the last warning; FINDINGS_OMITTED counts
// only the findings that were really left out.
func TestDMNStandingWarningSurvivesTheCap(t *testing.T) {
	const rules = 150
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<definitions xmlns="https://www.omg.org/spec/DMN/20191111/MODEL/" id="h" name="h" namespace="https://dastur.example/test">
<decision id="many" name="many"><decisionTable id="t" hitPolicy="FIRST">
<input id="i0"><inputExpression id="ie0" typeRef="integer"><text>customer.age</text></inputExpression></input>
<output id="o0" name="d" typeRef="string"/>`)
	for i := 0; i < rules; i++ {
		// No rule id: each rule gets a generated one, and a ROW_ID_GENERATED warning.
		fmt.Fprintf(&b, `<rule><inputEntry id="c%d"><text>%d</text></inputEntry><outputEntry id="d%d"><text>"x"</text></outputEntry></rule>`, i, i, i)
	}
	b.WriteString(`</decisionTable></decision></definitions>`)
	res, err := importer.DMN([]byte(b.String()), importer.Options{})
	if err != nil {
		t.Fatalf("DMN: %v", err)
	}
	p := res.Policies[0]
	if p.Document == nil {
		t.Fatalf("the decision is refused: %+v", p.Refusals)
	}
	last := p.Warnings[len(p.Warnings)-1]
	if last.Code != "EQUIVALENCE_NOT_CHECKED" {
		t.Errorf("the last warning is %s; want EQUIVALENCE_NOT_CHECKED", last.Code)
	}
	omitted := -1
	for _, w := range p.Warnings {
		if w.Code == "FINDINGS_OMITTED" {
			fmt.Sscanf(w.Message, "%d more", &omitted)
		}
	}
	// The decision produced 1 INVALID_INPUT_INDETERMINATE and rules ROW_ID_GENERATED warnings.
	if want := 1 + rules - 100; omitted != want {
		t.Errorf("FINDINGS_OMITTED says %d left out; want %d", omitted, want)
	}
}
