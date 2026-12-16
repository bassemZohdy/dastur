package studio

import (
	"context"
	"testing"
	"time"
)

// FEAT-017.3: an instance reports the platform behavior of its adapters;
// Studio keeps what is well formed, stores it and returns it.
func TestFleetAdapterBehavior(t *testing.T) {
	got := parseAdapters(`{"admission":{"onShadowOnly":"allow","onIndeterminate":"bogus","onEscalate":"error"},"nope":{"onShadowOnly":"allow"},"opa":{"resultShape":"value"}}`)
	if len(got) != 2 || got["admission"].OnShadowOnly != "allow" || got["admission"].OnIndeterminate != "" || got["admission"].OnEscalate != "error" || got["opa"].ResultShape != "value" {
		t.Errorf("parsed: %+v", got)
	}
	if parseAdapters("not json") != nil || parseAdapters("") != nil {
		t.Error("a malformed report is dropped")
	}
	eachStore(t, func(t *testing.T, s Store) {
		ctx := context.Background()
		now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
		if err := s.ReportRuntime(ctx, RuntimeStatus{ID: "a", Environment: "dev", LastSeen: now, Adapters: got}); err != nil {
			t.Fatal(err)
		}
		rs, err := s.Runtimes(ctx)
		if err != nil || len(rs) != 1 || rs[0].Adapters["admission"].OnShadowOnly != "allow" || rs[0].Adapters["opa"].ResultShape != "value" {
			t.Errorf("stored: %+v %v", rs, err)
		}
	})
}
