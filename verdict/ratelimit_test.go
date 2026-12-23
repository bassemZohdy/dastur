package verdict

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core/authn/authntest"
	"github.com/bassemZohdy/dastur/core/conformance"
	"github.com/bassemZohdy/dastur/spec"
	pb "github.com/bassemZohdy/dastur/spec/decisionpb"
)

// fakeClock is a clock the tests move by hand, so that no test sleeps.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// limitedEnv sets the rate limit of the HTTP and gRPC listeners in the environment.
func limitedEnv(perSecond, burst string) []string {
	return []string{
		"DASTUR_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest",
		"DASTUR_VERDICT_LIMITS_RATE_REQUESTS_PER_SECOND=" + perSecond,
		"DASTUR_VERDICT_LIMITS_RATE_BURST=" + burst,
	}
}

// batchOn switches the batch endpoints of the listeners on; they are off by default.
var batchOn = []string{"DASTUR_VERDICT_INTERFACES_HTTP_ENDPOINTS_BATCH=true", "DASTUR_VERDICT_INTERFACES_GRPC_ENDPOINTS_BATCH=true"}

// ruleBundle makes the example policy the one a limited test decides with.
func ruleBundle(t *testing.T, src *MemorySource, rt *Runtime) {
	t.Helper()
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	rt.SyncOnce(context.Background())
}

const limitedRequestPolicy = "agent-tool-guardrail"

func decideBody() map[string]any {
	return map[string]any{"policy": limitedRequestPolicy, "input": map[string]any{"tool": "search"}}
}

// --- the bucket -------------------------------------------------------

var bucketKeyA = bucketKey{listener: InterfaceHTTP, caller: "jwt:a"}

func TestBucketBurstThenRefusal(t *testing.T) {
	l := newLimiter()
	rl := &rateLimit{perSecond: 2, burst: 3}
	now := newFakeClock().Now()
	for i := 0; i < 3; i++ {
		if _, refused, _ := l.take(rl, bucketKeyA, now); refused {
			t.Fatalf("take %d is inside the burst", i+1)
		}
	}
	retry, refused, _ := l.take(rl, bucketKeyA, now)
	if !refused {
		t.Fatal("the fourth take is over the burst")
	}
	if retry != 1 {
		t.Fatalf("the wait for one whole token at 2 per second is 1 s, got %d", retry)
	}
}

func TestBucketRefillsOverTime(t *testing.T) {
	l := newLimiter()
	rl := &rateLimit{perSecond: 2, burst: 3}
	clock := newFakeClock()
	for i := 0; i < 3; i++ {
		l.take(rl, bucketKeyA, clock.Now())
	}
	clock.Advance(500 * time.Millisecond) // one token
	if retry, refused, _ := l.take(rl, bucketKeyA, clock.Now()); refused {
		t.Fatalf("one token is back after half a second: retry %d", retry)
	}
	if retry, refused, _ := l.take(rl, bucketKeyA, clock.Now()); !refused || retry != 1 {
		t.Fatalf("the bucket is empty again: refused %v, retry %d", refused, retry)
	}
	clock.Advance(time.Hour)
	for i := 0; i < 3; i++ {
		if _, refused, _ := l.take(rl, bucketKeyA, clock.Now()); refused {
			t.Fatalf("a long pause refills to the burst and no further: take %d refused", i+1)
		}
	}
	if _, refused, _ := l.take(rl, bucketKeyA, clock.Now()); !refused {
		t.Fatal("the refill is capped at the burst")
	}
}

func TestBucketWaitIsRoundedUpAndAtLeastOne(t *testing.T) {
	l := newLimiter()
	now := newFakeClock().Now()
	// Four tokens at four per second: one whole token is a quarter of a second.
	rl := &rateLimit{perSecond: 4, burst: 4}
	for i := 0; i < 4; i++ {
		l.take(rl, bucketKeyA, now)
	}
	if retry, refused, _ := l.take(rl, bucketKeyA, now); !refused || retry != 1 {
		t.Fatalf("a quarter second rounds up to 1 s: refused %v, retry %d", refused, retry)
	}
	// One token at one per second, with a debt of two: three seconds.
	slow := &rateLimit{perSecond: 1, burst: 1}
	l.charge(slow, bucketKey{listener: InterfaceHTTP, caller: "jwt:b"}, 3, now)
	if retry, refused, _ := l.take(slow, bucketKey{listener: InterfaceHTTP, caller: "jwt:b"}, now); !refused || retry != 3 {
		t.Fatalf("a debt of two and one token at one per second is 3 s: refused %v, retry %d", refused, retry)
	}
}

func TestBatchDebtIsPaidBackBeforeTheNextCall(t *testing.T) {
	l := newLimiter()
	rl := &rateLimit{perSecond: 10, burst: 5}
	clock := newFakeClock()
	// A batch of twenty: one token for the call, nineteen owed.
	if _, refused, _ := l.take(rl, bucketKeyA, clock.Now()); refused {
		t.Fatal("the first call of a batch is accepted")
	}
	l.charge(rl, bucketKeyA, 19, clock.Now())
	if retry, refused, _ := l.take(rl, bucketKeyA, clock.Now()); !refused || retry != 2 {
		t.Fatalf("the debt is 15 at 10 per second: refused %v, retry %d, want 2", refused, retry)
	}
	clock.Advance(time.Second)
	if retry, refused, _ := l.take(rl, bucketKeyA, clock.Now()); !refused || retry != 1 {
		t.Fatalf("after a second the debt is 5: refused %v, retry %d, want 1", refused, retry)
	}
	clock.Advance(time.Second)
	if _, refused, _ := l.take(rl, bucketKeyA, clock.Now()); refused {
		t.Fatal("after two seconds the debt is paid back and the call is accepted")
	}
}

func TestBatchLargerThanTheBurstIsNeverRefusedForGood(t *testing.T) {
	l := newLimiter()
	rl := &rateLimit{perSecond: 1, burst: 2}
	clock := newFakeClock()
	l.take(rl, bucketKeyA, clock.Now())
	l.charge(rl, bucketKeyA, 4, clock.Now())
	if _, refused, _ := l.take(rl, bucketKeyA, clock.Now()); !refused {
		t.Fatal("the debt is still owed at once")
	}
	clock.Advance(4 * time.Second)
	if _, refused, _ := l.take(rl, bucketKeyA, clock.Now()); refused {
		t.Fatal("the debt is paid after the wait and the rate over time holds")
	}
}

func TestBurstZeroIsTheRate(t *testing.T) {
	cfg, err := config.Load(config.Verdict, config.Source{Env: limitedEnv("3", "0")})
	if err != nil {
		t.Fatal(err)
	}
	if rl := rateFromConfig(cfg); rl == nil || *rl != (rateLimit{perSecond: 3, burst: 3}) {
		t.Fatalf("burst 0 means the rate: %+v", rl)
	}
	cfg, err = config.Load(config.Verdict, config.Source{Env: limitedEnv("3", "7")})
	if err != nil {
		t.Fatal(err)
	}
	if rl := rateFromConfig(cfg); rl == nil || *rl != (rateLimit{perSecond: 3, burst: 7}) {
		t.Fatalf("an explicit burst is used: %+v", rl)
	}
	cfg, err = config.Load(config.Verdict, config.Source{Env: limitedEnv("0", "7")})
	if err != nil {
		t.Fatal(err)
	}
	if rateFromConfig(cfg) != nil {
		t.Fatal("a burst without a rate switches nothing on")
	}
}

func TestFullBucketsAreRemoved(t *testing.T) {
	l := newLimiter()
	rl := &rateLimit{perSecond: 1, burst: 1}
	clock := newFakeClock()
	l.take(rl, bucketKeyA, clock.Now())
	clock.Advance(61 * time.Second) // full again: the same as no bucket
	other := bucketKey{listener: InterfaceHTTP, caller: "jwt:b"}
	l.take(rl, other, clock.Now())
	if _, has := l.buckets[bucketKeyA]; has {
		t.Fatal("a bucket that is full again is removed, so the map does not grow with every caller")
	}
	if _, has := l.buckets[other]; !has {
		t.Fatal("the caller that asks is kept")
	}
}

func TestClockGoingBackwardsDoesNotBreakTheBucket(t *testing.T) {
	l := newLimiter()
	rl := &rateLimit{perSecond: 1, burst: 1}
	clock := newFakeClock()
	l.take(rl, bucketKeyA, clock.Now())
	clock.Advance(-10 * time.Second)
	if retry, refused, _ := l.take(rl, bucketKeyA, clock.Now()); !refused || retry < 1 {
		t.Fatalf("a clock behind the last call gives no token: refused %v, retry %d", refused, retry)
	}
	clock.Advance(11 * time.Second) // one second after the last call
	if _, refused, _ := l.take(rl, bucketKeyA, clock.Now()); refused {
		t.Fatal("a second after the last call a token is back")
	}
}

func TestChangedSettingsCutTheBuckets(t *testing.T) {
	l := newLimiter()
	now := newFakeClock().Now()
	l.set(&rateLimit{perSecond: 5, burst: 5})
	l.take(&rateLimit{perSecond: 5, burst: 5}, bucketKeyA, now)
	l.set(&rateLimit{perSecond: 1, burst: 2})
	rl := &rateLimit{perSecond: 1, burst: 2}
	accepted := 0
	for i := 0; i < 3; i++ {
		if _, refused, _ := l.take(rl, bucketKeyA, now); !refused {
			accepted++
		}
	}
	if accepted != 2 {
		t.Fatalf("a lower burst cuts the bucket to 2: %d accepted", accepted)
	}
	l.set(nil)
	if len(l.buckets) != 0 || l.limit.Load() != nil {
		t.Fatal("turned off, the limit keeps no bucket and answers nothing")
	}
}

func TestWarningIsOncePerMinute(t *testing.T) {
	l := newLimiter()
	rl := &rateLimit{perSecond: 1, burst: 1}
	clock := newFakeClock()
	l.charge(rl, bucketKeyA, 100, clock.Now()) // a debt of 99: refused for a long time
	var warnings []bool
	for _, pause := range []time.Duration{0, 30 * time.Second, 31 * time.Second} {
		clock.Advance(pause)
		_, refused, warn := l.take(rl, bucketKeyA, clock.Now())
		if !refused {
			t.Fatal("the debt keeps the caller refused")
		}
		warnings = append(warnings, warn)
	}
	if !warnings[0] || warnings[1] || !warnings[2] {
		t.Fatalf("the caller is named at once and then at most once a minute: %v", warnings)
	}
}

// --- the runtime ------------------------------------------------------

func TestOffByDefaultAnswersEverything(t *testing.T) {
	rt, src, _ := start(t)
	ruleBundle(t, src, rt)
	base := "http://" + rt.Addr(InterfaceHTTP)
	for i := 0; i < 30; i++ {
		if status, body, _ := httpDo(t, "POST", base+"/v1/decide", "", decideBody()); status != 200 {
			t.Fatalf("request %d with no limit: %d %v", i+1, status, body)
		}
	}
}

func TestHTTPLimitAnswersRateLimited(t *testing.T) {
	clock := newFakeClock()
	rt, src, sink := startWith(t, clock.Now, append(limitedEnv("1", "2"),
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+testKey)...)
	ruleBundle(t, src, rt)
	base := "http://" + rt.Addr(InterfaceHTTP)
	for i := 0; i < 2; i++ {
		if status, body, _ := httpDo(t, "POST", base+"/v1/decide", testKey, decideBody()); status != 200 {
			t.Fatalf("inside the burst: %d %v", status, body)
		}
	}
	status, body, hdr := httpDo(t, "POST", base+"/v1/decide", testKey, decideBody())
	if status != 429 || errCode(body) != "RATE_LIMITED" {
		t.Fatalf("over the limit: want 429 RATE_LIMITED, got %d %v", status, body)
	}
	if hdr.Get("Retry-After") != "1" {
		t.Errorf("Retry-After: %q, want 1", hdr.Get("Retry-After"))
	}
	e := body["error"].(map[string]any)
	if details, _ := e["details"].(map[string]any); details["retryAfterSeconds"] != float64(1) {
		t.Errorf("details: %v, want retryAfterSeconds 1", e["details"])
	}
	errSchema, _ := spec.Schema(spec.ErrorSchema)
	if err := errSchema.Validate(body); err != nil {
		t.Errorf("the error body violates spec/error.schema.json: %v", err)
	}
	if recs := waitRecords(sink, 2); len(recs) != 2 {
		t.Fatalf("two decisions were logged: %d", len(recs))
	}
	if n := len(sink.Records()); n != 2 {
		t.Errorf("a refused request leaves no decision record: %d records", n)
	}
	if _, m := mgmtRaw(t, rt, "/metrics"); !strings.Contains(m, `verdict_request_errors_total{interface="http",code="RATE_LIMITED"} 1`) {
		t.Errorf("the refusal is counted: %s", m)
	}
	if code, _ := mgmtRaw(t, rt, "/healthz"); code != 200 {
		t.Errorf("health is not limited: %d", code)
	}
	clock.Advance(time.Second)
	if status, body, _ := httpDo(t, "POST", base+"/v1/decide", testKey, decideBody()); status != 200 {
		t.Errorf("a second later a token is back: %d %v", status, body)
	}
}

func TestRefusedRequestsAreNotCounted(t *testing.T) {
	rt, src, _ := startWith(t, newFakeClock().Now, append(limitedEnv("1", "2"),
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+testKey)...)
	ruleBundle(t, src, rt)
	base := "http://" + rt.Addr(InterfaceHTTP)
	for i := 0; i < 5; i++ {
		httpDo(t, "POST", base+"/v1/decide", "wrong-key-wrong-key-wrong", decideBody()) // 401
		httpDo(t, "GET", base+"/v1/decide", testKey, nil)                               // 405
		httpDo(t, "POST", base+"/v2/decide", testKey, decideBody())                     // 404
	}
	for i := 0; i < 2; i++ {
		if status, body, _ := httpDo(t, "POST", base+"/v1/decide", testKey, decideBody()); status != 200 {
			t.Fatalf("the allowance is intact after refusals that were not counted: %d %v", status, body)
		}
	}
}

func TestJWTSubjectsHaveTheirOwnLimit(t *testing.T) {
	iss := authntest.New("verdict-test")
	defer iss.Close()
	rt, src, _ := startWith(t, newFakeClock().Now, append(limitedEnv("1", "1"),
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=jwt", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_ISSUER="+iss.URL,
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_AUDIENCE=verdict-test")...)
	ruleBundle(t, src, rt)
	base := "http://" + rt.Addr(InterfaceHTTP)
	a, b := iss.Token("svc-a", nil), iss.Token("svc-b", nil)
	if status, _, _ := httpDo(t, "POST", base+"/v1/decide", a, decideBody()); status != 200 {
		t.Fatalf("subject a, first: %d", status)
	}
	if status, body, _ := httpDo(t, "POST", base+"/v1/decide", a, decideBody()); status != 429 || errCode(body) != "RATE_LIMITED" {
		t.Fatalf("subject a, second: %d %v", status, body)
	}
	if status, body, _ := httpDo(t, "POST", base+"/v1/decide", b, decideBody()); status != 200 {
		t.Fatalf("subject b is not affected by a: %d %v", status, body)
	}
}

func TestHTTPAndGRPCCountApart(t *testing.T) {
	rt, src, _ := startWith(t, newFakeClock().Now, append(limitedEnv("1", "1"),
		"DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true",
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+testKey,
		"DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_API_KEY="+testKey)...)
	ruleBundle(t, src, rt)
	base := "http://" + rt.Addr(InterfaceHTTP)
	if status, _, _ := httpDo(t, "POST", base+"/v1/decide", testKey, decideBody()); status != 200 {
		t.Fatalf("HTTP first: %d", status)
	}
	if status, _, _ := httpDo(t, "POST", base+"/v1/decide", testKey, decideBody()); status != 429 {
		t.Fatalf("HTTP second: %d", status)
	}
	g := &grpcTarget{httpTarget: httpTarget{t: t, rt: rt, src: src, key: testKey}, client: dial(t, rt)}
	if _, code, err := g.Decide(decideBody()); code != "" || err != nil {
		t.Fatalf("gRPC has its own allowance: %q %v", code, err)
	}
}

func TestGRPCLimitCarriesRetryInfo(t *testing.T) {
	rt, src, _ := startWith(t, newFakeClock().Now, append(limitedEnv("1", "1"),
		"DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true",
		"DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_API_KEY="+testKey)...)
	ruleBundle(t, src, rt)
	h := &httpTarget{t: t, rt: rt, src: src, key: testKey}
	client := dial(t, rt)
	g := &grpcTarget{httpTarget: *h, client: client}
	req, _ := typed(decideBody())
	if _, err := client.Decide(g.ctx(), req); err != nil {
		t.Fatalf("the first call: %v", err)
	}
	_, err := client.Decide(g.ctx(), req)
	st, _ := status.FromError(err)
	if st.Code() != codes.ResourceExhausted || ErrorCode(err) != "RATE_LIMITED" {
		t.Fatalf("want RESOURCE_EXHAUSTED RATE_LIMITED, got %v (%q)", err, ErrorCode(err))
	}
	var delay time.Duration
	for _, d := range st.Details() {
		if ri, ok := d.(*errdetails.RetryInfo); ok {
			delay = ri.GetRetryDelay().AsDuration()
		}
	}
	if delay != time.Second {
		t.Errorf("RetryInfo delay: %v, want 1s", delay)
	}
}

func TestBatchCostOverHTTP(t *testing.T) {
	rt, src, _ := startWith(t, newFakeClock().Now, append(append(limitedEnv("1", "5"), batchOn...),
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+testKey)...)
	ruleBundle(t, src, rt)
	base := "http://" + rt.Addr(InterfaceHTTP)
	batch := map[string]any{"requests": []any{decideBody(), decideBody(), decideBody()}}
	if status, body, _ := httpDo(t, "POST", base+"/v1/decide/batch", testKey, batch); status != 200 {
		t.Fatalf("a batch of three inside the burst: %d %v", status, body)
	}
	for i := 0; i < 2; i++ {
		if status, body, _ := httpDo(t, "POST", base+"/v1/decide", testKey, decideBody()); status != 200 {
			t.Fatalf("the batch cost three, so two calls are left: call %d %d %v", i+1, status, body)
		}
	}
	if status, _, _ := httpDo(t, "POST", base+"/v1/decide", testKey, decideBody()); status != 429 {
		t.Fatalf("the allowance is used up: %d", status)
	}
}

func TestBatchLargerThanBurstIsAnsweredThenWaits(t *testing.T) {
	clock := newFakeClock()
	rt, src, _ := startWith(t, clock.Now, append(append(limitedEnv("1", "2"), batchOn...),
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+testKey)...)
	ruleBundle(t, src, rt)
	base := "http://" + rt.Addr(InterfaceHTTP)
	items := make([]any, 5)
	for i := range items {
		items[i] = decideBody()
	}
	if status, body, _ := httpDo(t, "POST", base+"/v1/decide/batch", testKey, map[string]any{"requests": items}); status != 200 {
		t.Fatalf("a batch larger than the burst is answered: %d %v", status, body)
	}
	status, body, _ := httpDo(t, "POST", base+"/v1/decide", testKey, decideBody())
	if status != 429 || body["error"].(map[string]any)["details"].(map[string]any)["retryAfterSeconds"] != float64(4) {
		t.Fatalf("the debt of four is paid back in four seconds: %d %v", status, body)
	}
	clock.Advance(4 * time.Second)
	if status, body, _ := httpDo(t, "POST", base+"/v1/decide", testKey, decideBody()); status != 200 {
		t.Fatalf("after the wait the call is accepted: %d %v", status, body)
	}
}

func TestBatchCostOverGRPC(t *testing.T) {
	rt, src, _ := startWith(t, newFakeClock().Now, append(append(limitedEnv("1", "5"), batchOn...),
		"DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true",
		"DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_API_KEY="+testKey)...)
	ruleBundle(t, src, rt)
	h := &httpTarget{t: t, rt: rt, src: src, key: testKey}
	client := dial(t, rt)
	g := &grpcTarget{httpTarget: *h, client: client}
	req, _ := typed(decideBody())
	if _, err := client.DecideBatch(g.ctx(), &pb.DecideBatchRequest{Requests: []*pb.DecideRequest{req, req, req}}); err != nil {
		t.Fatalf("a batch of three inside the burst: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := client.Decide(g.ctx(), req); err != nil {
			t.Fatalf("two calls are left after a batch of three: %v", err)
		}
	}
	if _, err := client.Decide(g.ctx(), req); ErrorCode(err) != "RATE_LIMITED" {
		t.Fatalf("the allowance is used up: %v", err)
	}
}

func TestDisabledBatchIsNotCountedOverGRPC(t *testing.T) {
	rt, src, _ := startWith(t, newFakeClock().Now, append(limitedEnv("1", "1"),
		"DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true", "DASTUR_VERDICT_INTERFACES_GRPC_ENDPOINTS_BATCH=false",
		"DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_API_KEY="+testKey)...)
	ruleBundle(t, src, rt)
	h := &httpTarget{t: t, rt: rt, src: src, key: testKey}
	client := dial(t, rt)
	g := &grpcTarget{httpTarget: *h, client: client}
	req, _ := typed(decideBody())
	for i := 0; i < 3; i++ {
		if _, err := client.DecideBatch(g.ctx(), &pb.DecideBatchRequest{Requests: []*pb.DecideRequest{req}}); ErrorCode(err) != "ENDPOINT_DISABLED" {
			t.Fatalf("a disabled batch is answered as disabled: %v", err)
		}
	}
	if _, err := client.Decide(g.ctx(), req); err != nil {
		t.Fatalf("the allowance of the decide method is intact: %v", err)
	}
}

func TestBatchCostOverAuthZEN(t *testing.T) {
	rt, src, _ := startWith(t, newFakeClock().Now, append(append(limitedEnv("1", "3"), batchOn...),
		"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_AUTHZEN=true", "DASTUR_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICY=account-access",
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+testKey)...)
	src.Set(buildBundle(t, authzenPolicies()...))
	rt.SyncOnce(context.Background())
	base := "http://" + rt.Addr(InterfaceHTTP)
	one := authzenRequest("alice", "document", "alice", "read")
	batch := map[string]any{"evaluations": []any{one, one}}
	if status, body, _ := httpDo(t, "POST", base+authzenEvaluations, testKey, batch); status != 200 {
		t.Fatalf("two evaluations inside the burst: %d %v", status, body)
	}
	if status, body, _ := httpDo(t, "POST", base+authzenEvaluation, testKey, one); status != 200 {
		t.Fatalf("the batch cost two, so one call is left: %d %v", status, body)
	}
	if status, body, _ := httpDo(t, "POST", base+authzenEvaluation, testKey, one); status != 429 || errCode(body) != "RATE_LIMITED" {
		t.Fatalf("the allowance is used up: %d %v", status, body)
	}
}

func TestExtAuthzLimitIsADenialWithStatus429(t *testing.T) {
	rt, src, _ := startWith(t, newFakeClock().Now, append(limitedEnv("1", "1"),
		"DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true", "DASTUR_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true",
		"DASTUR_VERDICT_INTERFACES_GRPC_EXT_AUTHZ_POLICY="+limitedRequestPolicy)...)
	ruleBundle(t, src, rt)
	conn, err := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := authv3.NewAuthorizationClient(conn)
	if resp, err := client.Check(context.Background(), checkRequest("POST", "/orders", nil, nil)); err != nil || resp.GetDeniedResponse().GetStatus().GetCode() == 429 {
		t.Fatalf("the first check is decided, not limited: %v %v", resp, err)
	}
	resp, err := client.Check(context.Background(), checkRequest("POST", "/orders", nil, nil))
	if err != nil {
		t.Fatalf("a limited check is a response, not a gRPC error (failure_mode_allow would open the gate): %v", err)
	}
	denied := resp.GetDeniedResponse()
	if resp.GetStatus().GetCode() != int32(codes.ResourceExhausted) || denied.GetStatus().GetCode() != 429 {
		t.Fatalf("denied with status 429: %v", resp)
	}
	found := false
	for _, h := range denied.GetHeaders() {
		if h.GetHeader().GetKey() == "retry-after" && h.GetHeader().GetValue() == "1" {
			found = true
		}
	}
	if !found {
		t.Errorf("the denied response carries retry-after: %v", denied.GetHeaders())
	}
	if _, m := mgmtRaw(t, rt, "/metrics"); !strings.Contains(m, `verdict_request_errors_total{interface="ext_authz",code="RATE_LIMITED"} 1`) {
		t.Errorf("the refusal is counted as ext_authz: %s", m)
	}
}

func TestOPAEnvelopeAnswersRateLimited(t *testing.T) {
	rt, src, _ := startWith(t, newFakeClock().Now, append(limitedEnv("1", "1"),
		"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_OPA=true", "DASTUR_VERDICT_INTERFACES_HTTP_OPA_POLICIES=acct/decision=bench")...)
	ruleBundle(t, src, rt)
	base := "http://" + rt.Addr(InterfaceHTTP)
	httpDo(t, "POST", base+opaData+"/acct/decision", "", map[string]any{"input": map[string]any{}})
	status, body, hdr := httpDo(t, "POST", base+opaData+"/acct/decision", "", map[string]any{"input": map[string]any{}})
	if status != 429 || body["code"] != "unavailable" || hdr.Get("Retry-After") != "1" {
		t.Fatalf("OPA envelope: %d %v, Retry-After %q", status, body, hdr.Get("Retry-After"))
	}
}

func TestAdapterRoutesAreLimited(t *testing.T) {
	rt, src, _ := startWith(t, newFakeClock().Now, append(limitedEnv("1", "1"),
		"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL=true", "DASTUR_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICY=content-guardrail",
		"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_ADMISSION=true", "DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICY=pod-guard")...)
	ruleBundle(t, src, rt)
	base := "http://" + rt.Addr(InterfaceHTTP)
	httpDo(t, "POST", base+guardrailCheck, "", []byte("{}"))
	if status, body, _ := httpDo(t, "POST", base+guardrailCheck, "", []byte("{}")); status != 429 || errCode(body) != "RATE_LIMITED" {
		t.Fatalf("guardrail over the limit: %d %v", status, body)
	}
	if status, body, _ := httpDo(t, "POST", base+admissionReview, "", []byte("{}")); status != 429 || errCode(body) != "RATE_LIMITED" {
		t.Fatalf("admission over the limit (same caller, same allowance): %d %v", status, body)
	}
}

func TestOperationsInterfaceIsNotLimited(t *testing.T) {
	rt, src, _ := startWith(t, newFakeClock().Now, limitedEnv("1", "1")...)
	ruleBundle(t, src, rt)
	base := "http://" + rt.Addr(InterfaceHTTP)
	httpDo(t, "POST", base+"/v1/decide", "", decideBody())
	httpDo(t, "POST", base+"/v1/decide", "", decideBody())
	for i := 0; i < 5; i++ {
		if code, _ := mgmtRaw(t, rt, "/healthz"); code != 200 {
			t.Fatalf("health answers while decisions are limited: %d", code)
		}
	}
}

// --- reload -----------------------------------------------------------

func rateFile(t *testing.T, path, rps, burst string) {
	t.Helper()
	content := "verdict:\n" +
		"  sync: { url: \"http://unused.invalid/v1/bundles/latest\", allowUnsigned: true, interval: 1h }\n" +
		"  limits: { rate: { requestsPerSecond: " + rps + ", burst: " + burst + " } }\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// FR-7.9, ADR-049: the rate limit changes in a running process when the
// file is read again, and an invalid file changes nothing.
func TestReloadTurnsTheRateLimitOnAndOff(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	rateFile(t, file, "0", "0")
	cfg, err := config.Load(config.Verdict, config.Source{File: file})
	if err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock()
	rt, err := New(cfg, Options{Source: &MemorySource{}, Decisions: &MemorySink{}, Log: io.Discard, Evaluators: conformance.Evaluators(), Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	refused := func() bool { return rt.admit(InterfaceHTTP, "jwt:a") != nil }
	for i := 0; i < 5; i++ {
		if refused() {
			t.Fatal("no limit at the start")
		}
	}
	rateFile(t, file, "1", "1")
	if restart, err := cfg.Reload(config.Source{File: file}, log); err != nil || len(restart) != 0 {
		t.Fatalf("reload on: %v %v", restart, err)
	}
	if refused() {
		t.Fatal("the first call after the limit is turned on is inside its burst")
	}
	if !refused() {
		t.Fatal("the second call is over the limit")
	}
	rateFile(t, file, "1", "1")
	if _, err := cfg.Reload(config.Source{File: file}, log); err != nil {
		t.Fatal(err)
	}
	if !refused() {
		t.Fatal("reading the same file again keeps the bucket, so the caller is still refused")
	}
	// A changed rate applies to the next call: a second later five tokens
	// are back at five per second, and the sixth call is refused.
	rateFile(t, file, "5", "5")
	if _, err := cfg.Reload(config.Source{File: file}, log); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Second)
	accepted := 0
	for !refused() {
		accepted++
		if accepted > 10 {
			t.Fatal("the changed rate never refuses")
		}
	}
	if accepted != 5 {
		t.Fatalf("at five per second with a burst of five, %d calls were accepted, want 5", accepted)
	}
	rateFile(t, file, "-1", "1")
	if _, err := cfg.Reload(config.Source{File: file}, log); err == nil {
		t.Fatal("an invalid file is an error")
	}
	if !refused() {
		t.Fatal("an invalid file changes nothing: the limit still holds")
	}
	rateFile(t, file, "0", "0")
	if _, err := cfg.Reload(config.Source{File: file}, log); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if refused() {
			t.Fatal("turned off, the caller is never refused")
		}
	}
}

// Many goroutines ask at one instant: exactly the burst is accepted.
func TestConcurrentTakesAcceptExactlyTheBurst(t *testing.T) {
	l := newLimiter()
	rl := &rateLimit{perSecond: 1, burst: 10}
	now := newFakeClock().Now()
	var accepted atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, refused, _ := l.take(rl, bucketKeyA, now); !refused {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := accepted.Load(); n != 10 {
		t.Fatalf("100 concurrent takes at one instant with a burst of 10: %d accepted, want 10", n)
	}
}

// take, charge and set (on, changed, off) run together: they must be
// race-free and must not panic.
func TestConcurrentUseOfTheSettings(t *testing.T) {
	l := newLimiter()
	clock := newFakeClock()
	settings := []*rateLimit{{perSecond: 5, burst: 5}, {perSecond: 2, burst: 3}, nil}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				k := bucketKey{listener: InterfaceHTTP, caller: fmt.Sprint("jwt:", (g+i)%4)}
				switch {
				case g == 0 && i%3 == 0:
					l.set(settings[(g+i)%len(settings)])
				case g == 1:
					clock.Advance(time.Millisecond)
				}
				if rl := l.limit.Load(); rl != nil {
					if i%2 == 0 {
						l.take(rl, k, clock.Now())
					} else {
						l.charge(rl, k, 2, clock.Now())
					}
				}
			}
		}(g)
	}
	wg.Wait()
}

// lockedBuffer is a log destination that several goroutines may write to.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// The warning of a refusal reaches the log of the runtime, named by
// interface and caller, and a second refusal within the minute adds no line.
func TestRefusalWarningReachesTheLogOncePerMinute(t *testing.T) {
	clock := newFakeClock()
	cfg, err := config.Load(config.Verdict, config.Source{Env: append(limitedEnv("1", "1"),
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=none")})
	if err != nil {
		t.Fatal(err)
	}
	var logs lockedBuffer
	rt, err := New(cfg, Options{Source: &MemorySource{}, Decisions: &MemorySink{}, Log: &logs, Evaluators: conformance.Evaluators(), Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	warnings := func() []string {
		var out []string
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.Contains(line, "reached the rate limit") {
				out = append(out, line)
			}
		}
		return out
	}
	if rt.admit(InterfaceHTTP, "jwt:a") != nil {
		t.Fatal("the first call is inside the burst")
	}
	for i := 0; i < 3; i++ {
		if rt.admit(InterfaceHTTP, "jwt:a") == nil {
			t.Fatal("the caller is over the limit")
		}
	}
	lines := warnings()
	if len(lines) != 1 {
		t.Fatalf("one warning within the minute: %d lines: %s", len(lines), logs.String())
	}
	if !strings.Contains(lines[0], `"interface":"http"`) || !strings.Contains(lines[0], `"caller":"jwt:a"`) {
		t.Errorf("the warning names the interface and the caller: %s", lines[0])
	}
	clock.Advance(61 * time.Second) // one token is back: the first call is accepted
	if rt.admit(InterfaceHTTP, "jwt:a") != nil {
		t.Fatal("one token is back after a minute")
	}
	if rt.admit(InterfaceHTTP, "jwt:a") == nil {
		t.Fatal("the second call is over the limit again")
	}
	if n := len(warnings()); n != 2 {
		t.Errorf("a refusal a minute later is named again: %d lines", n)
	}
}
