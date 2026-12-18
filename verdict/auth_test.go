package verdict

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/bassemZohdy/dastur/config"
	"github.com/bassemZohdy/dastur/core/authn/authntest"
	"github.com/bassemZohdy/dastur/core/conformance"
	pb "github.com/bassemZohdy/dastur/spec/decisionpb"
)

// testCA is a certificate authority made for one test.
type testCA struct {
	t    *testing.T
	dir  string
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	File string // the CA certificate, PEM
}

func newCA(t *testing.T, name string) *testCA {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	ca := &testCA{t: t, dir: t.TempDir(), cert: cert, key: key}
	ca.File = filepath.Join(ca.dir, "ca.pem")
	os.WriteFile(ca.File, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	return ca
}

// issue makes a certificate and returns the certificate and key files and
// the loaded pair. A server certificate is for 127.0.0.1.
func (ca *testCA) issue(name string, server bool) (certFile, keyFile string, pair tls.Certificate) {
	ca.t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if server {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		tmpl.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		ca.t.Fatal(err)
	}
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	certFile, keyFile = filepath.Join(ca.dir, name+".pem"), filepath.Join(ca.dir, name+".key")
	os.WriteFile(certFile, certPEM, 0o600)
	os.WriteFile(keyFile, keyPEM, 0o600)
	pair, err = tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		ca.t.Fatal(err)
	}
	return certFile, keyFile, pair
}

func (ca *testCA) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ca.cert)
	return p
}

// mtlsEnv configures both decision interfaces for mutual TLS: the server
// certificate comes from serverCA, client certificates must come from
// clientCA.
func mtlsEnv(serverCA, clientCA *testCA) []string {
	cert, key, _ := serverCA.issue("verdict", true)
	env := []string{"DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true"}
	for _, i := range []string{"HTTP", "GRPC"} {
		p := "DASTUR_VERDICT_INTERFACES_" + i
		env = append(env, p+"_TLS_ENABLED=true", p+"_TLS_CERT_FILE="+cert, p+"_TLS_KEY_FILE="+key,
			p+"_AUTH_MODE=mtls", p+"_AUTH_MTLS_CLIENT_CA_FILE="+clientCA.File)
	}
	return env
}

func tlsClient(serverCA *testCA, certs ...tls.Certificate) *tls.Config {
	return &tls.Config{RootCAs: serverCA.pool(), Certificates: certs, MinVersion: tls.VersionTLS12}
}

// FR-8.6: the conformance vectors pass end to end through HTTP and gRPC
// in the two Phase 2 modes, as they do with none and with an API key.
func TestInterfaceConformanceJWTAndMTLS(t *testing.T) {
	run := func(t *testing.T, base httpTarget, client pb.DecisionServiceClient) {
		t.Run("http", func(t *testing.T) {
			rep := conformance.RunPolicyVectors(&base, "cel@1")
			if err := rep.Error(); err != nil {
				t.Fatal(err)
			}
			if rep.Skipped != 0 {
				t.Errorf("the reference interface must express every vector, %d skipped", rep.Skipped)
			}
		})
		t.Run("grpc", func(t *testing.T) {
			rep := conformance.RunPolicyVectors(&grpcTarget{httpTarget: base, client: client}, "cel@1")
			if err := rep.Error(); err != nil {
				t.Fatal(err)
			}
			if rep.Skipped > 8 {
				t.Errorf("too many vectors are not expressible in gRPC: %d", rep.Skipped)
			}
		})
	}
	t.Run("jwt", func(t *testing.T) {
		iss := authntest.New("verdict-test")
		defer iss.Close()
		env := []string{"DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true"}
		for _, i := range []string{"HTTP", "GRPC"} {
			p := "DASTUR_VERDICT_INTERFACES_" + i + "_AUTH_"
			env = append(env, p+"MODE=jwt", p+"JWT_ISSUER="+iss.URL, p+"JWT_AUDIENCE="+iss.Audience)
		}
		rt, src, _ := start(t, env...)
		run(t, httpTarget{t: t, rt: rt, src: src, key: iss.Token("svc-conformance", nil)}, dial(t, rt))
	})
	t.Run("mtls", func(t *testing.T) {
		serverCA, clientCA := newCA(t, "server-ca"), newCA(t, "client-ca")
		rt, src, _ := start(t, mtlsEnv(serverCA, clientCA)...)
		_, _, pair := clientCA.issue("svc-conformance", false)
		tc := tlsClient(serverCA, pair)
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: tc}}
		defer client.CloseIdleConnections()
		run(t, httpTarget{t: t, rt: rt, src: src, client: client}, dialWith(t, rt, credentials.NewTLS(tc)))
	})
}

func TestJWTAuthentication(t *testing.T) {
	iss := authntest.New("verdict-test")
	defer iss.Close()
	jwks := filepath.Join(t.TempDir(), "jwks.json")
	os.WriteFile(jwks, iss.JWKS(), 0o600)
	// HTTP finds the keys through discovery, gRPC reads them from a file.
	rt, src, sink := start(t, "DASTUR_VERDICT_INTERFACES_GRPC_ENABLED=true",
		"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=jwt", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_ISSUER="+iss.URL, "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_AUDIENCE=verdict-test",
		"DASTUR_VERDICT_INTERFACES_GRPC_AUTH_MODE=jwt", "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_JWT_ISSUER="+iss.URL, "DASTUR_VERDICT_INTERFACES_GRPC_AUTH_JWT_AUDIENCE=verdict-test",
		"DASTUR_VERDICT_INTERFACES_GRPC_AUTH_JWT_JWKS_FILE="+jwks)
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	rt.SyncOnce(context.Background())
	req := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}}
	other := authntest.New("verdict-test")
	defer other.Close()

	for name, token := range map[string]string{
		"no token":       "",
		"an API key":     testKey,
		"expired":        iss.Token("svc", map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}),
		"other audience": iss.Token("svc", map[string]any{"aud": "studio"}),
		"other issuer":   other.Token("svc", nil),
		"forged issuer":  other.Token("svc", map[string]any{"iss": iss.URL}),
	} {
		h := &httpTarget{t: t, rt: rt, src: src, key: token}
		status, body, hdr := h.post("/v1/decide", req)
		if status != 401 || errCode(body) != "UNAUTHENTICATED" || hdr.Get("WWW-Authenticate") == "" {
			t.Errorf("HTTP, %s: want 401 UNAUTHENTICATED, got %d %v", name, status, body)
		}
		g := &grpcTarget{httpTarget: *h, client: dial(t, rt)}
		if _, code, err := g.Decide(req); code != "UNAUTHENTICATED" {
			t.Errorf("gRPC, %s: want UNAUTHENTICATED, got %q %v", name, code, err)
		}
	}
	if n := len(sink.Records()); n != 0 {
		t.Fatalf("a refused request must not be decided: %d decisions logged", n)
	}

	h := &httpTarget{t: t, rt: rt, src: src, key: iss.Token("svc-orders", nil)}
	if out, code, err := h.Decide(req); err != nil || code != "" || out["outcome"] != "ALLOW" {
		t.Fatalf("HTTP with a valid token: %v %q %v", out, code, err)
	}
	g := &grpcTarget{httpTarget: *h, client: dial(t, rt)}
	if out, code, err := g.Decide(req); err != nil || code != "" || out["outcome"] != "ALLOW" {
		t.Fatalf("gRPC with a valid token: %v %q %v", out, code, err)
	}
	recs := waitRecords(sink, 2)
	if len(recs) != 2 || recs[0].Caller != "jwt:svc-orders" || recs[1].Caller != "jwt:svc-orders" {
		t.Errorf("the decision log names the token's subject: %+v", recs)
	}

	// The issuer being away does not lock out callers whose key is known,
	// and a message about it does not leak into the answer.
	iss.SetDown(true)
	if _, code, _ := h.Decide(req); code != "" {
		t.Errorf("known keys keep working while the issuer is down: %q", code)
	}
}

// A Verdict that cannot reach the issuer at all refuses, and says why
// without passing on network details.
func TestJWTIssuerUnreachable(t *testing.T) {
	iss := authntest.New("verdict-test")
	defer iss.Close()
	iss.SetDown(true)
	rt, src, _ := start(t, "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=jwt", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_ISSUER="+iss.URL, "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_AUDIENCE=verdict-test")
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	rt.SyncOnce(context.Background())
	h := &httpTarget{t: t, rt: rt, src: src, key: iss.Token("svc", nil)}
	status, body, _ := h.post("/v1/decide", map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}})
	msg, _ := body["error"].(map[string]any)["message"].(string)
	if status != 401 || !strings.Contains(msg, "signing keys are not available") || strings.Contains(msg, "127.0.0.1") {
		t.Errorf("want 401 with a plain explanation, got %d %q", status, msg)
	}
}

func TestMTLSAuthentication(t *testing.T) {
	serverCA, clientCA, rogueCA := newCA(t, "server-ca"), newCA(t, "client-ca"), newCA(t, "rogue-ca")
	rt, src, sink := start(t, mtlsEnv(serverCA, clientCA)...)
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	rt.SyncOnce(context.Background())
	req := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}}
	_, _, good := clientCA.issue("svc-orders", false)
	_, _, rogue := rogueCA.issue("svc-orders", false)
	// A certificate the server CA signed is not a client certificate
	// here: the two authorities are separate on purpose.
	_, _, serverSigned := serverCA.issue("svc-orders", false)

	url := "https://" + rt.Addr(InterfaceHTTP) + "/v1/decide"
	for name, certs := range map[string][]tls.Certificate{
		"no certificate":         nil,
		"certificate of another": {rogue},
		"server CA certificate":  {serverSigned},
	} {
		tc := tlsClient(serverCA, certs...)
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: tc}}
		resp, err := client.Post(url, "application/json", strings.NewReader(`{"policy":"agent-tool-guardrail","input":{"tool":"search"}}`))
		if err == nil {
			resp.Body.Close()
			t.Errorf("HTTP, %s: the request was answered with %d; the handshake must fail", name, resp.StatusCode)
		}
		client.CloseIdleConnections()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err = dialWith(t, rt, credentials.NewTLS(tc)).Decide(ctx, &pb.DecideRequest{Policy: "agent-tool-guardrail"})
		cancel()
		if status.Code(err) != codes.Unavailable {
			t.Errorf("gRPC, %s: want the connection refused, got %v", name, err)
		}
	}
	if n := len(sink.Records()); n != 0 {
		t.Fatalf("a refused client must not be decided for: %d decisions logged", n)
	}

	tc := tlsClient(serverCA, good)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: tc}}
	defer client.CloseIdleConnections()
	h := &httpTarget{t: t, rt: rt, src: src, client: client}
	if out, code, err := h.Decide(req); err != nil || code != "" || out["outcome"] != "ALLOW" {
		t.Fatalf("HTTP with a client certificate: %v %q %v", out, code, err)
	}
	g := &grpcTarget{httpTarget: *h, client: dialWith(t, rt, credentials.NewTLS(tc))}
	if out, code, err := g.Decide(req); err != nil || code != "" || out["outcome"] != "ALLOW" {
		t.Fatalf("gRPC with a client certificate: %v %q %v", out, code, err)
	}
	recs := waitRecords(sink, 2)
	if len(recs) != 2 || recs[0].Caller != "mtls:svc-orders" || recs[1].Caller != "mtls:svc-orders" {
		t.Errorf("the decision log names the certificate's subject: %+v", recs)
	}
}

// FEAT-020: with auth.mtls.allowedSubjects, a certificate of the client CA
// is accepted only when it carries one of the names; any other ends the
// handshake, on HTTP and on gRPC, and nothing is decided for it.
func TestMTLSAllowedSubjects(t *testing.T) {
	serverCA, clientCA := newCA(t, "server-ca"), newCA(t, "client-ca")
	env := mtlsEnv(serverCA, clientCA)
	for _, i := range []string{"HTTP", "GRPC"} {
		env = append(env, "DASTUR_VERDICT_INTERFACES_"+i+"_AUTH_MTLS_ALLOWED_SUBJECTS=kube-apiserver, svc-orders")
	}
	rt, src, sink := start(t, env...)
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	rt.SyncOnce(context.Background())
	req := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}}
	_, _, allowed := clientCA.issue("svc-orders", false)
	// The same authority signed this one, so without the list it would
	// be accepted: the name is what refuses it.
	_, _, other := clientCA.issue("svc-billing", false)

	url := "https://" + rt.Addr(InterfaceHTTP) + "/v1/decide"
	tc := tlsClient(serverCA, other)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: tc}}
	resp, err := client.Post(url, "application/json", strings.NewReader(`{"policy":"agent-tool-guardrail","input":{"tool":"search"}}`))
	if err == nil {
		resp.Body.Close()
		t.Errorf("HTTP, a certificate with another name: answered with %d; the handshake must fail", resp.StatusCode)
	}
	client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, err = dialWith(t, rt, credentials.NewTLS(tc)).Decide(ctx, &pb.DecideRequest{Policy: "agent-tool-guardrail"})
	cancel()
	if status.Code(err) != codes.Unavailable {
		t.Errorf("gRPC, a certificate with another name: want the connection refused, got %v", err)
	}
	if n := len(sink.Records()); n != 0 {
		t.Fatalf("a refused client must not be decided for: %d decisions logged", n)
	}

	tc = tlsClient(serverCA, allowed)
	client = &http.Client{Transport: &http.Transport{TLSClientConfig: tc}}
	defer client.CloseIdleConnections()
	h := &httpTarget{t: t, rt: rt, src: src, client: client}
	if out, code, err := h.Decide(req); err != nil || code != "" || out["outcome"] != "ALLOW" {
		t.Fatalf("HTTP with an allowed certificate: %v %q %v", out, code, err)
	}
	g := &grpcTarget{httpTarget: *h, client: dialWith(t, rt, credentials.NewTLS(tc))}
	if out, code, err := g.Decide(req); err != nil || code != "" || out["outcome"] != "ALLOW" {
		t.Fatalf("gRPC with an allowed certificate: %v %q %v", out, code, err)
	}
	if recs := waitRecords(sink, 2); len(recs) != 2 || recs[0].Caller != "mtls:svc-orders" {
		t.Errorf("the decision log names the allowed certificate: %+v", recs)
	}
}

// A certificate is an allowed subject by its common name, a DNS name or a
// URI name, compared exactly; without a list every certificate is.
func TestMTLSAllowedSubjectNames(t *testing.T) {
	spiffe, _ := url.Parse("spiffe://cluster.local/ns/kube-system/sa/apiserver")
	cert := &x509.Certificate{Subject: pkix.Name{CommonName: "kube-apiserver"}, DNSNames: []string{"apiserver.internal"}, URIs: []*url.URL{spiffe}}
	for list, want := range map[string]bool{
		"":                                true,
		"kube-apiserver":                  true,
		"other,apiserver.internal":        true,
		spiffe.String():                   true,
		"kube-apiserver-2":                false,
		"kube":                            false,
		"KUBE-APISERVER":                  false,
		"internal,spiffe://cluster.local": false,
	} {
		a := &authenticator{mode: "mtls"}
		for _, name := range strings.Split(list, ",") {
			if name != "" {
				if a.subjects == nil {
					a.subjects = map[string]bool{}
				}
				a.subjects[name] = true
			}
		}
		if got := a.allowed(cert); got != want {
			t.Errorf("allowed subjects %q: got %v, want %v", list, got, want)
		}
		_, err := a.check(context.Background(), nil, []*x509.Certificate{cert})
		if (err == nil) != want {
			t.Errorf("allowed subjects %q: check answered %v", list, err)
		}
	}
}

func TestAuthenticationStartupRules(t *testing.T) {
	ca := newCA(t, "ca")
	cert, key, _ := ca.issue("verdict", true)
	empty := filepath.Join(t.TempDir(), "empty.pem")
	os.WriteFile(empty, []byte("not a certificate"), 0o600)
	base := []string{
		"DASTUR_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest", "DASTUR_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0",
		"DASTUR_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0", "DASTUR_VERDICT_SYNC_INTERVAL=1h",
	}
	tlsOn := []string{"DASTUR_VERDICT_INTERFACES_HTTP_TLS_ENABLED=true", "DASTUR_VERDICT_INTERFACES_HTTP_TLS_CERT_FILE=" + cert, "DASTUR_VERDICT_INTERFACES_HTTP_TLS_KEY_FILE=" + key}
	for name, c := range map[string]struct {
		env  []string
		want string
	}{
		"mtls without TLS":                     {[]string{"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=mtls", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MTLS_CLIENT_CA_FILE=" + ca.File}, "mtls needs TLS"},
		"mtls without a CA":                    {append([]string{"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=mtls"}, tlsOn...), "clientCaFile is required"},
		"mtls with a bad CA":                   {append([]string{"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=mtls", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MTLS_CLIENT_CA_FILE=" + empty}, tlsOn...), "no PEM certificate"},
		"allowed subjects without mtls":        {[]string{"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=key-0123456789abcdef0123", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MTLS_ALLOWED_SUBJECTS=kube-apiserver"}, "would be ignored"},
		"allowed subjects with an empty entry": {append([]string{"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=mtls", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MTLS_CLIENT_CA_FILE=" + ca.File, "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MTLS_ALLOWED_SUBJECTS=a,,b"}, tlsOn...), "empty entry"},
		"jwt without audience":                 {[]string{"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=jwt", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_ISSUER=https://id.example.com"}, "audience is required"},
		"jwt with a bad key set":               {[]string{"DASTUR_VERDICT_INTERFACES_HTTP_AUTH_MODE=jwt", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_ISSUER=https://id.example.com", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_AUDIENCE=v", "DASTUR_VERDICT_INTERFACES_HTTP_AUTH_JWT_JWKS_FILE=" + empty}, "jwksFile"},
	} {
		err := func() error {
			cfg, err := config.Load(config.Verdict, config.Source{Env: append(append([]string{}, base...), c.env...)})
			if err != nil {
				return err
			}
			rt, err := New(cfg, Options{Source: &MemorySource{}, Decisions: &MemorySink{}, Log: io.Discard})
			if err != nil {
				return err
			}
			defer rt.Shutdown(context.Background())
			return rt.Start(context.Background())
		}()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error mentioning %q, got %v", name, c.want, err)
		}
	}
}

// waitRecords waits for the asynchronous decision log to deliver n records.
func waitRecords(sink *MemorySink, n int) []Record {
	deadline := time.Now().Add(5 * time.Second)
	for len(sink.Records()) < n && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	return sink.Records()
}
