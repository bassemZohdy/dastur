package config

import (
	"bytes"
	"crypto/tls"
	"log/slog"
	"os"
	"sync"
	"time"
)

// certCheckInterval bounds how often the certificate files are read for a
// renewal, however many handshakes arrive.
const certCheckInterval = time.Second

// ReloadingTLS returns the TLS configuration of a listener (FR-8.5). The
// pair is loaded here, so a pair that does not load fails the start with
// the error tls.LoadX509KeyPair gives. Afterwards the files are looked at
// again at most once a second, and a renewed pair is served from the next
// handshake on, with no restart. A pair that does not load (half written,
// mismatched, unreadable) keeps the certificate in use; it is logged once
// per distinct problem and tried again when the files change. A reload is
// logged with the new expiry, never with key material. The client CA of
// mutual TLS is read at start only.
//
// log may be nil, which logs to slog's default logger.
func ReloadingTLS(certFile, keyFile string, log *slog.Logger) (*tls.Config, error) {
	return newReloadingTLS(certFile, keyFile, log, time.Now, certCheckInterval)
}

// newReloadingTLS is ReloadingTLS with the clock and the interval given,
// so that tests control when the files are looked at.
func newReloadingTLS(certFile, keyFile string, log *slog.Logger, now func() time.Time, interval time.Duration) (*tls.Config, error) {
	if log == nil {
		log = slog.Default()
	}
	certPEM, keyPEM, err := readPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	r := &certReloader{
		certFile: certFile,
		keyFile:  keyFile,
		log:      log,
		now:      now,
		interval: interval,
		cert:     &cert,
		seenCert: certPEM,
		seenKey:  keyPEM,
		checked:  now(),
	}
	return &tls.Config{GetCertificate: r.get, MinVersion: tls.VersionTLS12}, nil
}

// certReloader serves the certificate in use and replaces it when the
// files hold a different pair that loads.
type certReloader struct {
	certFile string
	keyFile  string
	log      *slog.Logger
	now      func() time.Time
	interval time.Duration

	mu       sync.Mutex
	cert     *tls.Certificate
	seenCert []byte // the certificate file as last read
	seenKey  []byte // the key file as last read
	seenErr  string // why the bytes last read do not load; empty when they do
	checked  time.Time
	problem  string // the last problem logged; empty while the files load
}

// get is the GetCertificate of the configuration. Comparing the bytes that
// were read, rather than the modification times, notices a symbolic link
// that was swapped and a file that was rewritten within the same second.
func (r *certReloader) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now := r.now(); now.Sub(r.checked) >= r.interval {
		r.checked = now
		r.refresh()
	}
	return r.cert, nil
}

// refresh reads the files and replaces the certificate when they hold a
// new pair that loads. The caller holds the lock.
func (r *certReloader) refresh() {
	certPEM, keyPEM, err := readPair(r.certFile, r.keyFile)
	if err != nil {
		r.fail(err)
		return
	}
	if bytes.Equal(certPEM, r.seenCert) && bytes.Equal(keyPEM, r.seenKey) {
		// Unchanged bytes: the problem is what they were last found to be,
		// so a recovery followed by an outage is logged again.
		r.problem = r.seenErr
		return
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	r.seenCert, r.seenKey = certPEM, keyPEM
	if err != nil {
		r.seenErr = err.Error()
		r.fail(err)
		return
	}
	r.seenErr = ""
	r.cert = &cert
	r.problem = ""
	expiry := "unknown"
	if cert.Leaf != nil {
		expiry = cert.Leaf.NotAfter.UTC().Format(time.RFC3339)
	}
	r.log.Info("TLS certificate reloaded", "certFile", r.certFile, "notAfter", expiry)
}

// fail logs a problem with the files once; the same problem again is not
// logged, and a different one is.
func (r *certReloader) fail(err error) {
	if msg := err.Error(); msg != r.problem {
		r.problem = msg
		r.log.Warn("TLS certificate not reloaded: keeping the one in use", "certFile", r.certFile, "keyFile", r.keyFile, "error", msg)
	}
}

// readPair reads the certificate and key files, as tls.LoadX509KeyPair
// does.
func readPair(certFile, keyFile string) ([]byte, []byte, error) {
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, nil, err
	}
	return certPEM, keyPEM, nil
}
