package cli

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Tool calls are served one at a time, and a call that waits for its turn
// gives up when its context ends.
func TestMCPLockServesOneCallAtATime(t *testing.T) {
	s := &mcpServer{slot: make(chan struct{}, 1)}
	unlock, err := s.lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.lock(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a second call got the slot while the first held it: %v", err)
	}
	unlock()
	again, err := s.lock(context.Background())
	if err != nil {
		t.Fatalf("the slot was not given back: %v", err)
	}
	again()
}
