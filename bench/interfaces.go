package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core/bundle"
	pb "github.com/bassemZohdy/dastur/spec/decisionpb"
	"github.com/bassemZohdy/dastur/verdict"
)

// The interfaces scenario measures every adapter of Verdict beside HTTP and
// gRPC (NFR-15, ADR-016 decision 5). Each case answers the same bench policy
// for the same transfer, with one caller, and every reply is checked for the
// decision, so a fast wrong answer does not count. The HTTP case is the
// reference: each row reports what its interface adds against it.

// ifaceCase is one interface under test.
type ifaceCase struct {
	name   string
	shape  string   // the input the policy reads, see shapedPolicy
	env    []string // enables the interface and names its policy
	socket string   // "http" or "grpc": that listener is a Unix domain socket
	open   func(rt *verdict.Runtime, sock string, n int) (caller, func(), error)
}

// interfaceCases lists the cases in the order of the report.
func interfaceCases() []ifaceCase {
	return []ifaceCase{
		{name: "http", shape: "plain", open: httpCase("/v1/decide", plainBody, `"outcome":"DENY"`, false)},
		{name: "grpc", shape: "plain", open: grpcCase(false)},
		{name: "http (unix socket)", shape: "plain", socket: "http", open: httpCase("/v1/decide", plainBody, `"outcome":"DENY"`, true)},
		{name: "grpc (unix socket)", shape: "plain", socket: "grpc", open: grpcCase(true)},
		{name: "authzen", shape: "context", env: []string{"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_AUTHZEN=true", "DASTUR_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICY=bench"},
			open: httpCase("/access/v1/evaluation", authzenBody, `"decision":false`, false)},
		{name: "guardrail", shape: "plain", env: []string{"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL=true", "DASTUR_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICY=bench"},
			open: httpCase("/guardrail/v1/check", guardrailBody, `"action":"block"`, false)},
		{name: "opa", shape: "plain", env: []string{"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_OPA=true", "DASTUR_VERDICT_INTERFACES_HTTP_OPA_POLICIES=bench=bench"},
			open: httpCase("/v1/data/bench", opaBody, `"result":"DENY"`, false)},
		{name: "admission", shape: "object", env: []string{"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_ADMISSION=true", "DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICY=bench"},
			open: httpCase("/admission/v1/review", admissionBody, `"allowed":false`, false)},
		{name: "ext_authz", shape: "strings", env: []string{"DASTUR_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true", "DASTUR_VERDICT_INTERFACES_GRPC_EXT_AUTHZ_POLICY=bench"},
			open: extAuthzCase},
	}
}

// transfer is the input every case carries, in the form its adapter gives it.
func transfer(n int) map[string]any {
	return map[string]any{"amount": 500, "tier": "standard", "country": fmt.Sprintf("c%d", n-1)}
}

func plainBody(n int) []byte { return RequestBody("cel@1", n) }

func marshal(v any) []byte {
	j, _ := json.Marshal(v)
	return j
}

func authzenBody(n int) []byte {
	return marshal(map[string]any{
		"subject": map[string]any{"type": "user", "id": "alice"}, "resource": map[string]any{"type": "transfer", "id": "t-1"},
		"action": map[string]any{"name": "send"}, "context": transfer(n),
	})
}

func guardrailBody(n int) []byte {
	in := transfer(n)
	in["stage"] = "input"
	return marshal(in)
}

func opaBody(n int) []byte { return marshal(map[string]any{"input": transfer(n)}) }

func admissionBody(n int) []byte {
	return marshal(map[string]any{"apiVersion": "admission.k8s.io/v1", "kind": "AdmissionReview", "request": map[string]any{
		"uid": "bench-1", "kind": map[string]any{"group": "dastur.example", "version": "v1", "kind": "Transfer"},
		"resource":  map[string]any{"group": "dastur.example", "version": "v1", "resource": "transfers"},
		"operation": "CREATE", "userInfo": map[string]any{"username": "alice"}, "object": transfer(n),
	}})
}

// shapedPolicy is the bench policy for the input of one adapter: the same
// rules as Policy, under the field that holds the transfer ("plain" is
// Policy itself). Only the last rule matches, as in Policy.
func shapedPolicy(shape string, n, version int) map[string]any {
	if shape == "plain" {
		return Policy("cel@1", n, version)
	}
	rules := make([]any, n)
	for i := range rules {
		rules[i] = map[string]any{"id": fmt.Sprintf("rule-%04d", i), "when": shapedWhen(shape, i), "then": map[string]any{"outcome": "DENY", "reason": "Matched the last rule"}}
	}
	return map[string]any{
		"id": "bench", "version": version, "description": fmt.Sprintf("Benchmark policy, %s input, %d rules, version %d", shape, n, version),
		"scope": map[string]any{"kind": "benchmark"}, "inputSchema": shapedSchema(shape), "language": "cel@1",
		"outcomeType": map[string]any{"kind": "enum", "values": []any{"ALLOW", "DENY"}, "closed": "DENY", "open": "ALLOW"},
		"body":        map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": rules},
		"default":     map[string]any{"outcome": "ALLOW"}, "onIndeterminate": "fail-closed", "mode": "enforce",
	}
}

// shapedWhen is the condition of rule i. The strings shape compares only
// strings, which is what an Envoy context extension carries.
func shapedWhen(shape string, i int) string {
	if shape == "strings" {
		return fmt.Sprintf(`(input.context.tier == "premium" && input.context.country == "x%d") || input.context.country == "c%d"`, i, i)
	}
	p := map[string]string{"context": "input.context.", "object": "input.object."}[shape]
	return fmt.Sprintf(`(%samount >= %d.0 && %stier == "premium") || %scountry == "c%d"`, p, 1000+i, p, p, i)
}

func shapedSchema(shape string) map[string]any {
	fields := map[string]any{"amount": map[string]any{"type": "number"}, "tier": map[string]any{"type": "string"}, "country": map[string]any{"type": "string"}}
	required := []any{"amount", "tier", "country"}
	if shape == "strings" {
		fields = map[string]any{"tier": map[string]any{"type": "string"}, "country": map[string]any{"type": "string"}}
		required = []any{"tier", "country"}
	}
	key := "context"
	if shape == "object" {
		key = "object"
	}
	return map[string]any{"type": "object", "required": []any{key}, "properties": map[string]any{
		key: map[string]any{"type": "object", "required": required, "properties": fields},
	}}
}

// postCaller sends body to path and reports an error unless the reply is a
// 200 that contains want.
func postCaller(tr *http.Transport, base, path string, body []byte, want string) caller {
	hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
	return func() error {
		resp, err := hc.Post(base+path, "application/json", bytes.NewReader(body))
		if err != nil {
			return err
		}
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), want) {
			return fmt.Errorf("status %d, want %s: %.200s", resp.StatusCode, want, raw)
		}
		return nil
	}
}

// unixTransport dials the Unix domain socket at sock for every connection.
func unixTransport(sock string) *http.Transport {
	return &http.Transport{MaxIdleConns: 1, MaxIdleConnsPerHost: 1, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}
}

// httpCase is an HTTP route of the interface, over TCP or over the socket.
func httpCase(path string, body func(int) []byte, want string, unix bool) func(*verdict.Runtime, string, int) (caller, func(), error) {
	return func(rt *verdict.Runtime, sock string, n int) (caller, func(), error) {
		if unix {
			tr := unixTransport(sock)
			return postCaller(tr, "http://unix", path, body(n), want), tr.CloseIdleConnections, nil
		}
		tr := &http.Transport{MaxIdleConns: 1, MaxIdleConnsPerHost: 1}
		return postCaller(tr, "http://"+rt.Addr(verdict.InterfaceHTTP), path, body(n), want), tr.CloseIdleConnections, nil
	}
}

// grpcCase is the decision service of the gRPC interface, over TCP or over
// the socket.
func grpcCase(unix bool) func(*verdict.Runtime, string, int) (caller, func(), error) {
	return func(rt *verdict.Runtime, sock string, n int) (caller, func(), error) {
		var req pb.DecideRequest
		if err := protojson.Unmarshal(RequestBody("cel@1", n), &req); err != nil {
			return nil, nil, err
		}
		target := rt.Addr(verdict.InterfaceGRPC)
		if unix {
			target = "unix:" + sock
		}
		conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return nil, nil, err
		}
		client := pb.NewDecisionServiceClient(conn)
		return func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			out, err := client.Decide(ctx, &req)
			if err != nil {
				return err
			}
			if out.GetOutcome().GetStringValue() != "DENY" {
				return fmt.Errorf("unexpected decision: %v", out)
			}
			return nil
		}, func() { conn.Close() }, nil
	}
}

// extAuthzCase is the Envoy check of the gRPC interface. A denial is a
// non-OK status in the reply.
func extAuthzCase(rt *verdict.Runtime, _ string, n int) (caller, func(), error) {
	conn, err := grpc.NewClient(rt.Addr(verdict.InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, nil, err
	}
	client := authv3.NewAuthorizationClient(conn)
	req := &authv3.CheckRequest{Attributes: &authv3.AttributeContext{
		Request:           &authv3.AttributeContext_Request{Http: &authv3.AttributeContext_HttpRequest{Method: "POST", Path: "/transfer", Host: "bench"}},
		ContextExtensions: map[string]string{"tier": "standard", "country": fmt.Sprintf("c%d", n-1)},
	}}
	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		resp, err := client.Check(ctx, req)
		if err != nil {
			return err
		}
		if resp.GetStatus().GetCode() == 0 {
			return fmt.Errorf("the check allowed the transfer")
		}
		return nil
	}, func() { conn.Close() }, nil
}

// InterfaceReport is what the interfaces scenario measured.
type InterfaceReport struct {
	Options Options
	Started time.Time
	Cases   []Endpoint // in the order of interfaceCases, for each size
}

// RunInterfaces runs every interface case, one caller each, for each size.
func RunInterfaces(o Options) (*InterfaceReport, error) {
	rep := &InterfaceReport{Options: o, Started: time.Now().UTC()}
	for _, n := range o.Sizes {
		for _, c := range interfaceCases() {
			o.progress("%s, %d rules", c.name, n)
			e, err := runInterfaceCase(c, n, o)
			if err != nil {
				return nil, fmt.Errorf("%s, %d rules: %w", c.name, n, err)
			}
			rep.Cases = append(rep.Cases, e)
		}
	}
	return rep, nil
}

// runInterfaceCase starts Verdict with the case's interface and measures one
// caller over the warm-up and the measured time.
func runInterfaceCase(c ifaceCase, n int, o Options) (Endpoint, error) {
	res := Endpoint{Interface: c.name, Rules: n, Concurrency: 1}
	dir, err := os.MkdirTemp("", "dastur-bench-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "verdict.sock")
	httpListen, grpcListen := "127.0.0.1:0", "127.0.0.1:0"
	env := []string{
		"DASTUR_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest", "DASTUR_VERDICT_SYNC_INTERVAL=1h", "DASTUR_VERDICT_SYNC_ALLOW_UNSIGNED=true",
		"DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true", "DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0",
	}
	switch c.socket {
	case "http":
		httpListen = "unix:" + sock
	case "grpc":
		grpcListen = "unix:" + sock
	}
	if c.socket != "" {
		env = append(env, "DASTUR_VERDICT_INTERFACES_SOCKET_MODE=0600")
	}
	env = append(env, "DASTUR_VERDICT_INTERFACES_HTTP_LISTEN="+httpListen, "DASTUR_VERDICT_INTERFACES_GRPC_LISTEN="+grpcListen)
	env = append(env, c.env...)
	cfg, err := config.Load(config.Verdict, config.Source{Env: env})
	if err != nil {
		return res, err
	}
	src := &verdict.MemorySource{}
	rt, err := verdict.New(cfg, verdict.Options{Source: src, Decisions: verdict.Discard{}, Log: io.Discard})
	if err != nil {
		return res, err
	}
	raw, _, err := bundle.Build("bench", []map[string]any{shapedPolicy(c.shape, n, 1)})
	if err != nil {
		return res, err
	}
	src.Set(raw)
	if err := rt.Start(context.Background()); err != nil {
		return res, err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rt.Shutdown(ctx)
	}()
	if _, err := rt.SyncOnce(context.Background()); err != nil {
		return res, err
	}
	call, done, err := c.open(rt, sock, n)
	if err != nil {
		return res, err
	}
	defer done()
	measure := func(d time.Duration, record bool) {
		for end := time.Now().Add(d); time.Now().Before(end); {
			t0 := time.Now()
			err := call()
			took := time.Since(t0)
			if record {
				res.Requests++
			}
			if err != nil {
				if record {
					res.Errors++
					if res.FirstError == "" {
						res.FirstError = err.Error()
					}
				}
				continue
			}
			if record {
				res.Latency = append(res.Latency, took)
			}
		}
	}
	measure(o.Warmup, false)
	runtime.GC()
	measure(o.Duration, true)
	res.Latency.sorted()
	return res, nil
}

// delta renders the difference of two latencies with its sign.
func delta(d time.Duration) string {
	if d < 0 {
		return "-" + dur(-d)
	}
	return "+" + dur(d)
}

// Markdown renders the table of the scenario. hardware names the machine.
func (r *InterfaceReport) Markdown(hardware string) string {
	var b strings.Builder
	o := r.Options
	fmt.Fprintf(&b, "Run on %s. %s. %s, %s/%s, GOMAXPROCS %d.\n\n", r.Started.Format("2006-01-02"), hardware, runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0))
	fmt.Fprintf(&b, "Settings: %s measured per case after %s of warm-up, one caller, every reply checked for the decision.\n\n", o.Duration, o.Warmup)
	b.WriteString("### Interfaces, one caller\n\n")
	b.WriteString("Every row answers the same policy for the same transfer. \"vs HTTP\" is the difference from the HTTP row of the same policy size: what the interface adds.\n\n")
	b.WriteString("| Interface | Rules | p50 | p99 | p99.9 | p50 vs HTTP | p99 vs HTTP | p99.9 vs HTTP | Requests | Errors |\n|---|---|---|---|---|---|---|---|---|---|\n")
	for _, e := range r.Cases {
		ref := r.reference(e.Rules)
		p50, p99, p999 := e.Latency.Percentile(50), e.Latency.Percentile(99), e.Latency.Percentile(99.9)
		d50, d99, d999 := delta(p50-ref.Latency.Percentile(50)), delta(p99-ref.Latency.Percentile(99)), delta(p999-ref.Latency.Percentile(99.9))
		if e.Interface == verdict.InterfaceHTTP {
			d50, d99, d999 = "reference", "reference", "reference"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s | %d |\n", e.Interface, count(float64(e.Rules)),
			dur(p50), dur(p99), dur(p999), d50, d99, d999, count(float64(e.Requests)), e.Errors)
	}
	for _, e := range r.Cases {
		if e.FirstError != "" {
			fmt.Fprintf(&b, "\nFirst error on %s with %d rules: `%s`\n", e.Interface, e.Rules, e.FirstError)
		}
	}
	return b.String()
}

// reference is the HTTP case of a policy size.
func (r *InterfaceReport) reference(n int) Endpoint {
	for _, e := range r.Cases {
		if e.Interface == verdict.InterfaceHTTP && e.Rules == n {
			return e
		}
	}
	return Endpoint{}
}
