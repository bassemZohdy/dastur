package studio

import (
	"context"
	"errors"
	"testing"
)

// noAuditStore fails every audit write made inside Update, as a full
// disk or a lost connection would.
type noAuditStore struct{ Store }

func (s noAuditStore) Update(ctx context.Context, fn func(Tx) error) error {
	return s.Store.Update(ctx, func(tx Tx) error { return fn(noAuditTx{tx}) })
}

type noAuditTx struct{ Tx }

func (noAuditTx) AddAudit(AuditEntry) error { return errors.New("audit write failed") }

// FR-2.13, FR-5.6: an override and the audit entry that records it are one
// change. When the audit write fails, the override is not written, and a
// failed take-back leaves the override in place.
func TestOverrideAndAuditAreOneChange(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, c := newStudio(t, store, "DASTUR_STUDIO_DECISIONS_ENABLED=true", "DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
		runtime := client{t: t, h: c.h, token: bundleKey}
		batch := []any{traced("d-1", "2026-12-11T09:10:00Z", "guardrail", 1, "FIRED", "DENY", nil, "r:FIRED")}
		if s, m, _, _ := runtime.do("POST", "/v1/decisions", map[string]any{"records": batch}); s != 200 {
			t.Fatalf("store: %d %v", s, m)
		}
		ctx := context.Background()
		real := rt.svc.Store
		in := OverrideInput{Reason: "Approved by phone"}

		rt.svc.Store = noAuditStore{real}
		if _, e := rt.svc.PutOverride(ctx, "d-1", in); e == nil {
			t.Fatal("an override whose audit write fails must fail")
		}
		if o, err := real.Override(ctx, "d-1"); err != nil || o != nil {
			t.Fatalf("a failed audit write left an override: %+v, %v", o, err)
		}

		rt.svc.Store = real
		if _, e := rt.svc.PutOverride(ctx, "d-1", in); e != nil {
			t.Fatalf("override: %v", e)
		}
		rt.svc.Store = noAuditStore{real}
		if e := rt.svc.DeleteOverride(ctx, "d-1"); e == nil {
			t.Fatal("a take-back whose audit write fails must fail")
		}
		if o, err := real.Override(ctx, "d-1"); err != nil || o == nil {
			t.Fatalf("a failed take-back removed the override: %+v, %v", o, err)
		}

		rt.svc.Store = real
		if e := rt.svc.DeleteOverride(ctx, "d-1"); e != nil {
			t.Fatalf("take back: %v", e)
		}
		if o, err := real.Override(ctx, "d-1"); err != nil || o != nil {
			t.Fatalf("the take-back left the override: %+v, %v", o, err)
		}
	})
}
