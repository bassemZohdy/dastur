package verdict

import (
	"context"
	"fmt"
	"os"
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
	e.stamp = fileStamp(e.file)
	next, err := evaluators.Load(e.file, nil)
	if err != nil {
		e.err = err
		r.metrics.set("verdict_evaluators_reload_failed", "", 1)
		r.log.Error("the evaluators file was read again and cannot be used; the earlier bindings are kept", "file", e.file, "error", err.Error())
		return err
	}
	e.reg.Replace(next)
	e.err = nil
	r.metrics.set("verdict_evaluators_reload_failed", "", 0)
	r.log.Info("the evaluators file was read again", "file", e.file, "evaluators", len(next.Names()))
	return nil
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
