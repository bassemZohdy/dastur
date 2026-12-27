// Command verdict is the decision runtime. It is configured entirely from
// outside: defaults, then a config file, then DASTUR_VERDICT_* environment
// variables, then flags (ADR-007). See docs/configuration.md.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/verdict"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "verdict:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load("verdict", config.FromProcess())
	if err != nil {
		return err
	}
	rt, err := verdict.New(cfg, verdict.Options{})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := rt.Start(ctx); err != nil {
		return err
	}
	// The log level and the rate limit follow the configuration without a
	// restart: on SIGHUP, and when the config file changes (FR-7.9).
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go cfg.ReloadLoop(ctx, hup, 5*time.Second, config.FromProcess, rt.Log())
	// The evaluators file too: on SIGHUP, and when it changes.
	hupEvaluators := make(chan os.Signal, 1)
	signal.Notify(hupEvaluators, syscall.SIGHUP)
	go rt.WatchEvaluators(ctx, hupEvaluators)
	var failed error
	select {
	case <-ctx.Done():
		// The first signal starts the drain. From now on a second signal
		// ends the process at once, as it does without a drain.
		stop()
		rt.Drain(context.Background())
	case failed = <-rt.Errors():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rt.Shutdown(sctx); err != nil && failed == nil {
		failed = err
	}
	return failed
}
