package operator_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/operator"
	"github.com/bassemZohdy/dastur/spec"
)

// How many Policy objects the scale tests create at once. DASTUR_TEST_SCALE
// changes it (for a quick run while editing the test).
func scaleObjects() int {
	if n, err := strconv.Atoi(os.Getenv("DASTUR_TEST_SCALE")); err == nil && n > 0 {
		return n
	}
	return 2000
}

// The ceilings of the scale tests, per object. They are not measured
// figures with a margin added blindly; each follows from what the operator
// has to do for one new object:
//
//   - Studio: Apply asks for the state of the policy (a few reads), creates
//     it, puts its test cases and publishes it: about 7 calls. The operator
//     then sees its own status patch come back and does not ask again. 12
//     allows for the reads the studio client makes and one retry; a loop
//     that asks again for every event or every resync would be at 100 or
//     more over the length of the test.
//   - API server writes: one patch to add the finalizer, one to write the
//     status. 2 are needed; 4 leaves room for one conflict and one retry.
//   - API server lists: the list at the start, and again only when a watch
//     is told that its version is too old. The test allows 3 in all. A list
//     is counted once however many pages it is read in: the operator's
//     first list can come after the objects were created (it starts in the
//     background, and on a busy machine it did), and 2,000 objects at 250
//     to a page are then one list in eight requests, not eight lists
//     (FEAT-024).
const (
	studioPerObject = 12
	writesPerObject = 4
	listsInAll      = 3
)

// scaleBackend is what the scale test needs of the API server it runs
// against: the stand-in, or a real kube-apiserver.
type scaleBackend struct {
	create func(i int)                       // create object i
	phases func(n int) (published, bad int)  // how many of n objects are Published, and how many are Refused or in Error
	writes func() (finalizers, statuses int) // writes the operator made, as the API server counted them
	lists  func() int                        // lists of the API server, each counted once whatever its pages
	pages  func() int                        // the pages those lists were read in; nil when not counted
}

func scaleName(i int) string { return fmt.Sprintf("p-%05d", i) }

// scaleRun creates n objects at once, waits until every one is Published,
// and reports and checks what it cost.
func scaleRun(t *testing.T, w *world, b scaleBackend, n int) time.Duration {
	t.Helper()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	start := time.Now()
	for i := 0; i < n; i++ {
		b.create(i)
	}
	created := time.Since(start)

	deadline := time.Now().Add(10 * time.Minute)
	var published, bad int
	var lastLog time.Time
	for time.Now().Before(deadline) {
		published, bad = b.phases(n)
		if published == n || bad > 0 {
			break
		}
		if time.Since(lastLog) > 10*time.Second {
			t.Logf("%d of %d Published after %s", published, n, time.Since(start).Round(time.Second))
			lastLog = time.Now()
		}
		time.Sleep(200 * time.Millisecond)
	}
	if published != n {
		t.Fatalf("%d of %d objects are Published, %d Refused or in Error, after %s", published, n, bad, time.Since(start).Round(time.Millisecond))
	}
	reconciled := time.Since(start)

	// A quiet period: with everything Published nothing is left to do, and a
	// loop that does not settle shows here as requests that keep coming.
	settleStudio, settleWrites := w.studioReqs.Load(), 0
	f0, s0 := b.writes()
	time.Sleep(3 * time.Second)
	f1, s1 := b.writes()
	settleStudio = w.studioReqs.Load() - settleStudio
	settleWrites = (f1 - f0) + (s1 - s0)

	runtime.GC()
	runtime.ReadMemStats(&after)

	studioReqs := w.studioReqs.Load()
	fin, st := f1, s1
	lists := b.lists()
	if pages := b.pages; pages != nil {
		t.Logf("scale: the lists were read in %d pages", pages())
	}
	t.Logf("scale: %d objects; created in %s, all Published after %s (%s per object)", n, created.Round(time.Millisecond), reconciled.Round(time.Millisecond), (reconciled / time.Duration(n)).Round(time.Microsecond))
	t.Logf("scale: requests to Studio: %d (%.1f per object); writes to the API server: %d finalizer + %d status (%.1f per object); lists: %d", studioReqs, float64(studioReqs)/float64(n), fin, st, float64(fin+st)/float64(n), lists)
	t.Logf("scale: in the quiet 3s after: %d requests to Studio, %d writes to the API server", settleStudio, settleWrites)
	t.Logf("scale: memory of the whole test process (operator, Studio and the stand-in API server together) after GC: HeapAlloc %d MiB (was %d MiB before), HeapInuse %d MiB, Sys %d MiB, NumGC %d, goroutines %d",
		after.HeapAlloc>>20, before.HeapAlloc>>20, after.HeapInuse>>20, after.Sys>>20, after.NumGC, runtime.NumGoroutine())

	// The operator asks Studio about one object at a time; at the 8 ms an
	// object measured on the stand-ins the 2,000 take 16 s. Three minutes
	// are for a slow machine or a real API server, and for nothing worse
	// than that: it fails a pass that has become quadratic in a worse way.
	if reconciled > 3*time.Minute {
		t.Errorf("%d objects took %s to reach Published, the ceiling is 3 minutes", n, reconciled.Round(time.Second))
	}
	if per := float64(studioReqs) / float64(n); per > studioPerObject {
		t.Errorf("%.1f requests to Studio per object, the ceiling is %d", per, studioPerObject)
	}
	if per := float64(fin+st) / float64(n); per > writesPerObject {
		t.Errorf("%.1f writes to the API server per object, the ceiling is %d", per, writesPerObject)
	}
	if lists > listsInAll {
		t.Errorf("%d lists of the API server, the ceiling is %d", lists, listsInAll)
	}
	if settleStudio > 0 || settleWrites > 0 {
		t.Errorf("the operator was not quiet with every object Published: %d requests to Studio and %d writes in 3s", settleStudio, settleWrites)
	}
	// 256 KiB an object is far above what a Policy, its status and its
	// bundle weigh; the figure is a guard against a leak that grows with
	// every event, not an estimate.
	// (Not with the real Studio, whose heap is Studio's own, see studioStandIn.)
	if limit := uint64(n) * 256 << 10; after.HeapAlloc > limit+before.HeapAlloc && os.Getenv("DASTUR_TEST_SCALE_REAL_STUDIO") == "" {
		t.Errorf("the heap holds %d MiB after GC, the ceiling is %d MiB for %d objects", after.HeapAlloc>>20, (limit+before.HeapAlloc)>>20, n)
	}
	return reconciled
}

// The operator against 2,000 objects created at once, on the stand-in API
// server.
func TestOperatorAtScale(t *testing.T) {
	scaleOnStandIn(t, scaleObjects())
}

func scaleOnStandIn(t *testing.T, n int) time.Duration {
	// A resync of ten minutes: the periodic pass asks Studio about every
	// object, which is the design but not what is measured here.
	var w *world
	if os.Getenv("DASTUR_TEST_SCALE_REAL_STUDIO") != "" {
		w = start(t, []string{"DASTUR_STUDIO_AUTH_TOKEN=" + studioToken}, studioToken, "DASTUR_OPERATOR_RESYNC=10m")
	} else {
		w = startWith(t, newStudioStandIn(), studioToken, "DASTUR_OPERATOR_RESYNC=10m")
	}
	w.api.setPageSize(250) // what the operator asks for
	return scaleRun(t, w, scaleBackend{
		create: func(i int) { w.apply("policies", scaleName(i), window(scaleName(i), 20+i%4)) },
		phases: func(n int) (int, int) {
			w.api.mu.Lock()
			defer w.api.mu.Unlock()
			var ok, bad int
			for _, o := range w.api.objects {
				st, _ := o["status"].(map[string]any)
				switch st["phase"] {
				case operator.PhasePublished:
					ok++
				case operator.PhaseRefused, operator.PhaseError:
					bad++
				}
			}
			return ok, bad
		},
		writes: func() (int, int) { r := w.api.requests(); return r["finalizer"], r["status"] },
		lists:  func() int { return w.api.requests()["list"] },
		pages:  func() int { return w.api.requests()["listPage"] },
	}, n)
}

// A pass over n objects must cost n, not n squared (FEAT-016: Runtime.owner
// used to parse every cached document for each object reconciled). The same
// run at 500, 1,000 and 2,000 objects; the time to reach Published for 2,000
// must be under 6 times that of 500. Linear growth gives 4; the old
// quadratic one gave 11 (1.4 s and 16 s) and would give 16 in the limit. 6
// leaves half as much again for noise (a fixed cost at 500 objects makes
// the real ratio a little lower than 4, GC and a busy machine a little
// higher; measured 2.1 to 4.1, the low ones when the first, 500-object run
// pays for warming up).
func TestOperatorScaleIsLinear(t *testing.T) {
	// A ratio of timings is only meaningful on a machine that is doing
	// nothing else: with other test packages running beside it, it failed
	// now and then. Run it alone: DASTUR_TEST_SCALE_LINEAR=1 go test -run TestOperatorScaleIsLinear ./operator/
	if os.Getenv("DASTUR_TEST_SCALE_LINEAR") == "" {
		t.Skip("a timing ratio; run it alone with DASTUR_TEST_SCALE_LINEAR=1")
	}
	if os.Getenv("DASTUR_TEST_SCALE") != "" || os.Getenv("DASTUR_TEST_SCALE_REAL_STUDIO") != "" {
		t.Skip("compares fixed counts on the stand-ins; DASTUR_TEST_SCALE and DASTUR_TEST_SCALE_REAL_STUDIO change what is measured")
	}
	took := map[int]time.Duration{}
	for _, n := range []int{500, 1000, 2000} {
		// The faster of two runs: one slow outlier (a pause of the machine,
		// 4.7 s for 2,000 once) says nothing about the growth, and a
		// quadratic pass is slow in both.
		took[n] = min(scaleOnStandIn(t, n), scaleOnStandIn(t, n))
		t.Logf("linear: %d objects all Published after %s (%s per object)", n, took[n].Round(time.Millisecond), (took[n] / time.Duration(n)).Round(time.Microsecond))
	}
	ratio := float64(took[2000]) / float64(took[500])
	t.Logf("linear: time(2000) / time(500) = %.2f (linear 4, quadratic 16, limit 6)", ratio)
	if ratio >= 6 {
		t.Errorf("time(2000) = %s is %.1f times time(500) = %s; the limit is 6 (linear is 4)", took[2000], ratio, took[500])
	}
}

// The same against a real kube-apiserver with etcd, where the binaries are
// named.
func TestOperatorAtScaleAgainstKubernetes(t *testing.T) {
	apiserver, etcd := os.Getenv("DASTUR_TEST_KUBE_APISERVER"), os.Getenv("DASTUR_TEST_ETCD")
	if apiserver == "" || etcd == "" {
		t.Skip("DASTUR_TEST_KUBE_APISERVER and DASTUR_TEST_ETCD are not set: the operator is NOT tested at scale against a real API server")
	}
	n := scaleObjects()
	c := startCluster(t, apiserver, etcd)
	installPolicyCRD(t, c)
	// The stand-in Studio, behind a counting door.
	w := &world{t: t}
	door := countingDoor(t, newStudioStandIn(), &w.studioReqs)
	tokenFile := filepath.Join(t.TempDir(), "token")
	os.WriteFile(tokenFile, []byte(operatorToken), 0o600)
	var err error
	ocfg, err := config.Load(config.Operator, config.Source{Env: []string{
		"DASTUR_OPERATOR_STUDIO_URL=" + door, "DASTUR_OPERATOR_STUDIO_TOKEN=" + studioToken,
		"DASTUR_OPERATOR_KUBERNETES_API_SERVER=" + c.url, "DASTUR_OPERATOR_KUBERNETES_TOKEN_FILE=" + tokenFile, "DASTUR_OPERATOR_KUBERNETES_CA_FILE=" + c.ca,
		"DASTUR_OPERATOR_KUBERNETES_NAMESPACE=policies", "DASTUR_OPERATOR_RESYNC=10m", "DASTUR_OPERATOR_INTERFACES_LISTEN=127.0.0.1:0",
	}})
	if err != nil {
		t.Fatal(err)
	}
	op, err := operator.New(ocfg, operator.Options{Log: io.Discard, RetryBase: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := op.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		op.Shutdown(ctx)
	}()

	// What the API server counted of the operator's requests: its metrics,
	// by verb and subresource, for the policies resource.
	metric := func(verb, subresource string) int {
		req := c.metrics()
		total := 0
		for _, line := range strings.Split(req, "\n") {
			if !strings.HasPrefix(line, "apiserver_request_total{") || !strings.Contains(line, `resource="policies"`) ||
				!strings.Contains(line, `verb="`+verb+`"`) || !strings.Contains(line, `subresource="`+subresource+`"`) {
				continue
			}
			if f := strings.Fields(line); len(f) > 0 {
				v, _ := strconv.ParseFloat(f[len(f)-1], 64)
				total += int(v)
			}
		}
		return total
	}
	scaleRun(t, w, scaleBackend{
		create: func(i int) {
			doc, err := spec.Decode("spec.yaml", []byte(window(scaleName(i), 20+i%4)))
			if err != nil {
				t.Fatal(err)
			}
			c.mustCreate(map[string]any{
				"apiVersion": operator.Group + "/" + operator.Version, "kind": "Policy",
				"metadata": map[string]any{"name": scaleName(i), "namespace": "policies"}, "spec": doc,
			})
		},
		phases: func(n int) (int, int) {
			// One list, in pages, as kubectl get would.
			var ok, bad int
			token := ""
			for {
				path := fmt.Sprintf(collections["Policy"], "policies") + "?limit=500"
				if token != "" {
					path += "&continue=" + token
				}
				_, m := c.do("GET", path, adminToken, "", nil)
				for _, it := range asList(m["items"]) {
					st, _ := it.(map[string]any)["status"].(map[string]any)
					switch st["phase"] {
					case operator.PhasePublished:
						ok++
					case operator.PhaseRefused, operator.PhaseError:
						bad++
					}
				}
				meta, _ := m["metadata"].(map[string]any)
				token, _ = meta["continue"].(string)
				if token == "" {
					return ok, bad
				}
			}
		},
		// The operator's own: its patches of the main resource are the
		// finalizers, those of the status subresource the statuses.
		writes: func() (int, int) { return metric("PATCH", ""), metric("PATCH", "status") },
		// The test lists the objects itself, as the admin, and the metric of
		// the API server cannot tell the callers apart: not counted here.
		lists: func() int { return 0 },
	}, n)
}

// countingDoor serves handler on a port of its own and counts the requests.
func countingDoor(t *testing.T, handler http.Handler, n *atomic.Int64) string {
	t.Helper()
	door := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		n.Add(1)
		handler.ServeHTTP(rw, r)
	}))
	t.Cleanup(door.Close)
	return door.URL
}

// studioStandIn is a stand-in for Studio that answers the calls of
// studioclient.Apply and Retire and nothing else; any other call is a 501, so
// that a change of the client shows. It exists because the real Studio, with
// its in-memory store, takes about 46 ms and 0.6 MiB of heap per policy at
// 500 policies and more for each further one (every publish builds and
// compiles a bundle under the store's lock), which would make a test of the
// operator at 2,000 objects a test of Studio that runs for many minutes. Set
// DASTUR_TEST_SCALE_REAL_STUDIO=1 to run the scale test against the real one.
type studioStandIn struct {
	mu       sync.Mutex
	policies map[string]*standInPolicy
}

type standInPolicy struct {
	document json.RawMessage
	tests    json.RawMessage
	version  int
	retired  bool
}

func newStudioStandIn() *studioStandIn { return &studioStandIn{policies: map[string]*standInPolicy{}} }

func (s *studioStandIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(code int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(body)
	}
	fail := func(code int, c, msg string) {
		reply(code, map[string]any{"error": map[string]any{"code": c, "message": msg}})
	}
	raw, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v1/policies")
	if r.URL.Path == "/v1/policies" && r.Method == "POST" {
		var in struct {
			Document json.RawMessage `json:"document"`
		}
		var doc struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &in) != nil || json.Unmarshal(in.Document, &doc) != nil || doc.ID == "" {
			fail(400, "INVALID_REQUEST", "no document")
			return
		}
		s.policies[doc.ID] = &standInPolicy{document: in.Document}
		reply(201, map[string]any{"revision": 1, "basedOnVersion": 0, "document": in.Document})
		return
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	p := s.policies[parts[0]]
	if p == nil && !(r.Method == "POST" && len(parts) == 2 && parts[1] == "retire") {
		fail(404, "NOT_FOUND", "no such policy")
		return
	}
	switch {
	case len(parts) == 1 && r.Method == "GET":
		reply(200, map[string]any{"id": parts[0], "latestVersion": p.version, "retired": p.retired})
	case len(parts) == 2 && parts[1] == "draft" && r.Method == "GET":
		revision := 0
		if p.version == 0 {
			revision = 1
		}
		reply(200, map[string]any{"revision": revision, "basedOnVersion": p.version, "document": p.document})
	case len(parts) == 2 && parts[1] == "draft" && r.Method == "PUT":
		var in struct {
			Document json.RawMessage `json:"document"`
		}
		json.Unmarshal(raw, &in)
		p.document = in.Document // a draft: the version it is based on stays
		reply(200, map[string]any{"revision": 1, "basedOnVersion": p.version, "document": p.document})
	case len(parts) == 2 && parts[1] == "tests" && r.Method == "GET":
		reply(200, map[string]any{"tests": json.RawMessage(orEmptyList(p.tests))})
	case len(parts) == 2 && parts[1] == "tests" && r.Method == "PUT":
		var in struct {
			Tests json.RawMessage `json:"tests"`
		}
		json.Unmarshal(raw, &in)
		p.tests = in.Tests
		reply(200, map[string]any{"tests": json.RawMessage(orEmptyList(p.tests))})
	case len(parts) == 2 && parts[1] == "publish" && r.Method == "POST":
		p.version++
		p.retired = false
		reply(200, map[string]any{"version": p.version, "bundle": fmt.Sprintf("bundle-%s-%d", parts[0], p.version)})
	case len(parts) == 2 && parts[1] == "retire" && r.Method == "POST":
		if p == nil {
			fail(404, "NOT_FOUND", "no such policy")
			return
		}
		p.retired = true
		reply(200, map[string]any{})
	default:
		fail(501, "NOT_IMPLEMENTED", r.Method+" "+r.URL.Path+": the stand-in Studio does not know this call")
	}
}

func orEmptyList(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return []byte("[]")
	}
	return raw
}

// FEAT-024: the stand-in API server counts a list once, however many pages
// it is read in. The scale test compares that count with a ceiling, and
// counting pages made it fail whenever the operator's first list came after
// the objects were created.
func TestStandInCountsAListOncePerList(t *testing.T) {
	w := startWith(t, newStudioStandIn(), studioToken, "DASTUR_OPERATOR_RESYNC=10m")
	w.api.setPageSize(2)
	for i := 0; i < 5; i++ {
		w.apply("policies", scaleName(i), window(scaleName(i), 20+i%4))
	}
	for i := 0; i < 5; i++ {
		w.eventually("the object", "policies", scaleName(i), published(1))
	}
	before := w.api.requests()
	// One list as a client reads it: five objects, two to a page.
	w.api.mu.Lock()
	token := w.api.token
	w.api.mu.Unlock()
	next, pages, items := "", 0, 0
	for {
		path := w.api.srv.URL + fmt.Sprintf(collections["Policy"], "policies") + "?limit=2"
		if next != "" {
			path += "&continue=" + next
		}
		req, _ := http.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
			Items []json.RawMessage `json:"items"`
		}
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("a page of the list: %d %v", resp.StatusCode, err)
		}
		pages++
		items += len(page.Items)
		if next = page.Metadata.Continue; next == "" {
			break
		}
	}
	after := w.api.requests()
	if items != 5 || pages != 3 {
		t.Fatalf("the list gave %d objects in %d pages, want 5 in 3", items, pages)
	}
	if got := after["list"] - before["list"]; got != 1 {
		t.Errorf("one list in %d pages was counted as %d lists", pages, got)
	}
	if got := after["listPage"] - before["listPage"]; got != pages {
		t.Errorf("%d pages were counted as %d", pages, got)
	}
}
