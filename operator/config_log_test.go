package operator_test

import (
	"strings"
	"testing"
)

// FR-7.6: the operator logs its effective configuration at start, with
// secrets masked; the token it uses to call Studio never appears.
func TestOperatorLogsItsMaskedConfigurationAtStart(t *testing.T) {
	const token = "operator-studio-token-0123456789abcdef"
	w := start(t, []string{"DASTUR_STUDIO_AUTH_TOKEN=" + token}, token)
	logged := w.log.text()
	if !strings.Contains(logged, "effective configuration") {
		t.Fatalf("the start does not log the effective configuration:\n%s", logged)
	}
	if !strings.Contains(logged, `"token":"***"`) {
		t.Errorf("the token is not logged as masked:\n%s", logged)
	}
	if strings.Contains(logged, token) {
		t.Errorf("the startup log holds the token:\n%s", logged)
	}
}
