package verdict

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bassemZohdy/dastur/core/evaluator"
	"github.com/bassemZohdy/dastur/evaluators"
)

// evaluatorsReload is what reading the evaluators file again needs. It is
// empty when the evaluators were given by the embedder (Options.Evaluators)
// or there is no file: there is then nothing to read.
type evaluatorsReload struct {
	reg     *evaluator.Registry // the registry the compiled policies resolve leaves in
	file    string
	enabled bool

	mu    sync.Mutex
	stamp string // the file as it was when last read
	err   error  // why the last read failed; nil when it did not

	beforeSwap func() // test hook: runs between the first check and the swap
}

// fileStamp changes when the file does; "" when it cannot be looked at.
func fileStamp(file string) string {
	if file == "" {
		return ""
	}
	info, err := os.Stat(file)
	if err != nil {
		return ""
	}
	return fmt.Sprint(info.ModTime().UnixNano(), " ", info.Size())
}

// ReloadEvaluators reads the evaluators file again and binds the leaves of
// the active policies to what it says (ADR-031). A file that cannot be read
// or is not valid changes nothing: the earlier bindings stay, and the error
// is logged, returned and kept for EvaluatorsError. A call in flight
// finishes against the binding it started with.
func (r *Runtime) ReloadEvaluators() error {
	e := r.evalReload
	if e == nil || e.file == "" {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	// The stamp is taken even when the read fails: a refused file is not
	// tried again until it changes (its mtime or size).
	e.stamp = fileStamp(e.file)
	next, err := evaluators.Load(e.file, nil)
	if err != nil {
		e.err = err
		r.metrics.set("verdict_evaluators_reload_failed", "", 1)
		r.log.Error("the evaluators file was read again and cannot be used; the earlier bindings are kept", "file", e.file, "error", err.Error())
		return err
	}
	unbound, err := r.checkActiveLeaves(next)
	if err != nil {
		return r.refuseReload(e, err, "the evaluators file was read again and does not fit the active policies; the earlier bindings are kept")
	}
	// A bundle can become active between the check above and the swap
	// (nothing orders the two), so the swap is checked again against the
	// bundle then active, and undone when it does not fit. Only a bundle
	// that a binding of the old registry satisfied can slip through.
	if e.beforeSwap != nil {
		e.beforeSwap()
	}
	previous := evaluator.NewRegistry()
	previous.Replace(e.reg)
	e.reg.Replace(next)
	unbound, err = r.checkActiveLeaves(next)
	if err != nil {
		e.reg.Replace(previous)
		return r.refuseReload(e, err, "a bundle became active while the evaluators file was read again and does not fit it; the earlier bindings are restored")
	}
	e.err = nil
	r.metrics.set("verdict_evaluators_reload_failed", "", 0)
	r.metrics.setOnly("verdict_evaluators_unbound", labels("evaluators", strings.Join(unbound, ",")), float64(len(unbound)))
	if len(unbound) > 0 {
		r.log.Warn("the evaluators file was read again and no longer binds evaluators that an active policy uses; those leaves answer by their onUnavailable", "file", e.file, "evaluators", strings.Join(unbound, ","))
	}
	r.log.Info("the evaluators file was read again", "file", e.file, "evaluators", len(next.Names()))
	return nil
}

func (r *Runtime) refuseReload(e *evaluatorsReload, err error, msg string) error {
	e.err = err
	r.metrics.set("verdict_evaluators_reload_failed", "", 1)
	r.log.Error(msg, "file", e.file, "error", err.Error())
	return err
}

// checkActiveLeaves checks every leaf of every active policy against the
// registry a reload would bind. A binding that is gone is allowed (an
// operator must be able to decommission a model; the leaf then answers by
// its onUnavailable) and is returned, sorted, by name. A binding that is
// there must be of the type the leaf says and accept the leaf's params:
// a reload must not bind a name to something the policy was not validated
// against. The first leaf that fails is named (the leaf and the evaluator,
// nothing about its binding) and the reload is refused as a whole.
func (r *Runtime) checkActiveLeaves(next *evaluator.Registry) (unbound []string, err error) {
	b := r.svc.Bundle()
	if b == nil {
		return nil, nil
	}
	gone := map[string]bool{}
	for _, p := range b.Policies() {
		for _, l := range p.Leaves() {
			where := fmt.Sprintf("policy %s@%d, leaf %s, evaluator %s", p.ID, p.Version, l.Node, l.Evaluator)
			ev, ok := next.Evaluator(l.Evaluator)
			switch {
			case !ok:
				gone[l.Evaluator] = true
				continue
			case ev.Capabilities().Type != l.Type:
				return nil, fmt.Errorf("the evaluators file would change the type of an evaluator an active policy uses (%s: the leaf needs type %s)", where, l.Type)
			}
			if c, ok := ev.(evaluator.ParamChecker); ok {
				if err := c.CheckParams(l.Params); err != nil {
					return nil, fmt.Errorf("the evaluators file would bind an evaluator that does not accept the params of an active leaf (%s)", where)
				}
			}
		}
	}
	for n := range gone {
		unbound = append(unbound, n)
	}
	sort.Strings(unbound)
	return unbound, nil
}

// EvaluatorsError is why the last read of the evaluators file failed, or
// nil.
func (r *Runtime) EvaluatorsError() error {
	if r.evalReload == nil {
		return nil
	}
	r.evalReload.mu.Lock()
	defer r.evalReload.mu.Unlock()
	return r.evalReload.err
}

// evaluatorsFileChanged reads the file again when it is not as it was last
// read. A file that is missing for a moment, as when it is being replaced,
// is looked at again at the next check.
func (r *Runtime) evaluatorsFileChanged() {
	e := r.evalReload
	e.mu.Lock()
	now, last := fileStamp(e.file), e.stamp
	e.mu.Unlock()
	if now != "" && now != last {
		r.log.Info("reloading the evaluators", "because", "the evaluators file changed", "file", e.file)
		r.ReloadEvaluators()
	}
}

// WatchEvaluators reads the evaluators file again when a value arrives on
// signals (SIGHUP) and when the file changes, looked at every sync
// interval, until ctx ends. It does nothing when evaluators.reload is
// false, there is no evaluators file, or the evaluators came from Options.
func (r *Runtime) WatchEvaluators(ctx context.Context, signals <-chan os.Signal) {
	e := r.evalReload
	if e == nil || e.file == "" || !e.enabled {
		return
	}
	interval := r.syncInterval
	if interval <= 0 {
		interval = time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-signals:
			r.log.Info("reloading the evaluators", "because", "signal", "file", e.file)
			r.ReloadEvaluators()
		case <-t.C:
			r.evaluatorsFileChanged()
		}
	}
}
