package importer_test

import (
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/studio-api/importer"
)

// hostileAllocCeiling is the bytes a hostile Cedar file may allocate in total.
// It is generous: a correct bounded translation allocates a few MiB.
const hostileAllocCeiling = 64 << 20

// cedarAllocated runs f and returns the bytes it allocated and how long it took.
func cedarAllocated(f func()) (uint64, time.Duration) {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	f()
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc, elapsed
}

// cedarPolicy wraps one condition in a policy with the default mapping.
func cedarPolicy(cond string) []byte {
	return []byte("permit (principal, action, resource) when { " + cond + " };")
}

// A chained relation is a syntax error in Cedar: a has b has c and a < b < c do not parse.
func TestCedarRefusesChainedRelations(t *testing.T) {
	for _, src := range []string{
		`context has a has b`,
		`context.a < context.b < 3`,
		`context.a == 1 == true`,
	} {
		_, err := importer.Cedar(cedarPolicy(src), importer.CedarMapping{PolicyID: "x"}, importer.Options{})
		if err == nil || errors.Is(err, importer.ErrLimit) {
			t.Errorf("%s: want a syntax error, got %v", src, err)
		}
	}
}

// Parenthesised has nests: its base is written twice, so the output doubles per level.
// Before the bound, 22 levels allocated hundreds of MiB.
func TestCedarHasNestingIsBounded(t *testing.T) {
	cond := strings.Repeat("(", 22) + "context has a" + strings.Repeat(") has a", 22)
	var res importer.Result
	var err error
	alloc, elapsed := cedarAllocated(func() {
		res, err = importer.Cedar(cedarPolicy(cond), importer.CedarMapping{PolicyID: "x"}, importer.Options{})
	})
	if err != nil {
		t.Fatalf("Cedar: %v", err)
	}
	if alloc > hostileAllocCeiling || elapsed > 10*time.Second {
		t.Errorf("allocated %d bytes in %v; want under %d bytes", alloc, elapsed, hostileAllocCeiling)
	}
	assertTooLong(t, res)
}

// An && chain re-copies a growing string at each operand: the output must stay bounded.
func TestCedarLongAndChainIsBounded(t *testing.T) {
	cond := strings.Repeat("context has a && ", 2000) + "true"
	var res importer.Result
	var err error
	alloc, elapsed := cedarAllocated(func() {
		res, err = importer.Cedar(cedarPolicy(cond), importer.CedarMapping{PolicyID: "x"}, importer.Options{})
	})
	if err != nil {
		t.Fatalf("Cedar: %v", err)
	}
	if alloc > hostileAllocCeiling || elapsed > 10*time.Second {
		t.Errorf("allocated %d bytes in %v; want under %d bytes", alloc, elapsed, hostileAllocCeiling)
	}
	assertTooLong(t, res)
}

// Many when clauses are joined one by one: the join must stop at the bound.
func TestCedarManyWhenClausesAreBounded(t *testing.T) {
	clauses := strings.Repeat("when { context has a } ", 2000)
	src := []byte("permit (principal, action, resource) " + clauses + ";")
	var res importer.Result
	var err error
	alloc, elapsed := cedarAllocated(func() {
		res, err = importer.Cedar(src, importer.CedarMapping{PolicyID: "x"}, importer.Options{})
	})
	if err != nil {
		t.Fatalf("Cedar: %v", err)
	}
	if alloc > hostileAllocCeiling || elapsed > 10*time.Second {
		t.Errorf("allocated %d bytes in %v; want under %d bytes", alloc, elapsed, hostileAllocCeiling)
	}
	assertTooLong(t, res)
}

// An ordering of two non-literals writes both sides twice; nested inside
// another ordering, the output grows by a factor of four per level.
func TestCedarNestedOrderingIsBounded(t *testing.T) {
	cond := "(context has a)"
	for i := 0; i < 22; i++ {
		cond = "(" + cond + " < context.b)"
	}
	var res importer.Result
	var err error
	alloc, elapsed := cedarAllocated(func() {
		res, err = importer.Cedar(cedarPolicy(cond), importer.CedarMapping{PolicyID: "x"}, importer.Options{})
	})
	if err != nil {
		t.Fatalf("Cedar: %v", err)
	}
	if alloc > hostileAllocCeiling || elapsed > 10*time.Second {
		t.Errorf("allocated %d bytes in %v; want under %d bytes", alloc, elapsed, hostileAllocCeiling)
	}
	assertTooLong(t, res)
}

// assertTooLong checks that the policy is refused with EXPRESSION_TOO_LONG and carries no document.
func assertTooLong(t *testing.T, res importer.Result) {
	t.Helper()
	if len(res.Policies) != 1 {
		t.Fatalf("policies: %+v", res.Policies)
	}
	p := res.Policies[0]
	if p.Document != nil {
		t.Fatalf("a too long condition has a document")
	}
	for _, f := range p.Refusals {
		if f.Code == "EXPRESSION_TOO_LONG" {
			return
		}
	}
	t.Fatalf("want EXPRESSION_TOO_LONG, got %+v", p.Refusals)
}

// A policy set with more findings than the list keeps still carries the
// standing warnings, EQUIVALENCE_NOT_CHECKED among them.
func TestCedarStandingWarningSurvivesTheCap(t *testing.T) {
	src := []byte(strings.Repeat("permit (principal, action, resource);\n", 150))
	res, err := importer.Cedar(src, importer.CedarMapping{PolicyID: "x"}, importer.Options{})
	if err != nil {
		t.Fatalf("Cedar: %v", err)
	}
	p := res.Policies[0]
	if p.Document == nil {
		t.Fatalf("refused: %+v", p.Refusals)
	}
	found := false
	for _, w := range p.Warnings {
		if w.Code == "EQUIVALENCE_NOT_CHECKED" {
			found = true
		}
	}
	if !found {
		t.Errorf("no EQUIVALENCE_NOT_CHECKED among %d warnings", len(p.Warnings))
	}
}
