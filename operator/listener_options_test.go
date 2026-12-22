package operator_test

import (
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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// selfSigned writes a certificate for 127.0.0.1, valid for an hour, and its
// key as PEM files in dir. The certificate is its own trust anchor.
func selfSigned(t *testing.T, dir string) (certFile, keyFile string, cert *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "operator-health"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:    x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile = filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile, parsed
}

// The health port answers over TLS when it has it, and refuses a client
// that does not trust the certificate (FR-8.5).
func TestHealthPortTLS(t *testing.T) {
	tok := "operator-token-0123456789abcdef"
	certFile, keyFile, cert := selfSigned(t, t.TempDir())
	w := start(t, []string{"DASTUR_STUDIO_AUTH_TOKEN=" + tok}, tok,
		"DASTUR_OPERATOR_INTERFACES_TLS_ENABLED=true", "DASTUR_OPERATOR_INTERFACES_TLS_CERT_FILE="+certFile, "DASTUR_OPERATOR_INTERFACES_TLS_KEY_FILE="+keyFile)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
	resp, err := client.Get("https://" + w.op.Addr() + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz over TLS: %v %v", resp, err)
	}
	resp.Body.Close()
	plain := &http.Client{Timeout: 5 * time.Second}
	// A plain request gets Go's HTTP error for a TLS server, never the health answer.
	if resp, err := plain.Get("http://" + w.op.Addr() + "/healthz"); err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK || strings.Contains(string(b), `"status":"ok"`) {
			t.Errorf("plain HTTP was answered with the health status on a TLS health port: %s", b)
		}
	}
}

// The request timeout bounds the reading of a request on the health port.
func TestHealthRequestTimeoutBoundsReadingARequest(t *testing.T) {
	tok := "operator-token-0123456789abcdef"
	w := start(t, []string{"DASTUR_STUDIO_AUTH_TOKEN=" + tok}, tok, "DASTUR_OPERATOR_INTERFACES_REQUEST_TIMEOUT=100ms")
	conn, err := net.Dial("tcp", w.op.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET /healthz HTTP/1.1\r\nHost: test\r\nContent-Length: 10\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	began := time.Now()
	_, err = io.ReadAll(conn)
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatalf("a stalled request was kept open for more than %s", time.Since(began))
	}
}
