package mirror

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bassemZohdy/dastur/config"
)

// FR-7.6: the mirror logs its effective configuration at start, with
// secrets masked: neither its own key nor the key of the upstream appears.
func TestMirrorLogsItsMaskedConfigurationAtStart(t *testing.T) {
	up := newUpstream(t)
	cfg, err := config.Load(config.Mirror, config.Source{Env: []string{
		"DASTUR_MIRROR_UPSTREAM_URL=" + up.srv.URL, "DASTUR_MIRROR_UPSTREAM_API_KEY=" + upstreamKey, "DASTUR_MIRROR_UPSTREAM_INTERVAL=100ms", "DASTUR_MIRROR_UPSTREAM_TIMEOUT=1s",
		"DASTUR_MIRROR_INTERFACES_LISTEN=127.0.0.1:0", "DASTUR_MIRROR_INTERFACES_API_KEY=" + regionKey, "DASTUR_MIRROR_ENVIRONMENTS=prod",
	}})
	if err != nil {
		t.Fatal(err)
	}
	var log logSink
	m, err := New(cfg, Options{Log: &log})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer m.Shutdown(ctx)
	logged := log.String()
	if !strings.Contains(logged, "mirror starting") || !strings.Contains(logged, `"config":{`) {
		t.Fatalf("the start does not log the configuration:\n%s", logged)
	}
	if !strings.Contains(logged, `"apiKey":"***"`) {
		t.Errorf("the keys are not logged as masked:\n%s", logged)
	}
	for _, secret := range []string{upstreamKey, regionKey} {
		if strings.Contains(logged, secret) {
			t.Errorf("the startup log holds a key:\n%s", logged)
		}
	}
}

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
