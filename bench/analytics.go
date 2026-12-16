package bench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/bassemZohdy/dastur/config"
	studio "github.com/bassemZohdy/dastur/studio-api"
)

// AnalyticsOptions selects the analytics scenario.
type AnalyticsOptions struct {
	// Records is how many decision records to seed. Default 1,000,000.
	// The memory store keeps at most studio.MaxMemoryDecisions, so with it
	// the seeded count is lowered to that and the report says so.
	Records int
	// DatabaseURL selects the PostgreSQL store; "" selects the memory store.
	DatabaseURL string
	// Reps is how many times each window is requested. Default 30.
	Reps     int
	Progress io.Writer
}

// AnalyticsCase is the result of one window.
type AnalyticsCase struct {
	Window     string
	Matching   int // decisions stored in the window (seeded)
	RowsRead   int // decisions the report counted (answers and shadow records)
	Truncated  bool
	Latency    Samples
	ResponseKB int
}

// AnalyticsReport is the outcome of the analytics scenario.
type AnalyticsReport struct {
	Store      string // "postgres" or "memory"
	Seeded     int
	Requested  int
	SeedTime   time.Duration
	SeedNote   string
	Cases      []AnalyticsCase
	ReadCap    int
	Reps       int
	StartedUTC time.Time
}

// seedSpan is the time the seeded records are spread over, ending now.
const seedSpan = 7 * 24 * time.Hour

// AnalyticsRecord builds the decision record the runtime ships for decision
// number i of the benchmark policy: ten rules traced, one of them decided.
// Roughly one record in fifty is a shadow record, one in ten is answered by
// the default.
func AnalyticsRecord(i int, at time.Time) map[string]any {
	const rules = 10
	decided := fmt.Sprintf("rule-%04d", i%rules)
	trace := make([]any, 0, rules)
	status, outcome, defaulted := "FIRED", "DENY", i%10 == 9
	for r := 0; r < rules; r++ {
		id := fmt.Sprintf("rule-%04d", r)
		st := "NOT_APPLICABLE"
		if id == decided && !defaulted {
			st = "FIRED"
		}
		trace = append(trace, map[string]any{"rule": id, "status": st})
	}
	out := map[string]any{"status": status, "outcome": outcome, "reason": "Matched a rule",
		"trace": map[string]any{"mode": "full", "evaluated": trace}}
	rec := map[string]any{
		"id": fmt.Sprintf("bench-%08d", i), "time": at.UTC().Format(time.RFC3339Nano), "interface": "http", "caller": "svc-checkout",
		"policy": "bench", "version": 1, "latencyMicros": 40 + i%200,
		"input":  map[string]any{"amount": 500 + i%9000, "tier": "standard", "country": fmt.Sprintf("c%d", i%50)},
		"output": out,
	}
	switch {
	case defaulted:
		out["trace"].(map[string]any)["defaultApplied"] = true
		out["outcome"] = "ALLOW"
	default:
		rec["decidedBy"] = []string{decided}
	}
	if i%50 == 7 {
		rec["shadow"] = true
		rec["answered"] = map[string]any{"version": 1, "status": "FIRED", "outcome": "ALLOW", "differs": i%100 == 7}
	}
	return rec
}

// RunAnalytics seeds decision records into a Studio store and times
// GET /v1/policies/{id}/analytics over several windows, through the HTTP
// handler of a real Studio instance (no network between caller and handler:
// the figures are the server's work, not the transport's).
func RunAnalytics(o AnalyticsOptions) (*AnalyticsReport, error) {
	if o.Records <= 0 {
		o.Records = 1000000
	}
	if o.Reps <= 0 {
		o.Reps = 30
	}
	progress := func(f string, a ...any) {
		if o.Progress != nil {
			fmt.Fprintf(o.Progress, f+"\n", a...)
		}
	}
	ctx := context.Background()
	var store studio.Store
	rep := &AnalyticsReport{Requested: o.Records, Reps: o.Reps, ReadCap: studio.MaxAnalyticsDecisions, StartedUTC: time.Now().UTC()}
	if o.DatabaseURL != "" {
		pg, err := studio.OpenPostgres(ctx, o.DatabaseURL, 8)
		if err != nil {
			return nil, err
		}
		defer pg.Close()
		store, rep.Store = pg, "postgres"
	} else {
		store, rep.Store = studio.NewMemoryStore(), "memory"
		if o.Records > studio.MaxMemoryDecisions {
			o.Records = studio.MaxMemoryDecisions
			rep.SeedNote = fmt.Sprintf("the memory store keeps at most %d decision records (studio.MaxMemoryDecisions); %d were requested", studio.MaxMemoryDecisions, rep.Requested)
		}
	}
	rep.Seeded = o.Records

	const token, bundleKey = "bench-studio-token-0123456789abcdef", "bench-bundle-key-0123456789abcdef"
	cfg, err := config.Load(config.Studio, config.Source{Env: []string{
		"DASTUR_STUDIO_REGISTRY_STORE=memory", "DASTUR_STUDIO_AUTH_TOKEN=" + token, "DASTUR_STUDIO_INTERFACES_LISTEN=127.0.0.1:0",
		"DASTUR_STUDIO_DECISIONS_ENABLED=true", "DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY=" + bundleKey, "DASTUR_STUDIO_DECISIONS_RETENTION=720h"}})
	if err != nil {
		return nil, err
	}
	rt, err := studio.New(ctx, cfg, studio.Options{Store: store, Log: io.Discard})
	if err != nil {
		return nil, err
	}
	h := rt.Handler()
	call := func(method, path string, body any) (int, []byte) {
		var rd io.Reader
		if body != nil {
			j, _ := json.Marshal(body)
			rd = strings.NewReader(string(j))
		}
		req := httptest.NewRequest(method, path, rd)
		req.Host = "localhost"
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}
	doc := Policy("cel@1", 10, 1)
	delete(doc, "version")
	if s, b := call("POST", "/v1/policies", map[string]any{"document": doc}); s != http.StatusCreated {
		return nil, fmt.Errorf("create policy: %d %s", s, b)
	}
	if s, b := call("POST", "/v1/policies/bench/publish", nil); s != http.StatusCreated {
		return nil, fmt.Errorf("publish policy: %d %s", s, b)
	}

	// Seed straight into the store, newest last, in batches of the size the
	// ingest endpoint takes. The records are spread evenly over seedSpan.
	progress("analytics: seeding %d records into the %s store", o.Records, rep.Store)
	now := time.Now().UTC()
	step := seedSpan / time.Duration(o.Records)
	if step <= 0 {
		step = time.Nanosecond
	}
	start := time.Now()
	batch := make([]studio.StoredDecision, 0, studio.MaxDecisionBatch)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		n, err := store.AddDecisions(ctx, batch)
		if err == nil && n != len(batch) {
			err = fmt.Errorf("store kept %d of %d records of a batch", n, len(batch))
		}
		batch = batch[:0]
		return err
	}
	oldest := now.Add(-seedSpan)
	for i := 0; i < o.Records; i++ {
		at := oldest.Add(time.Duration(i) * step)
		rec := AnalyticsRecord(i, at)
		raw, _ := json.Marshal(rec)
		shadow, _ := rec["shadow"].(bool)
		status, outcome := "FIRED", rec["output"].(map[string]any)["outcome"].(string)
		batch = append(batch, studio.StoredDecision{
			DecisionSummary: studio.DecisionSummary{ID: rec["id"].(string), Time: at, Environment: "prod", Runtime: "bench-1", Policy: "bench", Version: 1,
				Status: status, Outcome: outcome, Mode: "full", Shadow: shadow, Differs: shadow && i%100 == 7, Interface: "http", Caller: "svc-checkout", LatencyMicros: int64(40 + i%200)},
			ReceivedAt: at, Record: raw,
		})
		if len(batch) == studio.MaxDecisionBatch {
			if err := flush(); err != nil {
				return nil, err
			}
			if (i+1)%100000 == 0 {
				progress("analytics: seeded %d", i+1)
			}
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	rep.SeedTime = time.Since(start)

	perHour := int(float64(o.Records) / seedSpan.Hours())
	windows := []struct {
		name  string
		since time.Duration // 0: no window at all
	}{{"last 1 hour", time.Hour}, {"last 6 hours", 6 * time.Hour}, {"last 24 hours", 24 * time.Hour}, {"last 7 days", seedSpan}, {"no window (all stored)", 0}}
	for _, w := range windows {
		q := url.Values{"environment": {"prod"}}
		matching := o.Records
		if w.since > 0 {
			q.Set("from", now.Add(-w.since).Format(time.RFC3339))
			matching = min(o.Records, perHour*int(w.since.Hours()))
		}
		path := "/v1/policies/bench/analytics?" + q.Encode()
		progress("analytics: %s", w.name)
		c := AnalyticsCase{Window: w.name, Matching: matching}
		call("GET", path, nil) // warm-up
		for r := 0; r < o.Reps; r++ {
			t0 := time.Now()
			s, b := call("GET", path, nil)
			d := time.Since(t0)
			if s != http.StatusOK {
				return nil, fmt.Errorf("analytics %s: %d %s", w.name, s, b)
			}
			c.Latency = append(c.Latency, d)
			if r == 0 {
				var a struct {
					Decisions int  `json:"decisions"`
					Truncated bool `json:"truncated"`
					Shadow    struct {
						Decisions int `json:"decisions"`
					} `json:"shadow"`
				}
				if err := json.Unmarshal(b, &a); err != nil {
					return nil, err
				}
				c.RowsRead, c.Truncated, c.ResponseKB = a.Decisions+a.Shadow.Decisions, a.Truncated, len(b)/1024
			}
		}
		sort.Slice(c.Latency, func(i, j int) bool { return c.Latency[i] < c.Latency[j] })
		rep.Cases = append(rep.Cases, c)
	}
	return rep, nil
}

// Markdown renders the report.
func (r *AnalyticsReport) Markdown(hardware string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Analytics over a large decision store\n\n%s\n\n", hardware)
	fmt.Fprintf(&b, "Store: **%s**. Records seeded: %d (%d requested), in %s. Each window requested %d times after one warm-up; percentiles are of those %d samples. The report reads at most %d decisions (`studio.MaxAnalyticsDecisions`).\n\n",
		r.Store, r.Seeded, r.Requested, r.SeedTime.Round(time.Millisecond), r.Reps, r.Reps, r.ReadCap)
	if r.SeedNote != "" {
		fmt.Fprintf(&b, "Note: %s.\n\n", r.SeedNote)
	}
	b.WriteString("| Window | Stored in window | Rows read | Truncated | p50 | p99 | max | Response |\n|---|---|---|---|---|---|---|---|\n")
	for _, c := range r.Cases {
		fmt.Fprintf(&b, "| %s | %d | %d | %v | %s | %s | %s | %d KB |\n", c.Window, c.Matching, c.RowsRead, c.Truncated,
			dur(c.Latency.Percentile(50)), dur(c.Latency.Percentile(99)), dur(c.Latency[len(c.Latency)-1]), c.ResponseKB)
	}
	return b.String()
}
