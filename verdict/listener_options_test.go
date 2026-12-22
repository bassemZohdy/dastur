package verdict

import (
	"bytes"
	"crypto/tls"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

// The request timeout of the operations interface bounds the reading of a
// request: a client that announces a body and never sends it is
// disconnected at the limit (FR-8.5).
func TestManagementRequestTimeoutBoundsReadingARequest(t *testing.T) {
	rt, _, _ := start(t, "DASTUR_VERDICT_INTERFACES_MANAGEMENT_REQUEST_TIMEOUT=100ms")
	conn, err := net.Dial("tcp", rt.Addr(InterfaceManagement))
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

// A renewed certificate of the operations interface is served without a
// restart, once the files were looked at again (FR-8.5).
func TestManagementServesARenewedCertificate(t *testing.T) {
	ca := newCA(t, "ca")
	certFile, keyFile, _ := ca.issue("verdict-ops", true)
	env := append(mgmtTLSEnv(ca), "DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_CERT_FILE="+certFile, "DASTUR_VERDICT_INTERFACES_MANAGEMENT_TLS_KEY_FILE="+keyFile)
	rt, _, _ := start(t, env...)

	// The renewal is issued by the same authority and written over the
	// files, as a secret mount is updated.
	newCert, newKey, renewed := ca.issue("verdict-ops", true)
	certPEM, err := os.ReadFile(newCert)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM, err := os.ReadFile(newKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	conn, err := tls.Dial("tcp", rt.Addr(InterfaceManagement), tlsClient(ca))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := conn.ConnectionState().PeerCertificates[0].Raw; !bytes.Equal(got, renewed.Certificate[0]) {
		t.Error("the handshake still serves the certificate the listener started with")
	}
}
