package verdict

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/config"
)

// startOPAShapes starts a Verdict with the OPA-style endpoint and the given
// per-path result shapes, and returns it with what it logged at start.
func startOPAShapes(t *testing.T, shapes string) (*Runtime, string) {
	t.Helper()
	cfg, err := config.Load(config.Verdict, config.Source{Env: []string{
		"DASTUR_VERDICT_SYNC_URL=http://s/b", "DASTUR_VERDICT_SYNC_API_KEY=" + testKey, "DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0",
		"DASTUR_VERDICT_INTERFACES_MANAGEMENT_ENABLED=false", "DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_OPA=true",
		"DASTUR_VERDICT_INTERFACES_HTTP_OPA_POLICIES=acct/decision=bench", "DASTUR_VERDICT_INTERFACES_HTTP_OPA_RESULT_SHAPES=" + shapes,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	rt, err := New(cfg, Options{Source: &MemorySource{}, Decisions: Discard{}, Log: &log})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	rt.Shutdown(context.Background())
	return rt, log.String()
}

// ADR-007 amendment: the effective adapter settings are logged at start and
// carried in the fleet view. The path shapes of the OPA-style endpoint are
// part of its effective settings.
func TestOPAPathShapesAreLoggedAndReported(t *testing.T) {
	rt, logged := startOPAShapes(t, "acct/decision=boolean")
	if !strings.Contains(logged, `"resultShapes":{"acct/decision":"boolean"}`) {
		t.Errorf("the start does not log the path shape:\n%s", logged)
	}
	if got := rt.reported()["opa"].ResultShapes["acct/decision"]; got != "boolean" {
		t.Errorf("the fleet view does not carry the path shape: %+v", rt.reported()["opa"])
	}
}

// The fleet view travels in one header that Studio reads when it is at most
// 2048 bytes long, so only maxReportedShapes path shapes go there, in path
// order; the start log names all of them.
func TestOPAPathShapesInTheFleetViewAreBounded(t *testing.T) {
	var entries []string
	for i := 0; i < maxReportedShapes+4; i++ {
		entries = append(entries, fmt.Sprintf("p%02d/decision=boolean", i))
	}
	rt, logged := startOPAShapes(t, strings.Join(entries, ","))
	got := rt.reported()["opa"].ResultShapes
	if len(got) != maxReportedShapes || got["p00/decision"] != "boolean" || got[fmt.Sprintf("p%02d/decision", maxReportedShapes)] != "" {
		t.Errorf("the fleet view holds %d path shapes, want the first %d in path order: %v", len(got), maxReportedShapes, got)
	}
	header, err := json.Marshal(rt.reported())
	if err != nil || len(header) > 2048 {
		t.Errorf("the fleet header is %d bytes, Studio reads at most 2048", len(header))
	}
	if !strings.Contains(logged, fmt.Sprintf("p%02d/decision", maxReportedShapes+3)) {
		t.Errorf("the start log does not name every path shape:\n%s", logged)
	}
}
