package studio

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/config"
)

// logSink is a log writer that Start may write to from several goroutines.
type logSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *logSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *logSink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// FR-7.6: Studio logs its effective configuration at start, with secrets
// masked: the auth token never appears in the log.
func TestStudioLogsItsMaskedConfigurationAtStart(t *testing.T) {
	cfg, err := config.Load(config.Studio, config.Source{Env: []string{
		"DASTUR_STUDIO_REGISTRY_STORE=memory", "DASTUR_STUDIO_AUTH_TOKEN=" + testToken, "DASTUR_STUDIO_INTERFACES_LISTEN=127.0.0.1:0",
		"DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY=" + bundleKey,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var log logSink
	rt, err := New(context.Background(), cfg, Options{Log: &log})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer rt.Shutdown(ctx)
	logged := log.String()
	if !strings.Contains(logged, "effective configuration") {
		t.Fatalf("the start does not log the effective configuration:\n%s", logged)
	}
	if !strings.Contains(logged, `"token":"***"`) || !strings.Contains(logged, `"apiKey":"***"`) {
		t.Errorf("the secrets are not logged as masked:\n%s", logged)
	}
	for _, secret := range []string{testToken, bundleKey} {
		if strings.Contains(logged, secret) {
			t.Errorf("the startup log holds a secret:\n%s", logged)
		}
	}
}
