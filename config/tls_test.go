package config

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// testClock is the clock of the reloader in tests: it moves only when a
// test says so.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// testPair returns a PEM certificate for common name cn, valid until
// notAfter, and its PEM key.
func testPair(t *testing.T, cn string, notAfter time.Time) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

// reloadFixture holds a certificate in two files that a test replaces the
// way a deployment would, with a clock and a log it can read.
type reloadFixture struct {
	t        *testing.T
	certFile string
	keyFile  string
	clock    *testClock
	logs     *bytes.Buffer
	tc       *tls.Config
}

var fixtureExpiry = time.Now().Add(48 * time.Hour).Truncate(time.Second)

func newReloadFixture(t *testing.T) *reloadFixture {
	t.Helper()
	dir := t.TempDir()
	f := &reloadFixture{
		t:        t,
		certFile: filepath.Join(dir, "tls.crt"),
		keyFile:  filepath.Join(dir, "tls.key"),
		clock:    &testClock{now: time.Now()},
		logs:     &bytes.Buffer{},
	}
	f.replace("old", fixtureExpiry)
	log := slog.New(slog.NewTextHandler(f.logs, nil))
	tc, err := newReloadingTLS(f.certFile, f.keyFile, log, f.clock.Now, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	f.tc = tc
	return f
}

// replace writes a pair for cn to the files.
func (f *reloadFixture) replace(cn string, notAfter time.Time) {
	certPEM, keyPEM := testPair(f.t, cn, notAfter)
	f.writeCert(certPEM)
	f.writeKey(keyPEM)
}

func (f *reloadFixture) writeCert(b []byte) {
	f.t.Helper()
	if err := os.WriteFile(f.certFile, b, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *reloadFixture) writeKey(b []byte) {
	f.t.Helper()
	if err := os.WriteFile(f.keyFile, b, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// served returns the common name of the certificate a handshake gets.
func (f *reloadFixture) served() string {
	f.t.Helper()
	cert, err := f.tc.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		f.t.Fatal(err)
	}
	return cert.Leaf.Subject.CommonName
}

// The start of the listener fails on a pair that does not load, as
// tls.LoadX509KeyPair did, and a missing file names itself.
func TestReloadingTLSRefusesABadPairAtStart(t *testing.T) {
	dir := t.TempDir()
	a, aKey := testPair(t, "a", fixtureExpiry)
	_, bKey := testPair(t, "b", fixtureExpiry)
	certFile, keyFile := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	if _, err := ReloadingTLS(filepath.Join(dir, "missing.pem"), keyFile, log); err == nil || !strings.Contains(err.Error(), "missing.pem") {
		t.Errorf("a missing certificate: got %v", err)
	}
	os.WriteFile(certFile, a, 0o600)
	os.WriteFile(keyFile, bKey, 0o600)
	if _, err := ReloadingTLS(certFile, keyFile, log); err == nil || !strings.Contains(err.Error(), "private key does not match") {
		t.Errorf("a key of another certificate: got %v", err)
	}
	os.WriteFile(keyFile, aKey, 0o600)
	if _, err := ReloadingTLS(certFile, keyFile, log); err != nil {
		t.Errorf("a matching pair must load: %v", err)
	}
}

// The configuration keeps TLS 1.2 as its floor, like every listener.
func TestReloadingTLSKeepsTheTLS12Floor(t *testing.T) {
	f := newReloadFixture(t)
	if f.tc.MinVersion != tls.VersionTLS12 {
		t.Errorf("MinVersion = %x, want TLS 1.2", f.tc.MinVersion)
	}
}

// A renewed pair is served once the files were looked at again, and the
// files are not looked at again before the interval has passed.
func TestReloadingTLSServesTheRenewedPair(t *testing.T) {
	f := newReloadFixture(t)
	if got := f.served(); got != "old" {
		t.Fatalf("first handshake serves %q, want old", got)
	}
	f.replace("new", fixtureExpiry)
	f.clock.Advance(500 * time.Millisecond)
	if got := f.served(); got != "old" {
		t.Errorf("within the interval the files are not read: serves %q, want old", got)
	}
	f.clock.Advance(500 * time.Millisecond)
	if got := f.served(); got != "new" {
		t.Errorf("after the interval the renewed pair is served: got %q, want new", got)
	}
	if !strings.Contains(f.logs.String(), "TLS certificate reloaded") || !strings.Contains(f.logs.String(), "notAfter") {
		t.Errorf("a reload is logged with the new expiry: %s", f.logs)
	}
	if strings.Contains(f.logs.String(), "PRIVATE KEY") {
		t.Error("the log carries key material")
	}
}

// A pair that is half written or does not match keeps the certificate in
// use, is logged once per problem, and is served once the files are right.
func TestReloadingTLSKeepsTheOldPairOnABrokenRenewal(t *testing.T) {
	f := newReloadFixture(t)
	newCert, newKey := testPair(t, "new", fixtureExpiry)
	_, otherKey := testPair(t, "other", fixtureExpiry)
	f.writeCert(newCert)
	f.writeKey(otherKey)
	for i := 0; i < 3; i++ {
		f.clock.Advance(time.Second)
		if got := f.served(); got != "old" {
			t.Fatalf("a mismatched pair must not be served: got %q", got)
		}
	}
	if n := strings.Count(f.logs.String(), "keeping the one in use"); n != 1 {
		t.Errorf("the same problem is logged %d times, want once", n)
	}
	f.writeKey(newKey)
	f.clock.Advance(time.Second)
	if got := f.served(); got != "new" {
		t.Errorf("the files are right again: got %q, want new", got)
	}
}

// Kubernetes replaces a mounted secret through a symbolic link, so a
// renewal may be a new target behind the same name.
func TestReloadingTLSFollowsASymlinkSwap(t *testing.T) {
	dir := t.TempDir()
	v1, v2 := filepath.Join(dir, "v1"), filepath.Join(dir, "v2")
	os.Mkdir(v1, 0o700)
	os.Mkdir(v2, 0o700)
	c1, k1 := testPair(t, "old", fixtureExpiry)
	c2, k2 := testPair(t, "new", fixtureExpiry)
	os.WriteFile(filepath.Join(v1, "tls.crt"), c1, 0o600)
	os.WriteFile(filepath.Join(v1, "tls.key"), k1, 0o600)
	os.WriteFile(filepath.Join(v2, "tls.crt"), c2, 0o600)
	os.WriteFile(filepath.Join(v2, "tls.key"), k2, 0o600)
	certFile, keyFile := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	if err := os.Symlink(filepath.Join(v1, "tls.crt"), certFile); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}
	os.Symlink(filepath.Join(v1, "tls.key"), keyFile)
	clock := &testClock{now: time.Now()}
	tc, err := newReloadingTLS(certFile, keyFile, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), clock.Now, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(certFile)
	os.Remove(keyFile)
	os.Symlink(filepath.Join(v2, "tls.crt"), certFile)
	os.Symlink(filepath.Join(v2, "tls.key"), keyFile)
	clock.Advance(time.Second)
	cert, err := tc.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if got := cert.Leaf.Subject.CommonName; got != "new" {
		t.Errorf("after the swap serves %q, want new", got)
	}
}

// Handshakes that run at the same time, while the files change, get a
// certificate each and never fail (the race detector checks the rest).
func TestReloadingTLSIsSafeForConcurrentHandshakes(t *testing.T) {
	f := newReloadFixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				f.clock.Advance(time.Millisecond * 300)
				cert, err := f.tc.GetCertificate(&tls.ClientHelloInfo{})
				if err != nil || cert.Leaf == nil {
					t.Errorf("handshake failed: %v", err)
					return
				}
			}
		}()
	}
	for i := 0; i < 5; i++ {
		f.replace("renewed", fixtureExpiry)
	}
	wg.Wait()
}

// A key file that goes missing, comes back with the bytes in use, and goes
// missing again is logged twice: each outage is a new problem.
func TestReloadingTLSLogsAnOutageAgainAfterARecovery(t *testing.T) {
	f := newReloadFixture(t)
	key, err := os.ReadFile(f.keyFile)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(f.keyFile)
	f.clock.Advance(time.Second)
	f.served()
	f.writeKey(key)
	f.clock.Advance(time.Second)
	if got := f.served(); got != "old" {
		t.Fatalf("the restored files serve %q, want old", got)
	}
	os.Remove(f.keyFile)
	f.clock.Advance(time.Second)
	f.served()
	if n := strings.Count(f.logs.String(), "keeping the one in use"); n != 2 {
		t.Errorf("two outages are logged %d times, want 2", n)
	}
}

// An unchanged pair that does not load is logged once, however many checks
// look at it.
func TestReloadingTLSLogsAnUnchangedBadPairOnce(t *testing.T) {
	f := newReloadFixture(t)
	_, otherKey := testPair(t, "other", fixtureExpiry)
	f.writeKey(otherKey)
	for i := 0; i < 5; i++ {
		f.clock.Advance(time.Second)
		f.served()
	}
	if n := strings.Count(f.logs.String(), "keeping the one in use"); n != 1 {
		t.Errorf("an unchanged bad pair is logged %d times, want 1", n)
	}
}
