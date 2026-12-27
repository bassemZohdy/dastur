// Package verdict is the decision runtime (data plane, ADR-002): it pulls
// immutable bundles, keeps the last good one, and answers decide requests
// from memory. Its interfaces are thin adapters over core/service, each
// switched on or off by configuration (ADR-016).
package verdict

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/bundle"
	"github.com/bassemZohdy/dastur/core/engine"
	"github.com/bassemZohdy/dastur/core/evaluator"
	"github.com/bassemZohdy/dastur/core/registry"
	"github.com/bassemZohdy/dastur/core/service"
	"github.com/bassemZohdy/dastur/core/sign"
	"github.com/bassemZohdy/dastur/evaluators"
	"github.com/bassemZohdy/dastur/telemetry"
)

// Interface names, as they appear in metrics and decision records (FR-8.9).
const (
	InterfaceHTTP       = "http"
	InterfaceGRPC       = "grpc"
	InterfaceManagement = "management"
)

// Options are the ports of the runtime (ADR-015). Zero values select the
// real adapters named by the configuration.
type Options struct {
	Engines engine.Resolver // default: the built-in registry with the configured implementations
	// Evaluators answer the evaluator leaves of policies (FR-1.11).
	// Default: none, and a bundle with a leaf is refused.
	Evaluators evaluator.Resolver
	Source     BundleSource // default: HTTP pull from sync.url
	Decisions  DecisionSink // default: decisionLog.sink
	Log        io.Writer    // default: stderr
	Now        func() time.Time
}

// Runtime is one Verdict instance.
type Runtime struct {
	cfg         *config.Config
	svc         *service.Service
	engines     engine.Resolver
	source      BundleSource
	log         *slog.Logger
	tracer      *telemetry.Provider // spans of requests; does nothing unless tracing.enabled
	metrics     *metrics
	dlog        *decisionLog
	shipper     *shipper // nil unless decisionLog.ship.enabled
	environment string   // the environment whose bundles are accepted; empty accepts any
	acceptOlder bool     // accept a bundle that is not newer than the active one (ADR-022)
	verifier    *sign.Verifier
	now         func() time.Time

	loadOptions   bundle.LoadOptions
	evalReload    *evaluatorsReload // the evaluators file, when it is read again
	health        *modelHealth      // what the calls to evaluators came to; observed only
	allowUnsigned bool              // permits unverified bundles when no trusted keys are configured
	bundleFile    string            // sync.bundleFile: the bundle to start from, "" for none
	saveBundle    bool              // sync.saveBundle: keep bundleFile up to date
	syncInterval  time.Duration
	syncTimeout   time.Duration
	sync          syncState
	syncDone      chan struct{}
	wake          chan struct{} // a notification asks for a poll now
	instance      string        // the name of this instance in Studio's fleet view
	reports       bool          // bundle requests describe this instance (sync.report.enabled)
	started       time.Time
	pushURL       string // the notification stream; "" when sync.push is off
	pushIdle      time.Duration
	pushClient    *http.Client
	pushState     atomic.Int32
	pushDone      chan struct{}
	cancel        context.CancelFunc
	rate          *limiter // the rate limit per caller (ADR-049); off unless limits.rate says otherwise

	mu        sync.Mutex
	listeners map[string]net.Listener
	httpSrvs  []*http.Server
	grpcSrv   *grpc.Server
	serveErr  chan error

	decideSrv    *http.Server  // the decision interface; nil when it is off
	drainTimeout time.Duration // how long Drain waits: interfaces.http.drainTimeout
	draining     atomic.Bool   // set when a drain begins: every answer closes its connection
	connMu       sync.Mutex    // guards open
	open         int           // connections of the decision interface not yet closed
	empty        chan struct{} // closed once no connection is open during a drain
}

// Drain makes the decision interface stop keeping connections alive, so a
// client that sends its next request on an idle connection gets its answer
// and a new connection for the one after. It returns when no connection of
// the interface is open, when the drain time has passed, or when ctx is
// done. It does nothing when the interface is off or the drain time is zero.
// Shutdown follows it: the connections that are still open are closed then.
func (r *Runtime) Drain(ctx context.Context) {
	empty := r.beginDrain()
	if empty == nil {
		return
	}
	r.log.Info("draining the decision interface", "limit", r.drainTimeout.String())
	limit := time.NewTimer(r.drainTimeout)
	defer limit.Stop()
	select {
	case <-empty:
	case <-limit.C:
	case <-ctx.Done():
	}
}

// beginDrain switches the answers of the decision interface to closing their
// connection. It returns the channel that is closed when no connection is
// open, or nil when there is nothing to drain.
func (r *Runtime) beginDrain() <-chan struct{} {
	if r.decideSrv == nil || r.drainTimeout <= 0 {
		return nil
	}
	r.connMu.Lock()
	defer r.connMu.Unlock()
	r.draining.Store(true)
	if r.open == 0 {
		r.signalEmpty()
	}
	return r.empty
}

// signalEmpty closes the empty channel once. The caller holds connMu.
func (r *Runtime) signalEmpty() {
	select {
	case <-r.empty:
	default:
		close(r.empty)
	}
}

// drainAware makes every answer of the decision interface close its
// connection once a drain has begun. The header is set before the handler
// runs, so refusals, errors and decisions all carry it.
func (r *Runtime) drainAware(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if r.draining.Load() {
			w.Header().Set("Connection", "close")
		}
		h.ServeHTTP(w, req)
	})
}

// trackConn counts the open connections of the decision interface, so that
// a drain ends as soon as the last one closes. It is the ConnState hook of
// that server.
func (r *Runtime) trackConn(_ net.Conn, state http.ConnState) {
	r.connMu.Lock()
	defer r.connMu.Unlock()
	switch state {
	case http.StateNew:
		r.open++
	case http.StateClosed, http.StateHijacked:
		r.open--
		if r.open == 0 && r.draining.Load() {
			r.signalEmpty()
		}
	}
}

// New builds a runtime from a validated configuration. It binds nothing.
func New(cfg *config.Config, opts Options) (*Runtime, error) {
	// A runtime always knows which evaluators it has, so that a bundle
	// with a leaf it cannot answer is refused when it arrives and not
	// found out one decision at a time.
	leafEvaluators := opts.Evaluators
	var evalReload *evaluatorsReload
	if leafEvaluators == nil {
		// Where the evaluators are is operational; an empty path is none.
		reg, err := evaluators.Load(cfg.String("evaluators.file"), nil)
		if err != nil {
			return nil, fmt.Errorf("evaluators.file: %w", err)
		}
		leafEvaluators = reg
		evalReload = &evaluatorsReload{reg: reg, file: cfg.String("evaluators.file"), enabled: cfg.Bool("evaluators.reload")}
		evalReload.stamp = fileStamp(evalReload.file)
	}
	r := &Runtime{
		cfg: cfg, svc: service.New(), metrics: newMetrics(), now: opts.Now,
		listeners: map[string]net.Listener{}, serveErr: make(chan error, 4), syncDone: make(chan struct{}),
		wake: make(chan struct{}, 1), pushDone: make(chan struct{}), instance: instanceName(cfg.String("sync.report.instanceId")),
		drainTimeout: cfg.Duration("interfaces.http.drainTimeout"), empty: make(chan struct{}),
		syncInterval: cfg.Duration("sync.interval"), syncTimeout: cfg.Duration("sync.timeout"),
		loadOptions: bundle.LoadOptions{
			MaxBytes: cfg.Int("limits.maxBundleBytes"),
			Compile:  core.Options{MaxRules: int(cfg.Int("limits.maxRulesPerPolicy")), Evaluators: leafEvaluators},
		},
	}
	if r.now == nil {
		r.now = time.Now
	}
	r.started = r.now()
	r.rate = newLimiter()
	r.rate.set(rateFromConfig(cfg))
	cfg.OnReload(r.applyRate)
	r.evalReload = evalReload
	r.health = newModelHealth(cfg.Duration("evaluators.probe.interval"))
	if reg, ok := leafEvaluators.(*evaluator.Registry); ok {
		reg.OnCall(r.health.observe)
	}
	w := opts.Log
	if w == nil {
		w = os.Stderr
	}
	ho := &slog.HandlerOptions{Level: cfg.LogLevel()}
	if cfg.String("log.format") == "text" {
		r.log = slog.New(slog.NewTextHandler(w, ho))
	} else {
		r.log = slog.New(slog.NewJSONHandler(w, ho))
	}
	r.log = r.log.With("component", "verdict")
	tracer, err := telemetry.New(telemetry.Options{
		Enabled: cfg.Bool("tracing.enabled"), Endpoint: cfg.String("tracing.endpoint"), Protocol: cfg.String("tracing.protocol"),
		Timeout: cfg.Duration("tracing.timeout"), Service: "dastur-verdict",
	})
	if err != nil {
		return nil, fmt.Errorf("tracing: %w", err)
	}
	r.tracer = tracer

	r.engines = opts.Engines
	if r.engines == nil {
		reg, err := registry.Default()
		if err != nil {
			return nil, fmt.Errorf("the built-in engines failed the conformance gate: %w", err)
		}
		// Choosing an implementation is operational: only implementations
		// that passed the gate can be named (FR-6.12).
		if err := reg.Select("cel@1", cfg.String("engines.cel.implementation")); err != nil {
			return nil, fmt.Errorf("engines.cel.implementation: %w", err)
		}
		r.engines = reg
	}
	r.bundleFile, r.saveBundle = cfg.String("sync.bundleFile"), cfg.Bool("sync.saveBundle")
	verifier, err := sign.ParseTrustedKeys(cfg.String("sync.trustedKeys"))
	if err != nil {
		return nil, fmt.Errorf("sync.trustedKeys: %w", err)
	}
	r.verifier = verifier
	r.allowUnsigned = cfg.Bool("sync.allowUnsigned")
	r.environment = cfg.String("sync.environment")
	r.acceptOlder = cfg.Bool("sync.acceptOlderBundles")
	r.source = opts.Source
	if r.source == nil && cfg.String("sync.url") != "" {
		src := &HTTPSource{
			URL: cfg.String("sync.url"), Environment: cfg.String("sync.environment"), APIKey: cfg.String("sync.apiKey"), MaxBytes: cfg.Int("limits.maxBundleBytes"),
			Client: &http.Client{Timeout: r.syncTimeout}, Tracer: r.tracer,
		}
		if cfg.Bool("sync.report.enabled") {
			src.Describe = r.describe
			r.reports = true
		}
		r.source = src
	}
	if cfg.Bool("sync.push.enabled") {
		if r.pushURL = cfg.String("sync.push.url"); r.pushURL == "" {
			r.pushURL = config.PushURL(cfg.String("sync.url"))
		}
		r.pushIdle = cfg.Duration("sync.push.idleTimeout")
		// No overall timeout: the stream stays open. Only the wait for
		// the response headers is bounded.
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.ResponseHeaderTimeout = r.syncTimeout
		r.pushClient = &http.Client{Transport: transport}
		r.pushState.Store(pushDisconnected)
		r.metrics.set("verdict_bundle_push_connected", "", 0)
	}
	sink := opts.Decisions
	if sink == nil {
		if cfg.String("decisionLog.sink") == "discard" {
			sink = Discard{}
		} else {
			sink = &JSONLines{W: os.Stdout}
		}
	}
	if cfg.Bool("decisionLog.ship.enabled") {
		target := cfg.String("decisionLog.ship.url")
		if target == "" {
			target = config.DecisionsURL(cfg.String("sync.url"))
		}
		r.shipper, err = newShipper(target, r.environment, cfg.String("sync.apiKey"), r.instance, &http.Client{Timeout: r.syncTimeout}, r.tracer,
			int(cfg.Int("decisionLog.ship.batchSize")), cfg.Duration("decisionLog.ship.interval"), r.log, r.metrics)
		if err != nil {
			return nil, fmt.Errorf("decisionLog.ship.url: %w", err)
		}
		sink = sinks{sink, r.shipper}
	}
	r.dlog = newDecisionLog(sink, cfg.Bool("decisionLog.includeInput"), func() { r.metrics.inc("verdict_decision_log_dropped_total", "") })
	r.metrics.set("verdict_ready", "", 0)
	return r, nil
}

// Service is the transport-neutral decision service the interfaces adapt.
func (r *Runtime) Service() *service.Service { return r.svc }

// Addr is the address an interface is bound to, or empty when it is
// disabled. It reports the real port when the configuration asked for 0.
func (r *Runtime) Addr(iface string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.listeners[iface]; l != nil {
		return l.Addr().String()
	}
	return ""
}

func (r *Runtime) tlsConfig(prefix string) (*tls.Config, error) {
	if !r.cfg.Bool(prefix + ".tls.enabled") {
		return nil, nil
	}
	tc, err := config.ReloadingTLS(r.cfg.String(prefix+".tls.certFile"), r.cfg.String(prefix+".tls.keyFile"), r.log)
	if err != nil {
		return nil, fmt.Errorf("%s.tls: %w", prefix, err)
	}
	return tc, nil
}

// Start binds every enabled interface and starts synchronization. A
// disabled interface is not bound: it has no port and no route (FR-8.3).
// Any interface that cannot be bound fails the start and releases the
// others.
func (r *Runtime) Start(ctx context.Context) (err error) {
	defer func() {
		if err != nil {
			r.closeListeners()
		}
	}()
	r.log.Info("effective configuration", "config", r.cfg.Masked())
	for _, a := range adapterSpecs {
		if r.cfg.Bool(a.on) {
			r.logBehavior(a.iface, r.behaviorOver(a.key, a.def, a.prefix))
		}
	}
	if r.cfg.Bool("interfaces.http.adapters.opa") {
		s := r.opaSetting("interfaces.http.opa")
		if err := s.effective().ValidateOPA(); err != nil {
			return fmt.Errorf("interfaces.http.opa.behavior.%w", err)
		}
		r.logBehavior(InterfaceOPA, s)
		if shapes := pairs(r.cfg.String("interfaces.http.opa.resultShapes")); len(shapes) > 0 {
			r.log.Info("adapter behavior of paths", "adapter", InterfaceOPA, "resultShapes", shapes)
		}
	}
	if r.verifier != nil {
		r.log.Info("only signed bundles are accepted", "trustedKeyIds", strings.Join(r.verifier.KeyIDs(), ","))
	} else if r.allowUnsigned {
		r.log.Warn("bundle signatures are not checked because sync.allowUnsigned is true; configure sync.trustedKeys to verify bundles")
	} else {
		r.log.Warn("bundles will be refused until sync.trustedKeys is configured")
	}
	for _, w := range r.cfg.Warnings() {
		r.log.Warn(w)
	}
	// The local bundle, if any, is active before the first port opens.
	if err := r.loadBundleFile(); err != nil {
		return err
	}
	bind := func(name, prefix string) (net.Listener, error) {
		l, err := config.Listen(r.cfg.String(prefix+".listen"), r.cfg.String("interfaces.socketMode"))
		if err != nil {
			return nil, fmt.Errorf("%s.listen: %w", prefix, err)
		}
		r.mu.Lock()
		r.listeners[name] = l
		r.mu.Unlock()
		return l, nil
	}

	type pending struct {
		name  string
		serve func() error
	}
	var start []pending
	if r.cfg.Bool("interfaces.http.enabled") {
		tc, err := r.tlsConfig("interfaces.http")
		if err != nil {
			return err
		}
		auth, err := r.newAuthenticator("interfaces.http")
		if err != nil {
			return err
		}
		auth.applyTLS(tc)
		r.log.Info("authentication", "interface", InterfaceHTTP, "mode", auth.describe())
		l, err := bind(InterfaceHTTP, "interfaces.http")
		if err != nil {
			return err
		}
		if tc != nil {
			l = tls.NewListener(l, tc)
		}
		// A connection is never held open for nothing: a request has to
		// arrive, be answered and be followed by another within bounds.
		budget := r.cfg.Duration("interfaces.http.requestTimeout")
		srv := &http.Server{Handler: r.drainAware(r.tracer.HTTP(r.decideHandler(auth), spanName)), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5*time.Second + budget, WriteTimeout: 10*time.Second + budget, IdleTimeout: idleTimeout, ErrorLog: slog.NewLogLogger(r.log.Handler(), slog.LevelDebug), ConnState: r.trackConn}
		r.decideSrv = srv
		r.httpSrvs = append(r.httpSrvs, srv)
		start = append(start, pending{InterfaceHTTP, func() error { return srv.Serve(l) }})
	}
	if r.cfg.Bool("interfaces.grpc.enabled") {
		tc, err := r.tlsConfig("interfaces.grpc")
		if err != nil {
			return err
		}
		auth, err := r.newAuthenticator("interfaces.grpc")
		if err != nil {
			return err
		}
		auth.applyTLS(tc)
		r.log.Info("authentication", "interface", InterfaceGRPC, "mode", auth.describe())
		l, err := bind(InterfaceGRPC, "interfaces.grpc")
		if err != nil {
			return err
		}
		r.grpcSrv = r.newGRPCServer(tc, auth)
		start = append(start, pending{InterfaceGRPC, func() error { return r.grpcSrv.Serve(l) }})
	}
	if r.cfg.Bool("interfaces.management.enabled") {
		tc, err := r.tlsConfig("interfaces.management")
		if err != nil {
			return err
		}
		l, err := bind(InterfaceManagement, "interfaces.management")
		if err != nil {
			return err
		}
		if tc != nil {
			l = tls.NewListener(l, tc)
		}
		budget := r.cfg.Duration("interfaces.management.requestTimeout")
		srv := &http.Server{Handler: r.managementHandler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: budget, WriteTimeout: config.ResponseWriteLimit(budget), IdleTimeout: idleTimeout}
		r.httpSrvs = append(r.httpSrvs, srv)
		start = append(start, pending{InterfaceManagement, func() error { return srv.Serve(l) }})
	}
	for _, p := range start {
		r.log.Info("interface listening", "interface", p.name, "address", r.Addr(p.name))
		go func(p pending) {
			if err := p.serve(); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, grpc.ErrServerStopped) {
				r.serveErr <- fmt.Errorf("%s interface: %w", p.name, err)
			}
		}(p)
	}
	sctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go r.syncLoop(sctx)
	if r.pushURL != "" && r.source != nil {
		go r.pushLoop(sctx)
	} else {
		close(r.pushDone)
	}
	return nil
}

func (r *Runtime) closeListeners() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for n, l := range r.listeners {
		l.Close()
		delete(r.listeners, n)
	}
}

// Errors reports an interface that stopped serving unexpectedly.
func (r *Runtime) Errors() <-chan error { return r.serveErr }

// Log is the logger of the runtime, for what the process around it has
// to say, such as a reload of the configuration.
func (r *Runtime) Log() *slog.Logger { return r.log }

// Shutdown stops synchronization, drains the interfaces and flushes the
// decision log.
func (r *Runtime) Shutdown(ctx context.Context) error {
	if r.cancel != nil {
		r.cancel()
		<-r.syncDone
		<-r.pushDone
	}
	var errs []string
	for _, s := range r.httpSrvs {
		if err := s.Shutdown(ctx); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if r.grpcSrv != nil {
		done := make(chan struct{})
		go func() { r.grpcSrv.GracefulStop(); close(done) }()
		select {
		case <-done:
		case <-ctx.Done():
			r.grpcSrv.Stop()
		}
	}
	r.closeListeners()
	r.dlog.close()
	if r.shipper != nil {
		r.shipper.close()
	}
	// Last, so the spans of the requests that were still being answered
	// are sent too.
	if err := r.tracer.Shutdown(ctx); err != nil {
		errs = append(errs, "tracing: "+err.Error())
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// decide is the one path every decision interface takes: the service
// answers, and the result is measured and logged with the interface name.
func (r *Runtime) decide(iface, caller string, request func() (service.Request, *service.Error)) (core.Output, *service.Error) {
	start := time.Now()
	req, perr := request()
	var d service.Decision
	if perr == nil {
		d, perr = r.svc.DecideAll(req)
	}
	took := time.Since(start)
	r.metrics.observe("verdict_decision_duration_seconds", labels("interface", iface), took.Seconds())
	if perr != nil {
		r.requestError(iface, perr.Code)
		return d.Output, perr
	}
	d.Output.DecisionID = r.record(iface, caller, req.Input, d.Output, d.Policy, d.NoVerdict, d.Shadows, took, r.now(), false)
	return d.Output, nil
}

// decideFull is decide for an adapter that needs more than the output:
// the policy that answered, and whether the answer is a verdict at all.
func (r *Runtime) decideFull(iface, caller string, req service.Request) (service.Decision, *service.Error) {
	return r.decideFullDry(iface, caller, req, false)
}

// decideFullDry is decideFull for a request that may be a dry run, which
// its decision record says.
func (r *Runtime) decideFullDry(iface, caller string, req service.Request, dryRun bool) (service.Decision, *service.Error) {
	start := time.Now()
	d, perr := r.svc.DecideAll(req)
	took := time.Since(start)
	r.metrics.observe("verdict_decision_duration_seconds", labels("interface", iface), took.Seconds())
	if perr != nil {
		r.requestError(iface, perr.Code)
		return d, perr
	}
	d.Output.DecisionID = r.record(iface, caller, req.Input, d.Output, d.Policy, d.NoVerdict, d.Shadows, took, r.now(), dryRun)
	return d, nil
}

// record counts and logs one answered request. The answer is logged as
// the decision it is; a shadow version is logged with what it said and
// what the caller received instead, and counted by whether the two agree
// (ADR-023). The answer of a policy that is only in shadow mode is a
// placeholder and is not logged: its shadow record is the decision.
func (r *Runtime) record(iface, caller string, input map[string]any, out core.Output, policy *core.Policy, noVerdict bool, shadows []service.Evaluation, took time.Duration, now time.Time, dryRun bool) (id string) {
	r.metrics.inc("verdict_decisions_total", labels("interface", iface, "policy", out.Trace.Policy, "status", out.Status))
	if !noVerdict {
		var ab *Applied
		if a, ok := r.settingOf(iface); ok {
			ab = a.applied(policy, noVerdict, out)
		}
		id = r.dlog.log(iface, caller, input, out, policy.Redaction(), took, now, dryRun, ab)
	}
	for _, s := range shadows {
		result, answered := "no-verdict", (*core.Output)(nil)
		if !noVerdict {
			answered, result = &out, "same"
			if differs(s.Output, out) {
				result = "differs"
			}
		}
		r.metrics.inc("verdict_shadow_decisions_total", labels("interface", iface, "policy", s.Output.Trace.Policy, "result", result))
		r.dlog.logShadow(iface, caller, input, s.Output, s.Policy.Redaction(), took, now, answered, dryRun)
	}
	return id
}

// decideBatch is the path every batch takes. Each entry is counted and
// logged as the decision or the error it is, exactly as a single request
// would be, so a batch never hides what was decided.
func (r *Runtime) decideBatch(iface, caller string, parse func() ([]any, *service.Error)) ([]service.BatchResult, *service.Error) {
	start := time.Now()
	items, perr := parse()
	var results []service.BatchResult
	if perr != nil {
		r.requestError(iface, perr.Code)
		return nil, perr
	}
	// The first entry was taken with the request; the others cost here,
	// before any is evaluated (ADR-049).
	r.charge(iface, caller, len(items)-1)
	results = r.svc.DecideBatch(items)
	took := time.Since(start)
	r.metrics.inc("verdict_batches_total", labels("interface", iface))
	each := took / time.Duration(len(results))
	now := r.now()
	for i := range results {
		br := &results[i]
		r.metrics.observe("verdict_decision_duration_seconds", labels("interface", iface), each.Seconds())
		if br.Err != nil {
			r.requestError(iface, br.Err.Code)
			continue
		}
		br.Output.DecisionID = r.record(iface, caller, br.Request.Input, br.Output, br.Policy, br.NoVerdict, br.Shadows, each, now, false)
	}
	return results, nil
}

func (r *Runtime) requestError(iface, code string) {
	r.metrics.inc("verdict_request_errors_total", labels("interface", iface, "code", code))
}

// withTimeout runs fn and gives up waiting after the interface's request
// timeout. Evaluation is bounded by the engine's cost limit, so an
// abandoned fn still ends.
func withTimeout[T any](ctx context.Context, d time.Duration, fn func() T) (T, bool) {
	ch := make(chan T, 1)
	go func() { ch <- fn() }()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case v := <-ch:
		return v, true
	case <-t.C:
	case <-ctx.Done():
	}
	var zero T
	return zero, false
}

// idleTimeout closes a kept-alive HTTP connection that carries no request.
const idleTimeout = 2 * time.Minute
