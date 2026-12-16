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
