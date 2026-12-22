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
// 2048 bytes long. Path shapes go in path order while the whole report still
// fits; the adapters' own behavior is always sent, and the start log names
// every path.
func TestOPAPathShapesInTheFleetViewAreBounded(t *testing.T) {
	var entries []string
	for i := 0; i < 8; i++ {
		entries = append(entries, fmt.Sprintf("p%02d%s/decision=boolean", i, strings.Repeat("x", 296)))
	}
	rt, logged := startOPAShapes(t, strings.Join(entries, ","))
	header := rt.adaptersHeader()
	if len(header) > maxAdaptersHeaderBytes {
		t.Fatalf("the adapters header is %d bytes, Studio reads at most %d", len(header), maxAdaptersHeaderBytes)
	}
	var in map[string]map[string]any
	if err := json.Unmarshal([]byte(header), &in); err != nil || in["opa"]["onShadowOnly"] == nil {
		t.Fatalf("the adapters' behavior is not in the header: %v %s", err, header)
	}
	shapes, _ := in["opa"]["resultShapes"].(map[string]any)
	if len(shapes) == 0 || len(shapes) >= 8 || shapes["p00"+strings.Repeat("x", 296)+"/decision"] == nil {
		t.Errorf("the header holds %d path shapes, want some of them, from the first: %v", len(shapes), shapes)
	}
	for i := 0; i < len(shapes); i++ {
		if shapes[fmt.Sprintf("p%02d%s/decision", i, strings.Repeat("x", 296))] == nil {
			t.Errorf("the path shapes are not a prefix in path order: %v", shapes)
		}
	}
	if !strings.Contains(logged, "p07") {
		t.Errorf("the start log does not name every path shape:\n%s", logged)
	}
}

// Encoding grows a value: a character JSON escapes takes six bytes in the
// header. The bound holds for the encoded bytes.
func TestOPAPathShapesCountEncodedBytes(t *testing.T) {
	var entries []string
	for i := 0; i < 8; i++ {
		entries = append(entries, fmt.Sprintf("p%02d%s/decision=boolean", i, strings.Repeat("<", 150)))
	}
	rt, _ := startOPAShapes(t, strings.Join(entries, ","))
	if header := rt.adaptersHeader(); len(header) > maxAdaptersHeaderBytes || !strings.Contains(header, "resultShapes") {
		t.Errorf("the escaped header is %d bytes, with path shapes: %v", len(header), strings.Contains(header, "resultShapes"))
	}
}

// One path shape too long for the header is left out, and the adapters'
// behavior is still sent.
func TestOPAPathShapeTooLongIsLeftOutAndBehaviorKept(t *testing.T) {
	rt, _ := startOPAShapes(t, "a/"+strings.Repeat("y", 2100)+"=boolean")
	header := rt.adaptersHeader()
	if len(header) > maxAdaptersHeaderBytes || strings.Contains(header, "resultShapes") || !strings.Contains(header, `"onShadowOnly"`) {
		t.Errorf("the header %d bytes: %s", len(header), header)
	}
}
