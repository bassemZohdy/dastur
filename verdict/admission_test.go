package verdict

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/config"
)

const admissionRules = `    - {id: no-privileged, when: 'input.operation != "DELETE" && input.object.spec.containers.exists(c, has(c.securityContext) && c.securityContext.privileged == true)', then: {outcome: DENY, reason: A container may not run privileged}}
    - {id: rest, when: 'true', then: {outcome: ALLOW}}`

// admissionReview is a recorded-shape AdmissionReview v1 for a Deployment.
func admissionRequest(uid, operation string, privileged, dryRun bool) map[string]any {
	return map[string]any{
		"apiVersion": "admission.k8s.io/v1", "kind": "AdmissionReview",
		"request": map[string]any{
			"uid":      uid,
			"kind":     map[string]any{"group": "apps", "version": "v1", "kind": "Deployment"},
			"resource": map[string]any{"group": "apps", "version": "v1", "resource": "deployments"},
			"name":     "web", "namespace": "shop", "operation": operation,
			"userInfo": map[string]any{"username": "alice", "groups": []any{"platform"}},
			"object": map[string]any{"spec": map[string]any{"containers": []any{
				map[string]any{"name": "web", "securityContext": map[string]any{"privileged": privileged}}}}},
			"dryRun": dryRun,
		},
	}
}

func admissionResponse(m map[string]any) map[string]any {
	r, _ := m["response"].(map[string]any)
	return r
}

// FEAT-011.3, ADR-042: the API server asks before it stores an object, and
// gets allowed or denied from the policy mapped to the resource.
func TestAdmissionWebhook(t *testing.T) {
	const key = "apiserver-key-0123456789abcdef"
	rt, src, sink := start(t, "DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_ADMISSION=true", "DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICY=pod-guard",
		"DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICIES=deployments.apps=deploy-guard, deployments.apps/scale=scale-guard, pods=gone, jobs.batch=only-shadow, cronjobs.batch=broken",
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+key)
	src.Set(buildBundle(t,
		adapterPolicy(t, "pod-guard", "enforce", `    - {id: nobody, when: 'false', then: {outcome: ALLOW}}`),
		adapterPolicy(t, "deploy-guard", "enforce", admissionRules),
		adapterPolicy(t, "scale-guard", "advisory", admissionRules),
		adapterPolicy(t, "only-shadow", "shadow", admissionRules),
		behaviorPolicy(t, "broken", "enforce", "error")))
	rt.SyncOnce(context.Background())
	url := "http://" + rt.Addr(InterfaceHTTP) + admissionReview
	ask := func(body any) (int, map[string]any) {
		t.Helper()
		s, m, _ := httpDo(t, "POST", url, key, body)
		return s, m
	}
	with := func(body map[string]any, f func(req map[string]any)) map[string]any {
		f(body["request"].(map[string]any))
		return body
	}

	// Allow: the uid, apiVersion and kind are written back, with no patch.
	s, m := ask(admissionRequest("u-1", "CREATE", false, false))
	resp := admissionResponse(m)
	if s != 200 || m["apiVersion"] != "admission.k8s.io/v1" || m["kind"] != "AdmissionReview" || resp["uid"] != "u-1" || resp["allowed"] != true || resp["status"] != nil || resp["patch"] != nil || resp["warnings"] != nil {
		t.Fatalf("allow: %d %v", s, m)
	}
	// Deny: HTTP 200, the refusal is in the response, with the reason.
	s, m = ask(admissionRequest("u-2", "CREATE", true, false))
	resp = admissionResponse(m)
	st, _ := resp["status"].(map[string]any)
	if s != 200 || resp["uid"] != "u-2" || resp["allowed"] != false || st["code"] != float64(403) || st["message"] != "A container may not run privileged" || st["status"] != "Failure" {
		t.Errorf("deny: %d %v", s, m)
	}
	// A subresource key wins over the resource; advisory allows with a warning.
	s, m = ask(with(admissionRequest("u-3", "UPDATE", true, false), func(r map[string]any) { r["subResource"] = "scale" }))
	resp = admissionResponse(m)
	if w, _ := resp["warnings"].([]any); s != 200 || resp["allowed"] != true || len(w) != 1 || w[0] != "advice: A container may not run privileged" {
		t.Errorf("advisory: %d %v", s, m)
	}
	// A subresource with no key of its own uses the policy of its resource.
	s, m = ask(with(admissionRequest("u-4", "UPDATE", true, false), func(r map[string]any) { r["subResource"] = "status" }))
	if admissionResponse(m)["allowed"] != false {
		t.Errorf("subresource falls back to the resource: %d %v", s, m)
	}
	// A resource the map does not name goes to the default policy.
	s, m = ask(with(admissionRequest("u-5", "CREATE", false, false), func(r map[string]any) {
		r["resource"] = map[string]any{"group": "", "version": "v1", "resource": "configmaps"}
	}))
	if admissionResponse(m)["allowed"] != false || admissionResponse(m)["status"].(map[string]any)["message"] != "Nothing allows this" {
		t.Errorf("default policy: %d %v", s, m)
	}
	// A policy that only has a shadow version: allowed, and no warning.
	s, m = ask(with(admissionRequest("u-6", "CREATE", false, false), func(r map[string]any) {
		r["resource"] = map[string]any{"group": "batch", "version": "v1", "resource": "jobs"}
	}))
	if resp = admissionResponse(m); s != 200 || resp["allowed"] != true || resp["warnings"] != nil {
		t.Errorf("shadow only: %d %v", s, m)
	}
	// INDETERMINATE is an HTTP error with the error model, never an allow.
	s, m = ask(with(admissionRequest("u-7", "CREATE", false, false), func(r map[string]any) {
		r["resource"] = map[string]any{"group": "batch", "version": "v1", "resource": "cronjobs"}
	}))
	if s != 500 || errCode(m) != "INDETERMINATE" || m["response"] != nil {
		t.Errorf("indeterminate: %d %v", s, m)
	}
	// Dry run: the same answer, and the record says so.
	if s, m = ask(admissionRequest("u-8", "CREATE", true, true)); s != 200 || admissionResponse(m)["allowed"] != false {
		t.Errorf("dry run: %d %v", s, m)
	}

	// What cannot be answered is an error, not an AdmissionReview.
	v1beta := admissionRequest("u-9", "CREATE", false, false)
	v1beta["apiVersion"] = "admission.k8s.io/v1beta1"
	for name, tc := range map[string]struct {
		body any
		code string
	}{
		"another version": {v1beta, "MALFORMED_REQUEST"},
		"no request":      {map[string]any{"apiVersion": "admission.k8s.io/v1", "kind": "AdmissionReview"}, "MALFORMED_REQUEST"},
		"no uid":          {with(admissionRequest("", "CREATE", false, false), func(map[string]any) {}), "MALFORMED_REQUEST"},
		"a resource whose policy is absent": {with(admissionRequest("u-10", "CREATE", false, false), func(r map[string]any) {
			r["resource"] = map[string]any{"group": "", "version": "v1", "resource": "pods"}
		}), "POLICY_NOT_FOUND"},
	} {
		if s, m := ask(tc.body); s == 200 || errCode(m) != tc.code {
			t.Errorf("%s: %d %v", name, s, m)
		}
	}
	// The listener's authentication applies to the adapter.
	if s, _, _ := httpDo(t, "POST", url, "", admissionRequest("u-11", "CREATE", false, false)); s != 401 {
		t.Errorf("without the key: %d", s)
	}
	if s, _, _ := httpDo(t, "GET", url, key, nil); s != 405 {
		t.Errorf("GET: %d", s)
	}

	shut, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Shutdown(shut)
	var dry, any1 int
	for _, r := range sink.Records() {
		if r.Interface != InterfaceAdmission {
			t.Errorf("interface of a record: %+v", r)
		}
		if r.Input["uid"] != nil {
			t.Errorf("uid must not reach the policy: %v", r.Input)
		}
		if r.DryRun {
			dry++
		}
		any1++
	}
	if dry != 1 || any1 == 0 {
		t.Errorf("records: %d dry-run of %d", dry, any1)
	}

	// With the flag off the route does not exist.
	off, _, _ := start(t)
	if s, m, _ := httpDo(t, "POST", "http://"+off.Addr(InterfaceHTTP)+admissionReview, "", admissionRequest("u", "CREATE", false, false)); s != 404 {
		t.Errorf("flag off: %d %v", s, m)
	}
}

// The behavior settings are platform configuration: deny, and allow with a
// warning, instead of the HTTP error.
func TestAdmissionBehavior(t *testing.T) {
	for _, tc := range []struct {
		setting string
		allowed bool
	}{{"deny", false}, {"allow-with-warning", true}} {
		rt, src, _ := start(t, "DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_ADMISSION=true", "DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICY=broken",
			"DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_BEHAVIOR_ON_INDETERMINATE="+tc.setting)
		src.Set(buildBundle(t, behaviorPolicy(t, "broken", "enforce", "error")))
		rt.SyncOnce(context.Background())
		s, m, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+admissionReview, "", admissionRequest("u", "CREATE", false, false))
		resp := admissionResponse(m)
		if s != 200 || resp["allowed"] != tc.allowed || (tc.allowed && resp["warnings"] == nil) || (!tc.allowed && resp["status"] == nil) {
			t.Errorf("%s: %d %v", tc.setting, s, m)
		}
	}
}

// The authentication of the endpoint is the listener's: mtls is recommended,
// and a client without a certificate does not reach the route.
func TestAdmissionMTLS(t *testing.T) {
	serverCA, clientCA := newCA(t, "server-ca"), newCA(t, "client-ca")
	rt, src, sink := start(t, append(mtlsEnv(serverCA, clientCA), "DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_ADMISSION=true", "DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICY=deploy-guard")...)
	src.Set(buildBundle(t, adapterPolicy(t, "deploy-guard", "enforce", admissionRules)))
	rt.SyncOnce(context.Background())
	url := "https://" + rt.Addr(InterfaceHTTP) + admissionReview
	_, _, good := clientCA.issue("kube-apiserver", false)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsClient(serverCA)}}
	if resp, err := client.Post(url, "application/json", strings.NewReader(`{}`)); err == nil {
		resp.Body.Close()
		t.Errorf("without a certificate the request was answered with %d", resp.StatusCode)
	}
	client = &http.Client{Transport: &http.Transport{TLSClientConfig: tlsClient(serverCA, good)}}
	defer client.CloseIdleConnections()
	s, m, _ := httpDoWith(t, client, "POST", url, "", admissionRequest("u", "CREATE", true, false))
	if resp := admissionResponse(m); s != 200 || resp["allowed"] != false {
		t.Errorf("with a certificate: %d %v", s, m)
	}
	if recs := waitRecords(sink, 1); len(recs) != 1 || recs[0].Caller != "mtls:kube-apiserver" {
		t.Errorf("the record names the certificate: %+v", recs)
	}
}

func TestAdmissionNeedsAPolicy(t *testing.T) {
	_, err := config.Load(config.Verdict, config.Source{Env: []string{"DASTUR_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest", allowUnsignedFixtures,
		"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_ADMISSION=true"}})
	if err == nil || !strings.Contains(err.Error(), "adapters.admission needs a default policy") {
		t.Errorf("got %v", err)
	}
}

// FEAT-011.4: request vectors for the admission adapter. Each vector is a
// hand-built AdmissionReview v1 request and the answer spec/admission.md
// gives for it.

const admissionVectorKey = "vector-key-0123456789abcdef"

var admissionAuthEnv = []string{
	"DASTUR_VERDICT_INTERFACES_HTTP_ADAPTERS_ADMISSION=true",
	"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=" + admissionVectorKey,
}

// admissionKinds maps the resource of a vector to the policy that answers.
const admissionKinds = "deployments.apps=deploy-guard, deployments.apps/scale=scale-guard, pods=pod-guard, pods/exec=exec-guard, " +
	"jobs.batch=only-shadow, cronjobs.batch=indet, widgets.example.com=escalated, gadgets.example.com=na, things.example.com=step-up, " +
	"notes.example.com=adv-indet, flags.example.com=flag, ghosts=gone"

func admissionBundle(t *testing.T) []byte {
	t.Helper()
	na := adapterPolicy(t, "na", "enforce", `    - {id: never, when: 'false', then: {outcome: ALLOW}}`)
	na["default"] = "none"
	stepUp := adapterPolicy(t, "step-up", "enforce", `    - {id: step, when: 'true', then: {outcome: STEP_UP, reason: Authenticate again}}`)
	stepUp["outcomeType"] = map[string]any{"kind": "enum", "values": []any{"ALLOW", "DENY", "STEP_UP"}, "closed": "DENY", "open": "ALLOW"}
	flag := adapterPolicy(t, "flag", "enforce", `    - {id: create, when: 'true', then: {outcomeExpr: 'input.operation == "CREATE"'}}`)
	flag["default"], flag["onIndeterminate"] = "none", "error"
	flag["body"] = map[string]any{"id": "create", "when": "true", "then": map[string]any{"outcomeExpr": `input.operation == "CREATE"`}}
	flag["outcomeType"] = map[string]any{"kind": "value", "schema": map[string]any{"type": "boolean"}}
	return buildBundle(t,
		adapterPolicy(t, "default-guard", "enforce", `    - {id: nobody, when: 'false', then: {outcome: ALLOW}}`),
		adapterPolicy(t, "deploy-guard", "enforce", admissionRules),
		adapterPolicy(t, "scale-guard", "advisory", admissionRules),
		adapterPolicy(t, "pod-guard", "enforce", `    - {id: all, when: 'true', then: {outcome: ALLOW}}`),
		adapterPolicy(t, "exec-guard", "enforce", `    - {id: no-exec, when: 'true', then: {outcome: DENY, reason: Exec is not allowed}}`),
		adapterPolicy(t, "only-shadow", "shadow", admissionRules),
		behaviorPolicy(t, "indet", "enforce", "error"),
		behaviorPolicy(t, "escalated", "enforce", "escalate"),
		behaviorPolicy(t, "adv-indet", "advisory", "error"),
		na, stepUp, flag)
}

// vector builds a v1 request for a resource and mutates it.
func vector(uid, operation, group, resource string, mutate ...func(req map[string]any)) map[string]any {
	body := admissionRequest(uid, operation, false, false)
	req := body["request"].(map[string]any)
	req["resource"] = map[string]any{"group": group, "version": "v1", "resource": resource}
	for _, m := range mutate {
		m(req)
	}
	return body
}

func privileged(req map[string]any) {
	req["object"] = map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "web", "securityContext": map[string]any{"privileged": true}}}}}
}
func sub(name string) func(map[string]any) {
	return func(req map[string]any) { req["subResource"] = name }
}

type admissionWant struct {
	status   int
	allowed  bool
	message  string // exact status message of a deny; "" for none
	warnings []string
	errCode  string // an HTTP error instead of an AdmissionReview
}

func checkAdmission(t *testing.T, name string, body map[string]any, s int, m map[string]any, w admissionWant) {
	t.Helper()
	if s != w.status {
		t.Errorf("%s: HTTP %d, want %d: %v", name, s, w.status, m)
		return
	}
	if w.errCode != "" {
		if errCode(m) != w.errCode || m["response"] != nil {
			t.Errorf("%s: error %q, want %q: %v", name, errCode(m), w.errCode, m)
		}
		return
	}
	req, _ := body["request"].(map[string]any)
	resp := admissionResponse(m)
	if m["apiVersion"] != body["apiVersion"] || m["kind"] != body["kind"] || resp["uid"] != req["uid"] {
		t.Errorf("%s: uid, apiVersion and kind are not echoed: %v", name, m)
	}
	if resp["patch"] != nil || resp["patchType"] != nil {
		t.Errorf("%s: the adapter never patches: %v", name, resp)
	}
	if resp["allowed"] != w.allowed {
		t.Errorf("%s: allowed %v, want %v: %v", name, resp["allowed"], w.allowed, m)
	}
	st, _ := resp["status"].(map[string]any)
	if w.allowed {
		if st != nil {
			t.Errorf("%s: an allow has no status: %v", name, resp)
		}
	} else if st["code"] != float64(403) || st["message"] != w.message || st["status"] != "Failure" {
		t.Errorf("%s: status %v, want 403 %q", name, st, w.message)
	}
	got, _ := resp["warnings"].([]any)
	if len(got) != len(w.warnings) {
		t.Errorf("%s: warnings %v, want prefixes %v", name, got, w.warnings)
		return
	}
	for i, x := range got {
		if g, _ := x.(string); !strings.HasPrefix(g, w.warnings[i]) {
			t.Errorf("%s: warning %q, want prefix %q", name, g, w.warnings[i])
		}
	}
}

func admissionURL(rt *Runtime) string { return "http://" + rt.Addr(InterfaceHTTP) + admissionReview }

func startAdmission(t *testing.T, platform ...string) *Runtime {
	t.Helper()
	env := append(append([]string{}, admissionAuthEnv...), "DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICY=default-guard",
		"DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICIES="+admissionKinds)
	rt, src, _ := start(t, append(env, platform...)...)
	src.Set(admissionBundle(t))
	if res, err := rt.SyncOnce(context.Background()); err != nil {
		t.Fatalf("bundle: %s %v", res, err)
	}
	return rt
}

// The mapping tables of spec/admission.md, one vector per row, with the
// defaults of the adapter (onShadowOnly allow, onIndeterminate and
// onEscalate error).
func TestAdmissionVectorsMapping(t *testing.T) {
	rt := startAdmission(t)
	vectors := []struct {
		name string
		body map[string]any
		want admissionWant
	}{
		{"FIRED open decision is allowed", vector("v1", "CREATE", "apps", "deployments"), admissionWant{status: 200, allowed: true}},
		{"FIRED other outcome is a 403 with the reason", vector("v2", "CREATE", "apps", "deployments", privileged),
			admissionWant{status: 200, message: "A container may not run privileged"}},
		{"NOT_APPLICABLE is a 403", vector("v3", "CREATE", "example.com", "gadgets"),
			admissionWant{status: 200, message: "No rule of the policy applies"}},
		{"FIRED with the value true is allowed", vector("v3a", "CREATE", "example.com", "flags"), admissionWant{status: 200, allowed: true}},
		{"FIRED with the value false is a 403", vector("v3b", "UPDATE", "example.com", "flags"), admissionWant{status: 200, message: "The policy refused this request"}},
		{"a third decision is a deny, with the reason", vector("v4", "CREATE", "example.com", "things"),
			admissionWant{status: 200, message: "Authenticate again"}},
		{"advisory that would allow warns", vector("v5", "UPDATE", "apps", "deployments", sub("scale")),
			admissionWant{status: 200, allowed: true, warnings: []string{"advice: "}}},
		{"advisory that would deny warns with its reason", vector("v6", "UPDATE", "apps", "deployments", sub("scale"), privileged),
			admissionWant{status: 200, allowed: true, warnings: []string{"advice: A container may not run privileged"}}},
		{"advisory never blocks, even when it cannot decide", vector("v7", "CREATE", "example.com", "notes"),
			admissionWant{status: 200, allowed: true, warnings: []string{"advice: "}}},
		{"shadow-only defaults to allow, and the answer is not in the response", vector("v8", "CREATE", "batch", "jobs", privileged),
			admissionWant{status: 200, allowed: true}},
		{"INDETERMINATE defaults to an HTTP error", vector("v9", "CREATE", "batch", "cronjobs"), admissionWant{status: 500, errCode: "INDETERMINATE"}},
		{"ESCALATE defaults to an HTTP error", vector("v10", "CREATE", "example.com", "widgets"), admissionWant{status: 500, errCode: "ESCALATE"}},
		{"DELETE has no object and is answered", vector("v11", "DELETE", "apps", "deployments", func(r map[string]any) { delete(r, "object") }),
			admissionWant{status: 200, allowed: true}},
		{"dry run gets the same answer as any other request", vector("v12", "CREATE", "apps", "deployments", privileged, func(r map[string]any) { r["dryRun"] = true }),
			admissionWant{status: 200, message: "A container may not run privileged"}},
		{"dry run that allows", vector("v13", "CREATE", "apps", "deployments", func(r map[string]any) { r["dryRun"] = true }),
			admissionWant{status: 200, allowed: true}},
		{"a resource version does not matter, a key has none", vector("v14", "CREATE", "apps", "deployments", func(r map[string]any) {
			r["resource"] = map[string]any{"group": "apps", "version": "v1beta2", "resource": "deployments"}
		}), admissionWant{status: 200, allowed: true}},
	}
	for _, v := range vectors {
		s, m, _ := httpDo(t, "POST", admissionURL(rt), admissionVectorKey, v.body)
		checkAdmission(t, v.name, v.body, s, m, v.want)
	}
}

// The order of the keys: resource/subresource, then resource, then the default.
func TestAdmissionVectorsRouting(t *testing.T) {
	rt := startAdmission(t)
	vectors := []struct {
		name string
		body map[string]any
		want admissionWant
	}{
		{"a subresource key beats the resource key", vector("r1", "CONNECT", "", "pods", sub("exec")), admissionWant{status: 200, message: "Exec is not allowed"}},
		{"the resource key answers without a subresource", vector("r2", "CREATE", "", "pods"), admissionWant{status: 200, allowed: true}},
		{"a subresource with no key uses its resource", vector("r3", "CREATE", "", "pods", sub("log")), admissionWant{status: 200, allowed: true}},
		{"a subresource key of the group form", vector("r4", "UPDATE", "apps", "deployments", sub("scale"), privileged), admissionWant{status: 200, allowed: true, warnings: []string{"advice: "}}},
		{"an empty subResource is no subresource", vector("r5", "UPDATE", "apps", "deployments", sub(""), privileged), admissionWant{status: 200, message: "A container may not run privileged"}},
		{"the resource key beats the default", vector("r6", "CREATE", "apps", "deployments"), admissionWant{status: 200, allowed: true}},
		{"a resource nobody names goes to the default", vector("r7", "CREATE", "", "configmaps"), admissionWant{status: 200, message: "Nothing allows this"}},
		{"a core key does not match a named group", vector("r8", "CREATE", "other.io", "pods"), admissionWant{status: 200, message: "Nothing allows this"}},
		{"a subresource of an unnamed resource goes to the default", vector("r9", "CREATE", "", "configmaps", sub("exec")), admissionWant{status: 200, message: "Nothing allows this"}},
		{"a key that names a policy not in the bundle", vector("r10", "CREATE", "", "ghosts"), admissionWant{status: 404, errCode: "POLICY_NOT_FOUND"}},
	}
	for _, v := range vectors {
		s, m, _ := httpDo(t, "POST", admissionURL(rt), admissionVectorKey, v.body)
		checkAdmission(t, v.name, v.body, s, m, v.want)
	}
}

// Shadow-only, INDETERMINATE and ESCALATE under each value of their setting,
// set in platform configuration.
func TestAdmissionVectorsBehaviorSettings(t *testing.T) {
	const prefix = "DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_BEHAVIOR_"
	cases := []struct {
		setting, value string
		body           map[string]any
		want           admissionWant
	}{
		{"ON_SHADOW_ONLY", "allow", vector("s1", "CREATE", "batch", "jobs"), admissionWant{status: 200, allowed: true}},
		{"ON_SHADOW_ONLY", "deny", vector("s2", "CREATE", "batch", "jobs"), admissionWant{status: 200, message: "The policy has only a shadow version"}},
		{"ON_SHADOW_ONLY", "error", vector("s3", "CREATE", "batch", "jobs"), admissionWant{status: 500, errCode: "INTERNAL"}},
		{"ON_INDETERMINATE", "error", vector("i1", "CREATE", "batch", "cronjobs"), admissionWant{status: 500, errCode: "INDETERMINATE"}},
		{"ON_INDETERMINATE", "deny", vector("i2", "CREATE", "batch", "cronjobs"), admissionWant{status: 200, message: "A rule could not be evaluated"}},
		{"ON_INDETERMINATE", "allow-with-warning", vector("i3", "CREATE", "batch", "cronjobs"), admissionWant{status: 200, allowed: true, warnings: []string{"warning: "}}},
		{"ON_ESCALATE", "error", vector("e1", "CREATE", "example.com", "widgets"), admissionWant{status: 500, errCode: "ESCALATE"}},
		{"ON_ESCALATE", "deny", vector("e2", "CREATE", "example.com", "widgets"), admissionWant{status: 200, message: "The policy could not be evaluated and asks for the decision to be escalated"}},
		{"ON_ESCALATE", "allow-with-warning", vector("e3", "CREATE", "example.com", "widgets"), admissionWant{status: 200, allowed: true, warnings: []string{"warning: "}}},
		// The settings do not apply to an advisory policy, which never blocks.
		{"ON_INDETERMINATE", "deny", vector("a1", "CREATE", "example.com", "notes"), admissionWant{status: 200, allowed: true, warnings: []string{"advice: "}}},
	}
	for _, tc := range cases {
		rt := startAdmission(t, prefix+tc.setting+"="+tc.value)
		s, m, _ := httpDo(t, "POST", admissionURL(rt), admissionVectorKey, tc.body)
		checkAdmission(t, tc.setting+"="+tc.value, tc.body, s, m, tc.want)
	}
}

// The layers: the bundle (the adapters.admission member of the policy that
// answers) overrides the default, and platform configuration overrides the
// bundle. Another adapter's member does not apply.
func TestAdmissionVectorsBundleLayer(t *testing.T) {
	policies := func(t *testing.T, member map[string]any) []byte {
		t.Helper()
		shadow := behaviorPolicy(t, "only-shadow", "shadow", "error")
		indet := behaviorPolicy(t, "indet", "enforce", "error")
		esc := behaviorPolicy(t, "escalated", "enforce", "escalate")
		for _, d := range []map[string]any{shadow, indet, esc} {
			d["adapters"] = member
		}
		return buildBundle(t, shadow, indet, esc, adapterPolicy(t, "default-guard", "enforce", admissionRules))
	}
	routes := "jobs.batch=only-shadow, cronjobs.batch=indet, widgets.example.com=escalated"
	deny := map[string]any{"admission": map[string]any{"onShadowOnly": "deny", "onIndeterminate": "deny", "onEscalate": "deny"}}
	allowing := map[string]any{"admission": map[string]any{"onShadowOnly": "error", "onIndeterminate": "allow-with-warning", "onEscalate": "allow-with-warning"}}
	other := map[string]any{"authzen": map[string]any{"onShadowOnly": "allow", "onIndeterminate": "allow-with-warning", "onEscalate": "allow-with-warning"}}
	const prefix = "DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_BEHAVIOR_"
	shadowReq := func(uid string) map[string]any { return vector(uid, "CREATE", "batch", "jobs") }
	indetReq := func(uid string) map[string]any { return vector(uid, "CREATE", "batch", "cronjobs") }
	escReq := func(uid string) map[string]any { return vector(uid, "CREATE", "example.com", "widgets") }
	denied := func(msg string) admissionWant { return admissionWant{status: 200, message: msg} }
	warned := admissionWant{status: 200, allowed: true, warnings: []string{"warning: "}}
	for _, tc := range []struct {
		name     string
		member   map[string]any
		platform []string
		want     [3]admissionWant // shadow-only, INDETERMINATE, ESCALATE
	}{
		{"the bundle overrides the default", deny, nil, [3]admissionWant{
			denied("The policy has only a shadow version"), denied("A rule could not be evaluated"), denied("The policy could not be evaluated and asks for the decision to be escalated")}},
		{"the bundle sets allow-with-warning and error", allowing, nil, [3]admissionWant{{status: 500, errCode: "INTERNAL"}, warned, warned}},
		{"platform configuration overrides the bundle", deny, []string{prefix + "ON_SHADOW_ONLY=allow", prefix + "ON_INDETERMINATE=allow-with-warning", prefix + "ON_ESCALATE=error"},
			[3]admissionWant{{status: 200, allowed: true}, warned, {status: 500, errCode: "ESCALATE"}}},
		{"a setting the platform leaves unset comes from the bundle", deny, []string{prefix + "ON_ESCALATE=error"},
			[3]admissionWant{denied("The policy has only a shadow version"), denied("A rule could not be evaluated"), {status: 500, errCode: "ESCALATE"}}},
		{"another adapter's member is not used", other, nil, [3]admissionWant{{status: 200, allowed: true}, {status: 500, errCode: "INDETERMINATE"}, {status: 500, errCode: "ESCALATE"}}},
	} {
		env := append(append([]string{}, admissionAuthEnv...), "DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICY=default-guard",
			"DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICIES="+routes)
		rt, src, _ := start(t, append(env, tc.platform...)...)
		src.Set(policies(t, tc.member))
		rt.SyncOnce(context.Background())
		for i, body := range []map[string]any{shadowReq("b1"), indetReq("b2"), escReq("b3")} {
			s, m, _ := httpDo(t, "POST", admissionURL(rt), admissionVectorKey, body)
			checkAdmission(t, tc.name+" #"+string(rune('1'+i)), body, s, m, tc.want[i])
		}
	}
}

// What cannot be answered is an HTTP error and never an AdmissionReview.
func TestAdmissionVectorsFailures(t *testing.T) {
	rt := startAdmission(t)
	with := func(f func(top, req map[string]any)) map[string]any {
		b := vector("f", "CREATE", "apps", "deployments")
		f(b, b["request"].(map[string]any))
		return b
	}
	bad := admissionWant{status: 400, errCode: "MALFORMED_REQUEST"}
	for _, tc := range []struct {
		name string
		body any
		want admissionWant
	}{
		{"v1beta1", with(func(top, _ map[string]any) { top["apiVersion"] = "admission.k8s.io/v1beta1" }), bad},
		{"no apiVersion", with(func(top, _ map[string]any) { delete(top, "apiVersion") }), bad},
		{"wrong kind", with(func(top, _ map[string]any) { top["kind"] = "SubjectAccessReview" }), bad},
		{"no request", with(func(top, _ map[string]any) { delete(top, "request") }), bad},
		{"request is not an object", with(func(top, _ map[string]any) { top["request"] = "x" }), bad},
		{"missing uid", with(func(_, req map[string]any) { delete(req, "uid") }), bad},
		{"empty uid", with(func(_, req map[string]any) { req["uid"] = "" }), bad},
		{"uid is not a string", with(func(_, req map[string]any) { req["uid"] = 7 }), bad},
		{"no resource", with(func(_, req map[string]any) { delete(req, "resource") }), bad},
		{"no operation", with(func(_, req map[string]any) { delete(req, "operation") }), bad},
		{"malformed JSON", []byte(`{"apiVersion": "admission.k8s.io/v1", `), bad},
		{"not an object", []byte(`[1, 2]`), bad},
		{"empty body", []byte(``), bad},
		{"unknown policy", vector("f2", "CREATE", "", "ghosts"), admissionWant{status: 404, errCode: "POLICY_NOT_FOUND"}},
	} {
		s, m, _ := httpDo(t, "POST", admissionURL(rt), admissionVectorKey, tc.body)
		if b, ok := tc.body.(map[string]any); ok {
			checkAdmission(t, tc.name, b, s, m, tc.want)
		} else if s != tc.want.status || errCode(m) != tc.want.errCode {
			t.Errorf("%s: %d %v", tc.name, s, m)
		}
	}
	for _, method := range []string{"GET", "PUT", "DELETE", "PATCH"} {
		if s, m, _ := httpDo(t, method, admissionURL(rt), admissionVectorKey, nil); s != 405 {
			t.Errorf("%s: %d %v", method, s, m)
		}
	}
	if s, _, _ := httpDo(t, "POST", admissionURL(rt), "", vector("f3", "CREATE", "apps", "deployments")); s != 401 {
		t.Errorf("without the key: %d", s)
	}
}

// The size limit is the listener's.
func TestAdmissionVectorsOversized(t *testing.T) {
	rt := startAdmission(t, "DASTUR_VERDICT_INTERFACES_HTTP_MAX_REQUEST_BYTES=2048")
	big := vector("o1", "CREATE", "apps", "deployments", func(req map[string]any) {
		req["object"] = map[string]any{"data": strings.Repeat("x", 4096)}
	})
	if s, m, _ := httpDo(t, "POST", admissionURL(rt), admissionVectorKey, big); s != 413 || errCode(m) != "REQUEST_TOO_LARGE" {
		t.Errorf("oversized: %d %v", s, m)
	}
	small := vector("o2", "CREATE", "apps", "deployments")
	s, m, _ := httpDo(t, "POST", admissionURL(rt), admissionVectorKey, small)
	checkAdmission(t, "within the limit", small, s, m, admissionWant{status: 200, allowed: true})
}

// The input of the policy is the AdmissionRequest fields and no others, and
// the record of a dry run says so.
func TestAdmissionVectorsInput(t *testing.T) {
	env := append(append([]string{}, admissionAuthEnv...), "DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICY=default-guard",
		"DASTUR_VERDICT_INTERFACES_HTTP_ADMISSION_POLICIES=deployments.apps=deploy-guard")
	rt, src, sink := start(t, env...)
	src.Set(admissionBundle(t))
	if res, err := rt.SyncOnce(context.Background()); err != nil {
		t.Fatalf("bundle: %s %v", res, err)
	}
	full := vector("in-1", "UPDATE", "apps", "deployments", sub("status"), func(r map[string]any) {
		r["oldObject"] = map[string]any{"spec": map[string]any{"containers": []any{}}}
		r["options"] = map[string]any{"apiVersion": "meta.k8s.io/v1", "kind": "UpdateOptions"}
		r["requestKind"] = map[string]any{"group": "apps", "version": "v1beta1", "kind": "Deployment"}
		r["userInfo"] = map[string]any{"username": "alice", "uid": "9a1c", "groups": []any{"platform"}, "extra": map[string]any{"k": []any{"v"}}}
		r["dryRun"] = true
	})
	bare := vector("in-2", "DELETE", "apps", "deployments", func(r map[string]any) {
		delete(r, "object")
		delete(r, "dryRun")
		r["namespace"] = ""
		r["subResource"] = ""
	})
	for _, b := range []map[string]any{full, bare} {
		if s, m, _ := httpDo(t, "POST", admissionURL(rt), admissionVectorKey, b); s != 200 {
			t.Fatalf("%v: %d %v", b["request"].(map[string]any)["uid"], s, m)
		}
	}
	recs := waitRecords(sink, 2)
	if len(recs) != 2 {
		t.Fatalf("records: %d", len(recs))
	}
	for _, r := range recs {
		if r.Interface != InterfaceAdmission {
			t.Errorf("interface: %+v", r)
		}
		for _, banned := range []string{"uid", "requestKind"} {
			if _, has := r.Input[banned]; has {
				t.Errorf("%s must not reach the policy: %v", banned, r.Input)
			}
		}
		for k := range r.Input {
			ok := false
			for _, f := range admissionFields {
				ok = ok || k == f
			}
			if !ok {
				t.Errorf("field %q is not in the contract", k)
			}
		}
		switch r.Input["operation"] {
		case "UPDATE":
			for _, k := range []string{"kind", "resource", "subResource", "name", "namespace", "userInfo", "object", "oldObject", "dryRun", "options"} {
				if r.Input[k] == nil {
					t.Errorf("UPDATE: %s is missing: %v", k, r.Input)
				}
			}
			if !r.DryRun || r.Input["dryRun"] != true {
				t.Errorf("a dry run is recorded as one: %+v", r)
			}
		case "DELETE":
			for _, k := range []string{"object", "subResource", "namespace"} {
				if _, has := r.Input[k]; has {
					t.Errorf("DELETE: %s must be absent: %v", k, r.Input)
				}
			}
			if r.DryRun || r.Input["dryRun"] != false {
				t.Errorf("not a dry run: %+v", r)
			}
		default:
			t.Errorf("operation: %v", r.Input["operation"])
		}
	}
}

// The spelling of the setting value: spec/admission.md writes allowWithWarning,
// docs/adapter-behavior.md and the code write allow-with-warning.
func TestAdmissionVectorsSettingSpelling(t *testing.T) {
	if err := (AdapterBehavior{OnIndeterminate: BehaviorAllowWithWarning, OnEscalate: BehaviorAllowWithWarning}).Validate(); err != nil {
		t.Error(err)
	}
	if err := (AdapterBehavior{OnIndeterminate: "allowWithWarning"}).Validate(); err == nil {
		t.Log("allowWithWarning (the spelling of spec/admission.md) is now accepted")
	}
}
