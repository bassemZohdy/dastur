// Package operator is the Kubernetes operator (FR-6.8, ADR-039): it
// brings the Policy objects of a cluster into Studio, and writes to the
// status of each what became of it.
//
// The operator is a client of two APIs and nothing more. It asks Studio to
// publish what an object says, through the calls a person's publish makes
// (package studioclient), so every gate of Studio applies: validation, the
// saved test cases, namespace constraints, review. It decides nothing, and
// it keeps no state of its own: everything it knows is in the cluster and
// in Studio.
package operator

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"reflect"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/studioclient"
)

// The phases of a Policy object.
const (
	// PhasePublished: Studio's latest version of the policy is what the
	// object says.
	PhasePublished = "Published"
	// PhaseInReview: Studio has stored a request to publish it and waits
	// for a reviewer. Nothing is live yet.
	PhaseInReview = "InReview"
	// PhaseRefused: the object cannot be published as it is. Studio
	// refused it, or it has no policy id, or another object owns the id.
	PhaseRefused = "Refused"
	// PhaseError: Studio could not be asked. The operator tries again.
	PhaseError = "Error"
)

// Finalizer is on every Policy object the operator manages. Deleting the
// object then waits until the operator has retired the policy in Studio,
// so that a deletion made while the operator was away is not lost.
const Finalizer = Group + "/retire-policy"

// ConditionReady is the condition the operator maintains: True exactly
// when the phase is Published for the current generation.
const ConditionReady = "Ready"

// Options are what a test replaces.
type Options struct {
	Log io.Writer // default: standard error
	// RetryBase is the first delay before a failed object is tried again;
	// it doubles up to the resync interval. Default 5s.
	RetryBase time.Duration
	// Now is the clock. Default time.Now.
	Now func() time.Time
}

// Runtime is a running operator.
type Runtime struct {
	cfg    *config.Config
	log    *slog.Logger
	kube   *kube
	studio *studioclient.Client
	resync time.Duration
	retry  time.Duration
	now    func() time.Time

	// Owned by the reconcile loop.
	cache    map[string]*Policy
	byID     map[string]map[string]struct{} // policy id -> keys of the cached objects naming it
	idOf     map[string]string              // key -> policy id, as indexed
	attempts map[string]int
	retryAt  map[string]time.Time

	ready    atomic.Bool
	listener net.Listener
	server   *http.Server
	serveErr chan error
	cancel   context.CancelFunc
	done     sync.WaitGroup
}

// New builds an operator from its configuration.
func New(cfg *config.Config, opts Options) (*Runtime, error) {
	w := opts.Log
	if w == nil {
		w = os.Stderr
	}
	var h slog.Handler = slog.NewJSONHandler(w, &slog.HandlerOptions{Level: cfg.LogLevel()})
	if cfg.String("log.format") == "text" {
		h = slog.NewTextHandler(w, &slog.HandlerOptions{Level: cfg.LogLevel()})
	}
	k, err := newKube(cfg.String("kubernetes.apiServer"), cfg.String("kubernetes.namespace"), cfg.String("kubernetes.tokenFile"), cfg.String("kubernetes.caFile"), 30*time.Second)
	if err != nil {
		return nil, err
	}
	r := &Runtime{
		cfg: cfg, log: slog.New(h).With("component", "operator"), kube: k,
		studio: &studioclient.Client{
			Base: cfg.String("studio.url"), Token: cfg.String("studio.token"),
			// Redirects are not followed: the token must not travel to
			// wherever an answer points.
			HTTP: &http.Client{Timeout: cfg.Duration("studio.timeout"), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		},
		resync: cfg.Duration("resync"), retry: opts.RetryBase, now: opts.Now,
		cache: map[string]*Policy{}, byID: map[string]map[string]struct{}{}, idOf: map[string]string{}, attempts: map[string]int{}, retryAt: map[string]time.Time{},
		serveErr: make(chan error, 1),
	}
	if err := r.studio.CheckBase(); err != nil {
		return nil, fmt.Errorf("studio.url: %w", err)
	}
	if r.retry <= 0 {
		r.retry = 5 * time.Second
	}
	if r.now == nil {
		r.now = time.Now
	}
	return r, nil
}

// Log is the operator's logger.
func (r *Runtime) Log() *slog.Logger { return r.log }

// Addr is the address of the health listener, once started.
func (r *Runtime) Addr() string {
	if r.listener == nil {
		return ""
	}
	return r.listener.Addr().String()
}

// Errors reports a listener that stopped by itself.
func (r *Runtime) Errors() <-chan error { return r.serveErr }

// Start opens the health listener and starts watching.
func (r *Runtime) Start(ctx context.Context) error {
	r.log.Info("effective configuration", "config", r.cfg.Masked())
	for _, w := range r.cfg.Warnings() {
		r.log.Warn(w)
	}
	ln, err := net.Listen("tcp", r.cfg.String("interfaces.listen"))
	if err != nil {
		return fmt.Errorf("interfaces.listen: %w", err)
	}
	if r.cfg.Bool("interfaces.tls.enabled") {
		tc, err := config.ReloadingTLS(r.cfg.String("interfaces.tls.certFile"), r.cfg.String("interfaces.tls.keyFile"), r.log)
		if err != nil {
			ln.Close()
			return fmt.Errorf("interfaces.tls: %w", err)
		}
		ln = tls.NewListener(ln, tc)
	}
	r.listener = ln
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"ok"}`+"\n")
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !r.ready.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"status":"not ready","reason":"the Policy objects of the cluster were not listed yet"}`+"\n")
			return
		}
		io.WriteString(w, `{"status":"ready"}`+"\n")
	})
	budget := r.cfg.Duration("interfaces.requestTimeout")
	r.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: budget, WriteTimeout: config.ResponseWriteLimit(budget)}
	go func() {
		if err := r.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			r.serveErr <- err
		}
	}()
	loop, cancel := context.WithCancel(context.WithoutCancel(ctx))
	r.cancel = cancel
	r.done.Add(1)
	go func() {
		defer r.done.Done()
		r.run(loop)
	}()
	where := r.kube.namespace
	if where == "" {
		where = "(every namespace)"
	}
	r.log.Info("operator started", "apiServer", r.kube.base, "namespace", where, "studio", r.studio.Base, "resync", r.resync.String(), "health", ln.Addr().String())
	return nil
}

// Shutdown stops watching and closes the listener.
func (r *Runtime) Shutdown(ctx context.Context) error {
	if r.cancel != nil {
		r.cancel()
	}
	stopped := make(chan struct{})
	go func() { r.done.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-ctx.Done():
	}
	if r.server != nil {
		return r.server.Shutdown(ctx)
	}
	return nil
}

// run lists, then watches, for as long as ctx lives. A watch that ends is
// started again from where it stopped; when the API server no longer
// knows that place, everything is listed again.
func (r *Runtime) run(ctx context.Context) {
	events := make(chan event, 64)
	wait := time.Duration(0)
	for ctx.Err() == nil {
		if wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		lctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		items, version, err := r.kube.list(lctx)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				r.log.Error("the Policy objects could not be listed", "error", err.Error())
			}
			wait = min(max(2*wait, time.Second), 30*time.Second)
			continue
		}
		wait = 0
		r.cache = map[string]*Policy{}
		r.byID, r.idOf = map[string]map[string]struct{}{}, map[string]string{}
		for i := range items {
			r.put(&items[i])
		}
		r.ready.Store(true)
		r.reconcileAll(ctx)

		// The watch feeds the loop below; it ends when the loop does.
		wctx, stop := context.WithCancel(ctx)
		gone := make(chan struct{})
		go func() {
			defer close(gone)
			pause := time.Duration(0)
			for wctx.Err() == nil {
				var err error
				version, err = r.kube.watch(wctx, version, func(e event) {
					select {
					case events <- e:
					case <-wctx.Done():
					}
				})
				if errors.Is(err, errGone) {
					return
				}
				if err != nil && wctx.Err() == nil {
					r.log.Warn("the watch ended", "error", err.Error())
					pause = min(max(2*pause, time.Second), 30*time.Second)
					select {
					case <-wctx.Done():
					case <-time.After(pause):
					}
					continue
				}
				pause = 0
			}
		}()
		r.loop(ctx, events, gone)
		stop()
		<-gone
	}
}

// loop handles events, retries and the periodic pass until the watch has
// to start over or ctx ends.
func (r *Runtime) loop(ctx context.Context, events <-chan event, gone <-chan struct{}) {
	resync := time.NewTicker(r.resync)
	defer resync.Stop()
	retry := time.NewTicker(min(r.retry, time.Second))
	defer retry.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-gone:
			return
		case e := <-events:
			r.handle(ctx, e)
		case <-resync.C:
			r.reconcileAll(ctx)
		case <-retry.C:
			now := r.now()
			for _, key := range sortedKeys(r.retryAt) {
				if !r.retryAt[key].After(now) {
					delete(r.retryAt, key)
					if p := r.cache[key]; p != nil {
						r.reconcile(ctx, p)
					}
				}
			}
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (r *Runtime) reconcileAll(ctx context.Context) {
	for _, key := range sortedKeys(r.cache) {
		if ctx.Err() != nil {
			return
		}
		r.reconcile(ctx, r.cache[key])
	}
}

func (r *Runtime) handle(ctx context.Context, e event) {
	p := e.Policy
	key := p.key()
	if e.Type == "DELETED" {
		old := r.cache[key]
		r.drop(key)
		delete(r.attempts, key)
		delete(r.retryAt, key)
		r.log.Info("a Policy object is gone", "object", key)
		// Another object that names the same policy may own it now.
		if old != nil {
			if id := policyID(old); id != "" {
				for _, k := range sortedKeys(r.byID[id]) {
					r.reconcile(ctx, r.cache[k])
				}
			}
		}
		return
	}
	r.put(&p)
	if p.Metadata.DeletionTimestamp != nil {
		r.reconcile(ctx, &p)
		return
	}
	// A change of the status alone, the operator's own included, is not a
	// reason to ask Studio again.
	if p.Status.ObservedGeneration == p.Metadata.Generation && p.Status.Phase != "" {
		return
	}
	r.reconcile(ctx, &p)
}

func policyID(p *Policy) string {
	var doc struct {
		ID string `json:"id"`
	}
	json.Unmarshal(p.Spec.Document, &doc)
	return doc.ID
}

// put caches an object and indexes the policy id it names. The cache and
// the index are used by the reconcile loop alone.
func (r *Runtime) put(p *Policy) {
	key := p.key()
	r.drop(key)
	r.cache[key] = p
	id := policyID(p)
	r.idOf[key] = id
	set := r.byID[id]
	if set == nil {
		set = map[string]struct{}{}
		r.byID[id] = set
	}
	set[key] = struct{}{}
}

// drop removes an object from the cache and the index.
func (r *Runtime) drop(key string) {
	delete(r.cache, key)
	if id, ok := r.idOf[key]; ok {
		delete(r.idOf, key)
		if set := r.byID[id]; set != nil {
			delete(set, key)
			if len(set) == 0 {
				delete(r.byID, id)
			}
		}
	}
}

// owner returns the object that may publish the policy id: the oldest of
// those that name it. Two objects must not take turns publishing one
// policy. Only the objects that name the id are looked at.
func (r *Runtime) owner(id string) *Policy {
	var first *Policy
	for _, key := range sortedKeys(r.byID[id]) {
		p := r.cache[key]
		if p.Metadata.DeletionTimestamp != nil {
			continue
		}
		if first == nil || p.Metadata.CreationTimestamp.Before(first.Metadata.CreationTimestamp) {
			first = p
		}
	}
	return first
}

// reconcile asks Studio to have what the object says, and writes the
// answer to the object's status.
func (r *Runtime) reconcile(ctx context.Context, p *Policy) {
	key := p.key()
	if p.Metadata.DeletionTimestamp != nil {
		r.finalize(ctx, p)
		return
	}
	if !slices.Contains(p.Metadata.Finalizers, Finalizer) {
		// Before anything is published for the object, so that every
		// policy it brought into Studio is retired when it is deleted.
		fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := r.kube.setFinalizers(fctx, p, append(slices.Clone(p.Metadata.Finalizers), Finalizer))
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				r.log.Warn("the finalizer could not be added to a Policy object; trying again", "object", key, "error", err.Error())
				r.retryAt[key] = r.now().Add(r.retry)
			}
			return
		}
		// The change comes back as an event, and the object is looked at
		// again then, with the finalizer and the version the API server
		// holds now.
		if p.Status.Phase == "" {
			return
		}
	}
	// The policy this object brought into Studio, from an earlier success.
	// Deleting the object retires that policy and no other, so the id is
	// recorded only after Studio accepted the object, never from a refusal.
	st := Status{ObservedGeneration: p.Metadata.Generation, PolicyID: p.Status.PolicyID}
	failed := false

	doc, tests, problem := r.read(p)
	switch {
	case problem != "":
		st.Phase, st.Message = PhaseRefused, problem
	default:
		id, _ := doc["id"].(string)
		if o := r.owner(id); o != nil && o.key() != key {
			st.Phase, st.Message = PhaseRefused, fmt.Sprintf("policy %s is defined by the Policy object %s, which is older; one policy has one object", id, o.key())
			break
		}
		note := fmt.Sprintf("Kubernetes Policy %s, generation %d", key, p.Metadata.Generation)
		res, err := r.studio.Apply(doc, tests, note)
		if se, refused := refusedByStudio(err); refused {
			st.Phase, st.Message = PhaseRefused, se.Code+": "+se.Message
			break
		}
		if err != nil {
			st.Phase, st.Message, failed = PhaseError, err.Error(), true
			break
		}
		st.PolicyID, st.Version = id, res.Version
		switch res.Action {
		case studioclient.InReview, studioclient.Waiting:
			st.Phase, st.Review = PhaseInReview, res.Review
			st.Message = fmt.Sprintf("review %d asks to publish this and waits for a reviewer in Studio; version %d is still the one in use", res.Review, res.Version)
			if res.Version == 0 {
				st.Message = fmt.Sprintf("review %d asks to publish this and waits for a reviewer in Studio; the policy is not in use yet", res.Review)
			}
		default:
			st.Phase, st.Bundle = PhasePublished, res.Bundle
			if st.Bundle == "" && p.Status.Version == res.Version {
				st.Bundle = p.Status.Bundle
			}
			st.Message = fmt.Sprintf("version %d in Studio is what this object says", res.Version)
		}
		if res.Action != studioclient.Unchanged && res.Action != studioclient.Waiting {
			r.log.Info("a Policy object was brought into Studio", "object", key, "policy", st.PolicyID, "result", res.Action, "version", res.Version, "review", res.Review)
		}
	}

	if failed {
		r.attempts[key]++
		delay := r.retry << min(r.attempts[key]-1, 10)
		if delay > r.resync || delay <= 0 {
			delay = r.resync
		}
		r.retryAt[key] = r.now().Add(delay)
		r.log.Warn("Studio could not be asked; trying again", "object", key, "in", delay.String(), "error", st.Message)
	} else {
		delete(r.attempts, key)
		delete(r.retryAt, key)
	}

	// The condition changes its time only when it changes its answer.
	ready := Condition{Type: ConditionReady, Status: "False", Reason: st.Phase, Message: st.Message, ObservedGeneration: st.ObservedGeneration, LastTransitionTime: r.now().UTC().Truncate(time.Second)}
	if st.Phase == PhasePublished {
		ready.Status = "True"
	}
	for _, c := range p.Status.Conditions {
		if c.Type == ConditionReady && c.Status == ready.Status {
			ready.LastTransitionTime = c.LastTransitionTime
		}
	}
	st.Conditions = []Condition{ready}
	if sameStatus(p.Status, st) {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := r.kube.patchStatus(pctx, p.Metadata.Namespace, p.Metadata.Name, st); err != nil {
		if ctx.Err() == nil {
			r.log.Error("the status of a Policy object could not be written", "object", key, "error", err.Error())
			// Try the whole object again; Studio is asked again and
			// answers that nothing changed.
			if _, waiting := r.retryAt[key]; !waiting {
				r.retryAt[key] = r.now().Add(r.retry)
			}
		}
		return
	}
	p.Status = st
	if st.Phase == PhaseRefused {
		r.log.Warn("a Policy object was refused", "object", key, "policy", st.PolicyID, "reason", st.Message)
	}
}

// refusedByStudio is studioclient.Refused, and also FORBIDDEN: the operator's
// identity lacks a permission, for instance release for a protected first
// environment (FEAT-030.3). The object shows the refusal in its status and is
// tried again at the resync, not at the retry speed of a failure to ask.
func refusedByStudio(err error) (*studioclient.Error, bool) {
	var se *studioclient.Error
	if errors.As(err, &se) && se.Code == "FORBIDDEN" {
		return se, true
	}
	return studioclient.Refused(err)
}

// finalize runs when an object is being deleted: it retires the policy
// the object brought into Studio, unless another object still names it,
// and then lets the deletion go on. When Studio refuses or cannot be
// asked, the finalizer stays and the operator tries again; to give up,
// remove the finalizer by hand.
func (r *Runtime) finalize(ctx context.Context, p *Policy) {
	key := p.key()
	if !slices.Contains(p.Metadata.Finalizers, Finalizer) {
		return
	}
	id := p.Status.PolicyID
	retire := id != ""
	if retire {
		if o := r.owner(id); o != nil {
			// Another object defines the policy; it takes over.
			retire = false
			r.log.Info("a Policy object was deleted; another object defines the policy, which stays in Studio", "object", key, "policy", id, "owner", o.key())
		}
	}
	if retire {
		var se *studioclient.Error
		switch err := r.studio.Retire(id); {
		case errors.As(err, &se) && se.Status == http.StatusNotFound:
			// Studio never had the policy: nothing to retire.
		case err != nil:
			r.fail(ctx, p, err.Error())
			return
		}
		r.log.Info("a Policy object was deleted; its policy was retired in Studio", "object", key, "policy", id)
	}
	fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rest := slices.DeleteFunc(slices.Clone(p.Metadata.Finalizers), func(f string) bool { return f == Finalizer })
	if err := r.kube.setFinalizers(fctx, p, rest); err != nil && ctx.Err() == nil {
		r.log.Warn("the finalizer could not be removed from a Policy object; trying again", "object", key, "error", err.Error())
		r.retryAt[key] = r.now().Add(r.retry)
	}
}

// fail logs why an object could not be finalized, writes it to the
// status, and schedules another attempt with growing delays.
func (r *Runtime) fail(ctx context.Context, p *Policy, message string) {
	key := p.key()
	r.attempts[key]++
	delay := r.retry << min(r.attempts[key]-1, 10)
	if delay > r.resync || delay <= 0 {
		delay = r.resync
	}
	r.retryAt[key] = r.now().Add(delay)
	r.log.Warn("a deleted Policy object could not be released; trying again", "object", key, "in", delay.String(), "error", message)
	st := p.Status
	st.Phase, st.Message = PhaseError, "the object is deleted and waits for its policy to be retired in Studio: "+message
	if sameStatus(p.Status, st) {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := r.kube.patchStatus(pctx, p.Metadata.Namespace, p.Metadata.Name, st); err == nil {
		p.Status = st
	}
}

func sameStatus(a, b Status) bool {
	// Times are compared as instants: the API server may write them back
	// in another form.
	norm := func(s Status) Status {
		s.Conditions = append([]Condition(nil), s.Conditions...)
		for i := range s.Conditions {
			s.Conditions[i].LastTransitionTime = s.Conditions[i].LastTransitionTime.UTC()
		}
		return s
	}
	return reflect.DeepEqual(norm(a), norm(b))
}

// read takes the policy document and the test cases out of an object. A
// non-empty problem says why the object cannot be published.
func (r *Runtime) read(p *Policy) (doc map[string]any, tests json.RawMessage, problem string) {
	if len(bytes.TrimSpace(p.Spec.Document)) == 0 || bytes.Equal(bytes.TrimSpace(p.Spec.Document), []byte("null")) {
		return nil, nil, "spec.document is missing: it holds the policy document"
	}
	doc, err := core.ParseDocument("document.json", p.Spec.Document)
	if err != nil {
		return nil, nil, "spec.document: " + err.Error()
	}
	if id, _ := doc["id"].(string); id == "" {
		return nil, nil, "spec.document has no id: the id names the policy in Studio"
	}
	if _, has := doc["version"]; has {
		return nil, nil, "spec.document has a version: Studio assigns versions, remove the field"
	}
	if t := bytes.TrimSpace(p.Spec.Tests); len(t) > 0 && !bytes.Equal(t, []byte("null")) {
		tests = append(append([]byte(`{"tests":`), t...), '}')
		if _, err := core.ParseTestCases("tests.json", tests); err != nil {
			return nil, nil, "spec.tests: " + err.Error()
		}
	}
	return doc, tests, ""
}
