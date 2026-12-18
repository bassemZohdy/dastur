package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core/sign"
	"github.com/bassemZohdy/dastur/mirror"
	studio "github.com/bassemZohdy/dastur/studio-api"
	"github.com/bassemZohdy/dastur/verdict"
)

// The mirror across regions, in one process (FEAT-009.1). Real regions and
// a real load balancer are not available here, so the links between the
// parts are httptest servers that can be told to fail: a reverse proxy
// that adds latency, refuses everything (a long outage), refuses every
// second request (a flapping link) or forwards a decision batch to Studio
// and then drops the answer. A small round-robin balancer stands in for the
// load balancer in front of two mirrors of one region.
//
//	Studio -- linkA --+-- mirror A1 --+
//	                  +-- mirror A2 --+-- balancer -- Verdicts of region A
//	       |                |
//	       |                +-- linkC -- mirror C (chained) -- Verdict
//	       +-- linkB -- mirror B -- Verdicts of region B

// faultLink is a reverse proxy with faults that the test switches.
type faultLink struct {
	*httptest.Server
	target  atomic.Pointer[url.URL]
	mode    atomic.Int32 // linkUp, linkDown or linkFlap
	delay   atomic.Int64 // nanoseconds before a request is forwarded
	lose    atomic.Int64 // decision batches whose answer is still to be dropped
	flapSeq atomic.Int64 // requests for bundles and events
	flapPOS atomic.Int64 // batches of decision records, so that a retry does not meet the same phase

	seen, refused, lost atomic.Int64
}

const (
	linkUp int32 = iota
	linkDown
	linkFlap
)

func newFaultLink(t *testing.T, target string) *faultLink {
	t.Helper()
	l := &faultLink{}
	l.retarget(target)
	rp := &httputil.ReverseProxy{
		Director: func(r *http.Request) {
			u := l.target.Load()
			r.URL.Scheme, r.URL.Host, r.Host = u.Scheme, u.Host, u.Host
		},
		FlushInterval: -1, // the event stream passes at once
		ErrorHandler:  func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) },
	}
	refuse := func(w http.ResponseWriter) {
		l.refused.Add(1)
		if h, ok := w.(http.Hijacker); ok {
			if conn, _, err := h.Hijack(); err == nil {
				conn.Close() // a connection that dies, as a cut link does
				return
			}
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	l.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.seen.Add(1)
		if d := time.Duration(l.delay.Load()); d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
				return
			}
		}
		switch l.mode.Load() {
		case linkDown:
			refuse(w)
			return
		case linkFlap:
			seq := &l.flapSeq
			if r.Method == http.MethodPost {
				seq = &l.flapPOS
			}
			if seq.Add(1)%2 == 1 {
				refuse(w)
				return
			}
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/v1/decisions") {
			for {
				n := l.lose.Load()
				if n <= 0 {
					break
				}
				if l.lose.CompareAndSwap(n, n-1) {
					// Studio stores the batch; its answer never arrives.
					rp.ServeHTTP(httptest.NewRecorder(), r)
					l.lost.Add(1)
					refuse(w)
					l.refused.Add(-1)
					return
				}
			}
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(func() { l.CloseClientConnections(); l.Close() })
	return l
}

func (l *faultLink) retarget(target string) {
	u, err := url.Parse(target)
	if err != nil {
		panic(err)
	}
	l.target.Store(u)
}

// cut ends the outage with up and starts it with down; the connections that
// are open, event streams among them, die at once.
func (l *faultLink) set(mode int32) {
	l.mode.Store(mode)
	if mode != linkUp {
		l.CloseClientConnections()
	}
}

// balancer sends each request to the next backend in turn and skips one that
// refuses connections, as a balancer with a health check does. A backend
// that is down is therefore not an error for the caller; it halves the
// capacity of the region.
func newBalancer(t *testing.T, backends ...string) string {
	t.Helper()
	var next atomic.Int64
	proxies := make([]*httputil.ReverseProxy, len(backends))
	for i, b := range backends {
		u, _ := url.Parse(b)
		rp := httputil.NewSingleHostReverseProxy(u)
		rp.FlushInterval = -1
		rp.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) }
		proxies[i] = rp
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := int(next.Add(1))
		for i := range proxies {
			n := (start + i) % len(proxies)
			u, _ := url.Parse(backends[n])
			conn, err := net.DialTimeout("tcp", u.Host, time.Second)
			if err != nil {
				continue
			}
			conn.Close()
			proxies[n].ServeHTTP(w, r)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return srv.URL
}

// regions is Studio and the mirrors around it.
type regions struct {
	t         *testing.T
	public    string
	private   string
	studio    *studio.Runtime
	studioURL string
	doc       map[string]any
	releases  int
	hashes    map[string]int // the bundles Studio signed, by release

	linkA, linkB, linkC *faultLink
	a1, a2, b, c        *mirror.Runtime
	cacheA1             string
	lbURL               string // region A: a balancer in front of a1 and a2
}

func newRegions(t *testing.T) *regions {
	t.Helper()
	private, public, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	st := startStudio(t, nil, "DASTUR_STUDIO_ENVIRONMENTS=prod", "DASTUR_STUDIO_SIGNING_PRIVATE_KEY="+private, "DASTUR_STUDIO_DECISIONS_ENABLED=true",
		"DASTUR_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED=true", "DASTUR_STUDIO_DISTRIBUTION_PUSH_SSE_KEEP_ALIVE=1s")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st.Shutdown(ctx)
	})
	rg := &regions{t: t, public: public, private: private, studio: st, studioURL: "http://" + st.Addr(), hashes: map[string]int{}}
	rg.doc = example(t, "guardrail-agent-tool.yaml")
	delete(rg.doc, "version")

	rg.linkA, rg.linkB = newFaultLink(t, rg.studioURL), newFaultLink(t, rg.studioURL)
	rg.cacheA1 = t.TempDir()
	signed := "DASTUR_MIRROR_ENVIRONMENTS=prod"
	trusted := "DASTUR_MIRROR_UPSTREAM_TRUSTED_KEYS=" + public
	rg.a1 = startMirror(t, rg.linkA.URL, signed, trusted, "DASTUR_MIRROR_CACHE_DIR="+rg.cacheA1)
	rg.a2 = startMirror(t, rg.linkA.URL, signed, trusted)
	rg.b = startMirror(t, rg.linkB.URL, signed, trusted)
	// The chained mirror asks mirror A1, through a link of its own, with the
	// key of A1 and not the key of Studio.
	rg.linkC = newFaultLink(t, "http://"+rg.a1.Addr())
	rg.c = startMirror(t, rg.linkC.URL, signed, trusted, "DASTUR_MIRROR_UPSTREAM_API_KEY="+mirrorKey)
	rg.lbURL = newBalancer(t, "http://"+rg.a1.Addr(), "http://"+rg.a2.Addr())
	return rg
}

func (rg *regions) bURL() string { return "http://" + rg.b.Addr() }
func (rg *regions) cURL() string { return "http://" + rg.c.Addr() }

// release publishes the next version and returns the hash of the bundle
// Studio signs for it.
func (rg *regions) release() string {
	rg.t.Helper()
	rg.releases++
	rg.doc["description"] = fmt.Sprintf("release %d", rg.releases)
	publish(rg.t, rg.studioURL, rg.doc)
	hash, _, _ := bundleOf(rg.t, rg.studioURL, bundleKey)
	rg.hashes[hash] = rg.releases
	return hash
}

// bundleOf fetches the stable bundle: its hash, its signature and its bytes.
func bundleOf(t *testing.T, base, key string) (hash, signature string, raw []byte) {
	t.Helper()
	req, _ := http.NewRequest("GET", base+"/v1/bundles/latest?environment=prod", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("bundle from %s: %d %s", base, resp.StatusCode, raw)
	}
	return resp.Header.Get("X-Bundle-Hash"), resp.Header.Get(sign.Header), raw
}

// waitFor is eventually with room for a backoff of the decision shipper.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func upstreamOf(t *testing.T, m *mirror.Runtime) string {
	_, body := call(t, "GET", "http://"+m.Addr()+"/readyz", "", nil)
	envs, _ := body["environments"].(map[string]any)
	prod, _ := envs["prod"].(map[string]any)
	s, _ := prod["upstream"].(string)
	return s
}

// member is a Verdict of a region, with a watcher on its active bundle.
type member struct {
	id        string
	rt        *verdict.Runtime
	mgmt      string
	decideURL string
	w         *watcher
}

func (rg *regions) verdict(id, base string, env ...string) *member {
	rg.t.Helper()
	rt := startVerdict(rg.t, base+"/v1/bundles/latest", append([]string{
		"DASTUR_VERDICT_SYNC_API_KEY=" + mirrorKey, "DASTUR_VERDICT_SYNC_ENVIRONMENT=prod", "DASTUR_VERDICT_SYNC_TRUSTED_KEYS=" + rg.public,
		"DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED=false", "DASTUR_VERDICT_SYNC_REPORT_INSTANCE_ID=" + id,
		"DASTUR_VERDICT_DECISION_LOG_SHIP_ENABLED=true", "DASTUR_VERDICT_DECISION_LOG_SHIP_URL=" + base + "/v1/decisions", "DASTUR_VERDICT_DECISION_LOG_SHIP_INTERVAL=100ms",
	}, env...)...)
	m := &member{id: id, rt: rt, mgmt: "http://" + rt.Addr(verdict.InterfaceManagement), decideURL: "http://" + rt.Addr(verdict.InterfaceHTTP) + "/v1/decide"}
	m.w = watch(rg.t, m.mgmt)
	return m
}

// decide makes n decisions and returns their ids.
func (m *member) decide(t *testing.T, n int) []string {
	t.Helper()
	var ids []string
	for i := 0; i < n; i++ {
		s, out := call(t, "POST", m.decideURL, "", map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}})
		id, _ := out["decisionId"].(string)
		if s != 200 || id == "" {
			t.Fatalf("%s decides: %d %v", m.id, s, out)
		}
		ids = append(ids, id)
	}
	return ids
}

// shipped is the number of records Studio has acknowledged, by the metric of
// the Verdict.
func (m *member) shipped(t *testing.T) int {
	resp, err := http.Get(m.mgmt + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "verdict_decision_shipped_total") {
			var n float64
			fmt.Sscan(line[strings.LastIndex(line, " ")+1:], &n)
			return int(n)
		}
	}
	return 0
}

func (m *member) bundle(t *testing.T) string {
	_, body := call(t, "GET", m.mgmt+"/readyz", "", nil)
	h, _ := body["bundle"].(string)
	return h
}

// watcher samples the active bundle of a Verdict, so that the test can say
// what was active at any time and not only at the moments it looked.
type watcher struct {
	mu   sync.Mutex
	seen []string // each bundle once, in the order it became active
	seqs []float64
	bad  []string
}

func watch(t *testing.T, mgmt string) *watcher {
	w := &watcher{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		client := &http.Client{Timeout: time.Second}
		for ctx.Err() == nil {
			req, _ := http.NewRequestWithContext(ctx, "GET", mgmt+"/readyz", nil)
			if resp, err := client.Do(req); err == nil {
				var body struct {
					Bundle   string  `json:"bundle"`
					Sequence float64 `json:"sequence"`
				}
				raw, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode == 200 && json.Unmarshal(raw, &body) == nil && body.Bundle != "" {
					w.note(body.Bundle, body.Sequence)
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(15 * time.Millisecond):
			}
		}
	}()
	return w
}

func (w *watcher) note(hash string, seq float64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if n := len(w.seen); n > 0 {
		if w.seen[n-1] == hash {
			return
		}
		if seq <= w.seqs[n-1] {
			w.bad = append(w.bad, fmt.Sprintf("bundle %s with sequence %v became active after sequence %v", hash, seq, w.seqs[n-1]))
		}
	}
	w.seen, w.seqs = append(w.seen, hash), append(w.seqs, seq)
}

func (w *watcher) activations() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.seen)
}

// check says what went wrong over the whole run: a bundle Studio never
// signed, or a bundle that was not newer than the one before.
func (w *watcher) check(t *testing.T, id string, signed map[string]int) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, p := range w.bad {
		t.Errorf("%s: %s", id, p)
	}
	for _, h := range w.seen {
		if _, ok := signed[h]; !ok {
			t.Errorf("%s: the bundle %s was active and Studio never signed it", id, h)
		}
	}
}

// onBundle waits until every member has the bundle active.
func onBundle(t *testing.T, what, hash string, members ...*member) {
	t.Helper()
	waitFor(t, what, func() bool {
		for _, m := range members {
			if m.bundle(t) != hash {
				return false
			}
		}
		return true
	})
}

// stored lists the ids of the decision records in Studio, with their count.
func storedDecisions(t *testing.T, studioURL string) map[string]int {
	t.Helper()
	_, m := call(t, "GET", studioURL+"/v1/decisions?policy=agent-tool-guardrail", token, nil)
	list, _ := m["decisions"].([]any)
	got := map[string]int{}
	for _, d := range list {
		got[d.(map[string]any)["id"].(string)]++
	}
	if len(list) >= 100 {
		t.Fatalf("the list of Studio holds 100 records at most; the test makes too many")
	}
	return got
}

// arriveOnce waits until every id is in the store of Studio, and checks that
// each is there once and that nothing else is.
func arriveOnce(t *testing.T, studioURL string, ids []string) {
	t.Helper()
	var got map[string]int
	waitFor(t, fmt.Sprintf("%d decision records in Studio", len(ids)), func() bool {
		got = storedDecisions(t, studioURL)
		for _, id := range ids {
			if got[id] == 0 {
				return false
			}
		}
		return true
	})
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for id, n := range got {
		if n != 1 || !want[id] {
			t.Errorf("record %s is in Studio %d times, and it was sent: %v", id, n, want[id])
		}
	}
	if len(got) != len(ids) {
		t.Errorf("Studio holds %d records, %d were made", len(got), len(ids))
	}
}

// fleetShows waits until the fleet view of Studio lists each member with
// the bundle.
func fleetShows(t *testing.T, studioURL, hash string, members ...*member) {
	t.Helper()
	waitFor(t, "the fleet view to show "+hash, func() bool {
		_, m := call(t, "GET", studioURL+"/v1/runtimes", token, nil)
		found := map[string]string{}
		list, _ := m["runtimes"].([]any)
		for _, r := range list {
			rt := r.(map[string]any)
			found[fmt.Sprint(rt["id"])] = fmt.Sprint(rt["bundle"])
		}
		for _, mem := range members {
			if found[mem.id] != hash {
				return false
			}
		}
		return true
	})
}

// sameBundle: the mirror hands on what Studio signed, byte for byte, with
// the signature of Studio.
func sameBundle(t *testing.T, what, base string, hash string, rg *regions) {
	t.Helper()
	h, sig, raw := bundleOf(t, base, mirrorKey)
	_, wantSig, wantRaw := bundleOf(t, rg.studioURL, bundleKey)
	if h != hash || sig != wantSig || !bytes.Equal(raw, wantRaw) {
		t.Errorf("%s: hash %s (want %s), signature equal %v, bytes equal %v", what, h, hash, sig == wantSig, bytes.Equal(raw, wantRaw))
	}
	verifier, _ := sign.ParseTrustedKeys(rg.public)
	if err := verifier.Verify(raw, sig); err != nil {
		t.Errorf("%s: the signature does not verify with the public key of Studio: %v", what, err)
	}
}

// A long outage of the link between Studio and the mirrors of two regions.
// Region A has two mirrors behind a balancer, one of them down; region B
// has one; a third mirror asks mirror A1.
func TestMirrorRegionsLongOutage(t *testing.T) {
	rg := newRegions(t)
	rg.a2.Shutdown(context.Background()) // the balancer still sends it every second request

	h1 := rg.release()
	a1 := rg.verdict("region-a-1", rg.lbURL)
	a2 := rg.verdict("region-a-2", rg.lbURL)
	b1 := rg.verdict("region-b-1", rg.bURL())
	// This one does not poll: the mirror's stream tells it.
	b2 := rg.verdict("region-b-2", rg.bURL(), "DASTUR_VERDICT_SYNC_INTERVAL=1h", "DASTUR_VERDICT_SYNC_PUSH_ENABLED=true", "DASTUR_VERDICT_SYNC_PUSH_URL="+rg.bURL()+"/v1/bundles/events")
	c1 := rg.verdict("region-c-1", rg.cURL())
	all := []*member{a1, a2, b1, b2, c1}
	onBundle(t, "every Verdict on release 1", h1, all...)

	// The chained mirror serves the bundle Studio signed, and so do the others.
	sameBundle(t, "chained mirror", rg.cURL(), h1, rg)
	sameBundle(t, "mirror B", rg.bURL(), h1, rg)
	sameBundle(t, "mirror A1", "http://"+rg.a1.Addr(), h1, rg)

	var ids []string
	for _, m := range all {
		ids = append(ids, m.decide(t, 2)...)
	}
	arriveOnce(t, rg.studioURL, ids)
	fleetShows(t, rg.studioURL, h1, all...)

	// The link is cut for good, region A and region B.
	rg.linkA.set(linkDown)
	rg.linkB.set(linkDown)
	waitFor(t, "the mirrors to see that Studio is away", func() bool {
		return upstreamOf(t, rg.a1) == "unreachable" && upstreamOf(t, rg.b) == "unreachable"
	})
	refusedA, refusedB := rg.linkA.refused.Load(), rg.linkB.refused.Load()
	h2, h3 := rg.release(), rg.release() // Studio moves on; the regions do not hear of it
	var queued []string
	for _, m := range all {
		queued = append(queued, m.decide(t, 3)...)
	}
	// Many poll intervals of the mirrors and the Verdicts (100 ms each).
	waitFor(t, "many polls against a cut link", func() bool {
		return rg.linkA.refused.Load() >= refusedA+25 && rg.linkB.refused.Load() >= refusedB+25
	})
	for _, m := range all {
		if got := m.bundle(t); got != h1 {
			t.Errorf("%s must keep answering from release 1 while Studio is away, has %s", m.id, got)
		}
	}
	frozen := map[string]int{}
	for _, m := range all {
		frozen[m.id] = m.w.activations()
	}
	// Nothing of what was decided has arrived.
	if got := storedDecisions(t, rg.studioURL); len(got) != len(ids) {
		t.Errorf("Studio has %d records during the outage, %d were sent before it", len(got), len(ids))
	}
	// The decisions of the Verdicts go on.
	for _, m := range all {
		if s, out := call(t, "POST", m.decideURL, "", map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}}); s != 200 {
			t.Errorf("%s stops deciding while Studio is away: %d %v", m.id, s, out)
		} else {
			queued = append(queued, out["decisionId"].(string))
		}
	}
	// A Verdict that starts during the outage gets the stable bundle the
	// mirror has: release 1, marked as stale.
	late := rg.verdict("region-b-late", rg.bURL())
	onBundle(t, "a Verdict started during the outage", h1, late)
	req, _ := http.NewRequest("GET", rg.bURL()+"/v1/bundles/latest?environment=prod", nil)
	req.Header.Set("Authorization", "Bearer "+mirrorKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get(mirror.HeaderStale) != "stale" || resp.Header.Get("X-Bundle-Hash") != h1 {
		t.Errorf("a mirror without Studio serves its bundle marked stale: %d %v", resp.StatusCode, resp.Header)
	}
	queued = append(queued, late.decide(t, 2)...)

	// The link comes back.
	rg.linkA.set(linkUp)
	rg.linkB.set(linkUp)
	onBundle(t, "every Verdict on the newest release", h3, append(all, late)...)
	sameBundle(t, "chained mirror after the outage", rg.cURL(), h3, rg)
	sameBundle(t, "mirror B after the outage", rg.bURL(), h3, rg)
	waitFor(t, "the mirrors to reach Studio", func() bool {
		return upstreamOf(t, rg.a1) == "reachable" && upstreamOf(t, rg.b) == "reachable" && upstreamOf(t, rg.c) == "reachable"
	})

	// What waited in the Verdicts reaches Studio, once.
	arriveOnce(t, rg.studioURL, append(append([]string{}, ids...), queued...))
	fleetShows(t, rg.studioURL, h3, append(all, late)...)

	// Over the whole run, only bundles Studio signed were active, each newer
	// than the one before, and none changed during the outage.
	// The watchers sample on their own clock, so one may not have seen yet the
	// bundle the direct calls above already found.
	for _, m := range all {
		waitFor(t, m.id+" to be seen on a newer bundle after the outage", func() bool {
			return m.w.activations() > frozen[m.id]
		})
	}
	for _, m := range append(all, late) {
		m.w.check(t, m.id, rg.hashes)
	}
	if len(rg.hashes) != 3 || rg.hashes[h2] != 2 {
		t.Fatalf("test setup: %v", rg.hashes)
	}
}

// Slow links, a link that flaps, and an answer that is lost on its way
// back. The decision records of a Verdict are sent again, and Studio takes
// each once (ADR-026).
func TestMirrorRegionsLatencyAndFlapping(t *testing.T) {
	rg := newRegions(t)
	h1 := rg.release()
	a := rg.verdict("region-a-1", "http://"+rg.a1.Addr())
	b := rg.verdict("region-b-1", rg.bURL())
	all := []*member{a, b}
	onBundle(t, "release 1 everywhere", h1, all...)

	// A slow link is not an outage: the mirror waits (its timeout is 1 s).
	rg.linkA.delay.Store(int64(300 * time.Millisecond))
	rg.linkB.delay.Store(int64(300 * time.Millisecond))
	h2 := rg.release()
	onBundle(t, "release 2 over slow links", h2, all...)
	if s := upstreamOf(t, rg.a1); s != "reachable" {
		t.Errorf("a link at 300 ms is not an outage for a mirror with a 1 s timeout: %s", s)
	}

	// A link slower than the mirror's timeout is one.
	rg.linkA.delay.Store(int64(3 * time.Second))
	rg.linkB.delay.Store(int64(3 * time.Second))
	waitFor(t, "the mirrors to give up on the slow link", func() bool {
		return upstreamOf(t, rg.a1) == "unreachable" && upstreamOf(t, rg.b) == "unreachable"
	})
	seenA, seenB := rg.linkA.seen.Load(), rg.linkB.seen.Load()
	h3 := rg.release()
	waitFor(t, "polls that time out", func() bool { return rg.linkA.seen.Load() >= seenA+5 && rg.linkB.seen.Load() >= seenB+5 })
	for _, m := range all {
		if got := m.bundle(t); got != h2 {
			t.Errorf("%s keeps release 2 behind a link that is too slow, has %s", m.id, got)
		}
	}

	// The link flaps: every second request is refused, and so is every
	// second batch of decision records.
	rg.linkA.delay.Store(0)
	rg.linkB.delay.Store(0)
	rg.linkA.set(linkFlap)
	rg.linkB.set(linkFlap)
	onBundle(t, "release 3 over a flapping link", h3, all...)
	h4 := rg.release()
	onBundle(t, "release 4 over a flapping link", h4, all...)
	var ids []string
	for _, m := range all {
		ids = append(ids, m.decide(t, 4)...)
	}
	arriveOnce(t, rg.studioURL, ids)
	rg.linkA.set(linkUp)
	rg.linkB.set(linkUp)
	fleetShows(t, rg.studioURL, h4, all...)

	// Studio stores a batch and its answer is lost on the way back, twice.
	// The Verdict sends the batch again, and Studio takes each record once.
	rg.linkA.lose.Store(2)
	ids = append(ids, a.decide(t, 3)...)
	arriveOnce(t, rg.studioURL, ids)
	// Studio had the records at the first attempt. Wait until the Verdict
	// has been told that they arrived, which takes the sends again.
	waitFor(t, "the Verdict to send the lost batches again until Studio answers", func() bool {
		return rg.linkA.lost.Load() == 2 && a.shipped(t) >= 7
	})
	arriveOnce(t, rg.studioURL, ids)
	for _, m := range all {
		m.w.check(t, m.id, rg.hashes)
	}
}

// The mirror in the middle of a chain loses its upstream, another mirror.
// The chained mirror and its Verdict wait, mirror A1 and its Verdict do not.
func TestMirrorChainedLinkCut(t *testing.T) {
	rg := newRegions(t)
	h1 := rg.release()
	a := rg.verdict("region-a-1", "http://"+rg.a1.Addr())
	c := rg.verdict("region-c-1", rg.cURL())
	onBundle(t, "release 1", h1, a, c)
	sameBundle(t, "chained mirror", rg.cURL(), h1, rg)
	ids := c.decide(t, 2)
	arriveOnce(t, rg.studioURL, ids) // through two mirrors

	rg.linkC.set(linkDown)
	waitFor(t, "the chained mirror to see its upstream go", func() bool { return upstreamOf(t, rg.c) == "unreachable" })
	refused := rg.linkC.refused.Load()
	h2 := rg.release()
	onBundle(t, "mirror A1 and its Verdict on release 2", h2, a)
	queued := c.decide(t, 3)
	waitFor(t, "many polls against the cut link", func() bool { return rg.linkC.refused.Load() >= refused+30 })
	if got := c.bundle(t); got != h1 {
		t.Errorf("the Verdict behind the chained mirror keeps release 1, has %s", got)
	}
	if got := storedDecisions(t, rg.studioURL); len(got) != len(ids) {
		t.Errorf("records of the chained region arrive during the outage: %d", len(got))
	}
	rg.linkC.set(linkUp)
	onBundle(t, "release 2 behind the chain", h2, c)
	sameBundle(t, "chained mirror after the cut", rg.cURL(), h2, rg)
	arriveOnce(t, rg.studioURL, append(ids, queued...))
	fleetShows(t, rg.studioURL, h2, a, c)
	a.w.check(t, a.id, rg.hashes)
	c.w.check(t, c.id, rg.hashes)
}

// What the path can do to a bundle is limited by the signature. A link that
// leads to another Studio, one that signs nothing, changes what the mirrors
// receive; the Verdicts keep what they have, and a mirror that checks keeps
// nothing it is given.
func TestMirrorRegionsRogueUpstream(t *testing.T) {
	rg := newRegions(t)
	h1 := rg.release()
	b := rg.verdict("region-b-1", rg.bURL())
	careless := startMirror(t, rg.linkA.URL, "DASTUR_MIRROR_ENVIRONMENTS=prod") // checks nothing
	viaCareless := rg.verdict("region-a-1", "http://"+careless.Addr())
	onBundle(t, "release 1", h1, b, viaCareless)

	rogue := startStudio(t, nil, "DASTUR_STUDIO_ENVIRONMENTS=prod") // no signing key
	t.Cleanup(func() { rogue.Shutdown(context.Background()) })
	for i := 0; i < 3; i++ {
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		doc["description"] = fmt.Sprintf("rogue %d", i)
		publish(t, "http://"+rogue.Addr(), doc)
	}
	rg.linkA.retarget("http://" + rogue.Addr())
	rg.linkB.retarget("http://" + rogue.Addr())
	seenA, seenB := rg.linkA.seen.Load(), rg.linkB.seen.Load()
	waitFor(t, "many polls of the rogue Studio", func() bool { return rg.linkA.seen.Load() >= seenA+20 && rg.linkB.seen.Load() >= seenB+20 })

	// The mirror that checks has kept release 1; the Verdicts have not moved.
	if _, body := call(t, "GET", rg.bURL()+"/readyz", "", nil); fmt.Sprint(body["environments"]) == "" || !strings.Contains(fmt.Sprint(body["environments"]), h1) {
		t.Errorf("the mirror that checks still has release 1: %v", body)
	}
	for _, m := range []*member{b, viaCareless} {
		if got := m.bundle(t); got != h1 {
			t.Errorf("%s keeps release 1: %s", m.id, got)
		}
		m.w.check(t, m.id, rg.hashes)
		if m.w.activations() != 1 {
			t.Errorf("%s: a bundle that Studio did not sign became active", m.id)
		}
	}
}

// A mirror holds no signing key: it has no option for one, what it serves
// is what Studio signed, and the key of Studio is nowhere in what it keeps
// or says.
func TestMirrorHoldsNoSigningKey(t *testing.T) {
	rg := newRegions(t)
	h1 := rg.release()
	onBundle(t, "release 1", h1, rg.verdict("region-a-1", "http://"+rg.a1.Addr()))

	for _, name := range []string{"DASTUR_MIRROR_SIGNING_PRIVATE_KEY", "DASTUR_MIRROR_SIGNING_KEY", "DASTUR_MIRROR_SIGN_PRIVATE_KEY"} {
		if _, err := config.Load(config.Mirror, config.Source{Env: []string{"DASTUR_MIRROR_UPSTREAM_URL=http://studio:8081", "DASTUR_MIRROR_INTERFACES_API_KEY=" + mirrorKey, name + "=" + rg.private}}); err == nil {
			t.Errorf("a mirror accepts %s", name)
		}
	}
	// A mirror hands on the signature of Studio. One that signed for itself
	// would not be able to produce this one.
	for name, m := range map[string]*mirror.Runtime{"A1": rg.a1, "B": rg.b, "C": rg.c} {
		waitFor(t, "mirror "+name+" to have release 1", func() bool {
			s, _ := call(t, "GET", "http://"+m.Addr()+"/readyz", "", nil)
			return s == 200
		})
		sameBundle(t, "mirror "+name, "http://"+m.Addr(), h1, rg)
		for _, path := range []string{"/readyz", "/healthz", "/v1/bundles/latest?environment=prod"} {
			req, _ := http.NewRequest("GET", "http://"+m.Addr()+path, nil)
			req.Header.Set("Authorization", "Bearer "+mirrorKey)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if strings.Contains(string(body), rg.private) || strings.Contains(fmt.Sprint(resp.Header), rg.private) {
				t.Errorf("mirror %s %s shows the signing key", name, path)
			}
		}
	}
	// And on disk.
	files := 0
	filepath.Walk(rg.cacheA1, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			files++
			if raw, _ := os.ReadFile(path); bytes.Contains(raw, []byte(rg.private)) {
				t.Errorf("%s holds the signing key", path)
			}
		}
		return nil
	})
	if files == 0 {
		t.Errorf("the cache of mirror A1 is empty; the check proves nothing")
	}
}
