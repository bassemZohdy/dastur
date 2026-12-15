package bench

import (
	"strings"
	"testing"
	"time"
)

// The harness itself is kept working by CI: a very short run of every case
// must finish without a failed request and produce all three tables. The
// numbers of such a run mean nothing; the measured baseline is BASELINE.md.
func TestHarness(t *testing.T) {
	if testing.Short() {
		t.Skip("runs real listeners for a few seconds")
	}
	rep, err := Run(Options{Sizes: []int{10}, Duration: 300 * time.Millisecond, Warmup: 50 * time.Millisecond, Concurrency: 4, Reload: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.InProcess) != 2 || len(rep.Latency) != 2 || len(rep.Load) != 2 {
		t.Fatalf("cases: %d in-process, %d latency, %d load", len(rep.InProcess), len(rep.Latency), len(rep.Load))
	}
	for _, e := range append(rep.Latency, rep.Load...) {
		if e.Requests == 0 || e.Errors != 0 {
			t.Errorf("%s, %d callers: %d requests, %d errors: %s", e.Interface, e.Concurrency, e.Requests, e.Errors, e.FirstError)
		}
	}
	for _, e := range rep.Load {
		if e.Reloads == 0 {
			t.Errorf("%s: the load run must reload the bundle while requests are in flight", e.Interface)
		}
	}
	md := rep.Markdown("test")
	for _, want := range []string{"In-process evaluation", "Interface latency, one caller", "Interface under load", "cel-go (cel@1)", "| grpc | 10 |"} {
		if !strings.Contains(md, want) {
			t.Errorf("the report lacks %q:\n%s", want, md)
		}
	}
}

func TestPercentile(t *testing.T) {
	s := Samples{}
	for i := 1; i <= 1000; i++ {
		s = append(s, time.Duration(i))
	}
	for q, want := range map[float64]time.Duration{50: 500, 99: 990, 99.9: 999, 100: 1000} {
		if got := s.Percentile(q); got != want {
			t.Errorf("p%v = %d, want %d", q, got, want)
		}
	}
	if (Samples{}).Percentile(99) != 0 {
		t.Error("no samples, no percentile")
	}
}

// The examples scenario must run on the shipped examples, scale the ones that
// can be scaled, and find no difference between indexed and scanned evaluation.
func TestExamplesScenario(t *testing.T) {
	rep, err := RunExamples(ExamplesOptions{Dir: "../examples", Sizes: []int{10, 50}, Time: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if m := rep.Mismatches(); len(m) > 0 {
		t.Fatalf("indexed and scanned evaluation differ: %v", m)
	}
	scaled := 0
	for _, c := range rep.Cases {
		if c.Scaled {
			scaled++
		}
	}
	if len(rep.Cases) < 15 || scaled == 0 {
		t.Fatalf("%d cases, %d scaled", len(rep.Cases), scaled)
	}
}

// The analytics scenario on a small memory store: every window answers, and
// the window larger than the read cap says it was truncated.
func TestAnalyticsScenario(t *testing.T) {
	if testing.Short() {
		t.Skip("seeds a store")
	}
	rep, err := RunAnalytics(AnalyticsOptions{Records: 60000, Reps: 2})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Store != "memory" || len(rep.Cases) != 5 {
		t.Fatalf("store %s, %d cases", rep.Store, len(rep.Cases))
	}
	all := rep.Cases[len(rep.Cases)-1]
	if !all.Truncated || all.RowsRead != rep.ReadCap {
		t.Errorf("all stored: truncated %v, %d rows read, cap %d", all.Truncated, all.RowsRead, rep.ReadCap)
	}
	if first := rep.Cases[0]; first.Truncated || first.RowsRead == 0 {
		t.Errorf("one hour: truncated %v, %d rows read", first.Truncated, first.RowsRead)
	}
}
