package evaluators

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/core/evaluator"
)

// The evaluator protocol reports a version with the answer in an optional
// string member, version. A member that is not a text is not read, and the
// answer stands: a version never changes the decision.
func TestHTTPReportsItsVersionWithTheAnswer(t *testing.T) {
	answer := `{"status":"FIRED","outcome":"DENY","version":"risk-v4"}`
	s := serve(t, func(string, map[string]any) (int, string) { return 200, answer })
	ev := one(t, "http", s.URL+"/evaluate")
	res, err := ask(t, ev, nil, nil)
	if err != nil || res.Status != evaluator.Fired || res.Outcome != "DENY" || res.Version != "risk-v4" {
		t.Fatalf("got %+v %v", res, err)
	}
	for name, bad := range map[string]string{
		"a number":  `{"status":"FIRED","outcome":"DENY","version":4}`,
		"an object": `{"status":"FIRED","outcome":"DENY","version":{"revision":"4"}}`,
		"null":      `{"status":"FIRED","outcome":"DENY","version":null}`,
	} {
		answer = bad
		res, err := ask(t, ev, nil, nil)
		if err != nil || res.Status != evaluator.Fired || res.Outcome != "DENY" || res.Version != "" {
			t.Errorf("%s: got %+v %v", name, res, err)
		}
	}
	// The adapter passes a text on as it is; the core refuses one that is
	// too long or has characters outside the token pattern.
	long := strings.Repeat("v", 500)
	answer = fmt.Sprintf(`{"status":"NOT_APPLICABLE","version":%q}`, long)
	if res, err := ask(t, ev, nil, nil); err != nil || res.Status != evaluator.NotApplicable || res.Version != long {
		t.Errorf("a text is passed on: %v %v", res.Version == long, err)
	}
}

// A classifier over the evaluator protocol reports its version too.
func TestHTTPClassifierReportsItsVersion(t *testing.T) {
	s := serve(t, func(string, map[string]any) (int, string) {
		return 200, `{"scores":{"toxic":0.9},"version":"clf-1"}`
	})
	ev := one(t, "http", s.URL, func(d *Definition) { d.Type = "classifier" })
	res, err := ev.Evaluate(context.Background(), evaluator.Request{Text: "x", Labels: []string{"toxic"}})
	if err != nil || res.Scores["toxic"] != 0.9 || res.Version != "clf-1" {
		t.Fatalf("got %+v %v", res, err)
	}
}

// OPA reports the revision of its bundle through the provenance parameter
// of the Data API, when exactly one bundle has one. Anything else is no
// version, and the decision goes on.
func TestOPAVersionFromProvenance(t *testing.T) {
	cases := []struct {
		name, provenance, want string
	}{
		{"one bundle with a revision", `"provenance":{"bundles":{"tools":{"revision":"rev-42"}}}`, "rev-42"},
		{"two bundles: which one answered is not known", `"provenance":{"bundles":{"a":{"revision":"r1"},"b":{"revision":"r2"}}}`, ""},
		{"no provenance", ``, ""},
		{"a bundle without a revision", `"provenance":{"bundles":{"tools":{}}}`, ""},
		{"a revision that is not a text", `"provenance":{"bundles":{"tools":{"revision":7}}}`, ""},
		{"a bundle that is not an object", `"provenance":{"bundles":{"tools":"rev-42"}}`, ""},
		{"provenance that is not an object", `"provenance":"rev-42"`, ""},
		{"bundles that is a list", `"provenance":{"bundles":["rev-42"]}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reply := `{"result":{"outcome":"DENY"}`
			if c.provenance != "" {
				reply += "," + c.provenance
			}
			reply += "}"
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("provenance") != "true" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				io.WriteString(w, reply)
			}))
			t.Cleanup(s.Close)
			ev := one(t, "opa", s.URL)
			res, err := ask(t, ev, map[string]any{"tool": "shell"}, map[string]any{"path": "tools/risk/decision"})
			if err != nil || res.Status != evaluator.Fired || res.Outcome != "DENY" || res.Version != c.want {
				t.Errorf("got %+v %v, want version %q", res, err, c.want)
			}
		})
	}
}

// The model that answers is the version of a classifier that is not
// declared, as it is the modelId of one that is: the same reported value.
func TestModelsReportTheModelThatAnswered(t *testing.T) {
	s := newStand(t, chatReply(gpt, `{"toxic":0.4}`, "stop"))
	if res, err := openAIEval(t, s, map[string]any{"instructions": "Support tickets of a bank."}, "toxic"); err != nil || res.Version != gpt {
		t.Errorf("openai: %+v %v", res, err)
	}
	k := newStand(t, inferReply("toxicity-v3", "probabilities", "FP32", "[1,3]", "[0.1,0.85,0.05]"))
	if res, err := kserveEval(t, k, "toxic"); err != nil || res.Version != "toxicity-v3" {
		t.Errorf("kserve: %+v %v", res, err)
	}
	j := newJev(t, allAnswers)
	if res, err := jevEval(t, j, "department:billing"); err != nil || res.Version != pin {
		t.Errorf("systemone: %+v %v", res, err)
	}
}

// The configured version of an evaluator is a token of the same pattern as
// the reported one, so that the trace can show it.
func TestEvaluatorsFileVersionIsAToken(t *testing.T) {
	file := func(v string) string {
		return "evaluators:\n  - name: x\n    type: engine\n    protocol: http\n    url: https://risk.example\n    version: " + v + "\n"
	}
	if _, err := Parse("e.yaml", []byte(file("risk-v4.2_rc+1"))); err != nil {
		t.Fatalf("a token is refused: %v", err)
	}
	for _, good := range []string{"meta-llama/Llama-3.1-8B-Instruct", "sha256:" + strings.Repeat("ab", 32)} {
		if _, err := Parse("e.yaml", []byte(file(good))); err != nil {
			t.Errorf("version %s is refused: %v", good, err)
		}
	}
	for _, bad := range []string{`"risk v4"`, `"a//b"`, `"/a"`, `"a/"`, `"https://x"`, `"a@b"`, `"-leading"`, `"a\nb"`, `"` + strings.Repeat("v", 129) + `"`} {
		if _, err := Parse("e.yaml", []byte(file(bad))); err == nil {
			t.Errorf("version %s is accepted", bad)
		}
	}
}

// The Data API of a real OPA reports the revision of the bundle that
// answered (spec/evaluator-protocol.md). Skipped without the opa binary.
func TestAgainstOPAProvenance(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "risk.rego"), []byte(`package tools.risk

decision := {"outcome": "DENY"} if {
	input.tool == "shell"
}
`), 0o600)
	os.WriteFile(filepath.Join(dir, ".manifest"), []byte(`{"revision": "rev-42", "roots": ["tools"]}`), 0o600)
	address := startOPA(t, dir, true)
	ev := one(t, "opa", "http://"+address)
	res, err := ask(t, ev, map[string]any{"tool": "shell"}, map[string]any{"path": "tools/risk/decision"})
	if err != nil || res.Outcome != "DENY" || res.Version != "rev-42" {
		t.Errorf("a decision with its bundle revision: %+v %v", res, err)
	}
	// A rule that does not apply is still answered with the provenance.
	if res, err := ask(t, ev, map[string]any{"tool": "search"}, map[string]any{"path": "tools/risk/decision"}); err != nil || res.Status != evaluator.NotApplicable {
		t.Errorf("not applicable: %+v %v", res, err)
	}
	// Without a bundle there is no revision, and the answer is the same.
	plain := t.TempDir()
	os.WriteFile(filepath.Join(plain, "risk.rego"), []byte("package tools.risk\n\ndecision := {\"outcome\": \"DENY\"} if {\n\tinput.tool == \"shell\"\n}\n"), 0o600)
	ev = one(t, "opa", "http://"+startOPA(t, plain, false))
	if res, err := ask(t, ev, map[string]any{"tool": "shell"}, map[string]any{"path": "tools/risk/decision"}); err != nil || res.Outcome != "DENY" || res.Version != "" {
		t.Errorf("no bundle: %+v %v", res, err)
	}
}

// startOPA runs the opa binary that DASTUR_TEST_OPA names, or the one on the
// PATH, as a server that serves dir, and returns its address. It skips the
// test when there is no binary. With bundle, dir is loaded as a bundle, so
// its .manifest gives the revision.
func startOPA(t *testing.T, dir string, bundle bool) string {
	t.Helper()
	bin := os.Getenv("DASTUR_TEST_OPA")
	if bin == "" {
		found, err := exec.LookPath("opa")
		if err != nil {
			t.Skip("no opa binary: set DASTUR_TEST_OPA or put opa on the PATH")
		}
		bin = found
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	address := l.Addr().String()
	l.Close()
	args := []string{"run", "--server", "--addr", address, "--log-level", "error"}
	if bundle {
		args = append(args, "--bundle")
	}
	cmd := exec.Command(bin, append(args, dir)...)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	for i := 0; ; i++ {
		resp, err := http.Get("http://" + address + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		if i > 100 {
			t.Fatal("opa did not start")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return address
}
