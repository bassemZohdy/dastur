package verdict

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core/service"
)

// The rate limit per caller (ADR-049). Each instance keeps a token bucket for
// each caller on each listener, in memory. The settings are
// limits.rate.requestsPerSecond and limits.rate.burst, and they change in a
// running process.

// codeRateLimited is the error of a request the limit refuses (spec/error-model.yaml).
const codeRateLimited = "RATE_LIMITED"

// rateLimit is the setting in effect: decisions per second and the burst.
type rateLimit struct {
	perSecond float64
	burst     float64
}

// rateFromConfig is the limit that a configuration asks for, or nil when it
// is off. A burst of zero is the same as the rate.
func rateFromConfig(cfg *config.Config) *rateLimit {
	perSecond := cfg.Int("limits.rate.requestsPerSecond")
	if perSecond == 0 {
		return nil
	}
	burst := cfg.Int("limits.rate.burst")
	if burst == 0 {
		burst = perSecond
	}
	return &rateLimit{perSecond: float64(perSecond), burst: float64(burst)}
}

// bucketKey names a caller on a listener. The HTTP and the gRPC listener
// count apart.
type bucketKey struct {
	listener string
	caller   string
}

// bucket is the allowance of one caller. Its tokens can go below zero: a
// batch costs one for each entry, and the debt is paid back over time.
type bucket struct {
	tokens float64
	last   time.Time
	warned time.Time // when the caller was last named in the log
}

// refill adds what the time since the last change gives, up to the burst.
// A clock that goes backwards adds nothing and does not move last back.
func (b *bucket) refill(rl *rateLimit, now time.Time) {
	if now.After(b.last) {
		b.tokens += now.Sub(b.last).Seconds() * rl.perSecond
		b.last = now
	}
	b.tokens = math.Min(b.tokens, rl.burst)
}

// limiter holds the buckets of one runtime. The settings are read without a
// lock on the decision path, and a change is stored under the lock.
type limiter struct {
	limit   atomic.Pointer[rateLimit] // nil when the limit is off
	mu      sync.Mutex
	buckets map[bucketKey]*bucket
	swept   time.Time // when the full buckets were last removed
}

func newLimiter() *limiter {
	return &limiter{buckets: map[bucketKey]*bucket{}}
}

// set stores the settings. Turned off, no bucket is kept; a lower burst
// cuts the tokens of every bucket to it.
func (l *limiter) set(rl *rateLimit) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.limit.Store(rl)
	if rl == nil {
		l.buckets = map[bucketKey]*bucket{}
		return
	}
	for _, b := range l.buckets {
		b.tokens = math.Min(b.tokens, rl.burst)
	}
}

// take spends one token of the caller, or reports the whole seconds until
// one is there. warn says whether the caller is to be named in the log,
// which happens at most once a minute for each caller.
func (l *limiter) take(rl *rateLimit, k bucketKey, now time.Time) (retry int, refused, warn bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweep(rl, now)
	b := l.bucketOf(rl, k, now)
	b.refill(rl, now)
	if b.tokens >= 1 {
		b.tokens--
		return 0, false, false
	}
	retry = int(math.Ceil((1 - b.tokens) / rl.perSecond))
	if retry < 1 {
		retry = 1
	}
	if b.warned.IsZero() || now.Sub(b.warned) >= time.Minute || now.Before(b.warned) {
		b.warned, warn = now, true
	}
	return retry, true, warn
}

// charge takes the cost of a batch beyond its first entry, which take has
// taken. The caller may go into debt, so a batch larger than the burst is
// answered and the caller waits before its next call.
func (l *limiter) charge(rl *rateLimit, k bucketKey, n int, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.bucketOf(rl, k, now)
	b.refill(rl, now)
	b.tokens -= float64(n)
}

// bucketOf returns the bucket of a caller, a new one being full.
func (l *limiter) bucketOf(rl *rateLimit, k bucketKey, now time.Time) *bucket {
	b := l.buckets[k]
	if b == nil {
		b = &bucket{tokens: rl.burst, last: now}
		l.buckets[k] = b
	}
	return b
}

// sweep removes the buckets that are full again, once a minute, so that the
// map does not grow with every caller ever seen. A full bucket is the same
// as no bucket. It runs during take.
func (l *limiter) sweep(rl *rateLimit, now time.Time) {
	if now.Before(l.swept) {
		l.swept = now
	}
	if !l.swept.IsZero() && now.Sub(l.swept) < time.Minute {
		return
	}
	l.swept = now
	for k, b := range l.buckets {
		b.refill(rl, now)
		if b.tokens >= rl.burst {
			delete(l.buckets, k)
		}
	}
}

// admit spends one of the caller's tokens on a request that has passed
// authentication (ADR-049). It returns the RATE_LIMITED error, with the
// seconds to wait in its details, when the caller is over the limit, and nil
// otherwise, and nil always when the limit is off. The caller counts the
// refusal under the name of its own interface and writes the answer.
func (r *Runtime) admit(listener, caller string) *service.Error {
	rl := r.rate.limit.Load()
	if rl == nil {
		return nil
	}
	retry, refused, warn := r.rate.take(rl, bucketKey{listener: listener, caller: caller}, r.now())
	if !refused {
		return nil
	}
	if warn {
		r.log.Warn("a caller reached the rate limit; its requests are refused until it slows down",
			"interface", listener, "caller", caller, "retryAfterSeconds", retry)
	}
	return &service.Error{
		Code:    codeRateLimited,
		Message: "the rate limit of this caller is reached; retry after the seconds in details.retryAfterSeconds",
		Details: map[string]any{"retryAfterSeconds": retry},
	}
}

// charge takes the cost of a batch beyond its first entry. A batch calls it
// once the number of entries is known, before any entry is evaluated.
func (r *Runtime) charge(listener, caller string, n int) {
	rl := r.rate.limit.Load()
	if rl == nil || n <= 0 {
		return
	}
	r.rate.charge(rl, bucketKey{listener: listener, caller: caller}, n, r.now())
}

// applyRate applies the rate limit of a configuration that was read again
// (FR-7.9). It logs the old and the new value when they differ, and reports
// whether they did.
func (r *Runtime) applyRate(next *config.Config) bool {
	rl := rateFromConfig(next)
	old := r.rate.limit.Load()
	if rateEqual(old, rl) {
		return false
	}
	r.rate.set(rl)
	r.log.Info("the rate limit changed", "from", rateText(old), "to", rateText(rl))
	return true
}

func rateEqual(a, b *rateLimit) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func rateText(rl *rateLimit) string {
	if rl == nil {
		return "off"
	}
	return fmt.Sprintf("%g per second, burst %g", rl.perSecond, rl.burst)
}

// retryAfter is the number of seconds to wait that a refusal carries, if it
// carries one.
func retryAfter(e *service.Error) (int, bool) {
	s, ok := e.Details["retryAfterSeconds"].(int)
	return s, ok
}

// setRetryAfter sets the Retry-After header of a refused HTTP answer. It
// must run before the status is written.
func setRetryAfter(w http.ResponseWriter, e *service.Error) {
	if s, ok := retryAfter(e); ok {
		w.Header().Set("Retry-After", strconv.Itoa(s))
	}
}
