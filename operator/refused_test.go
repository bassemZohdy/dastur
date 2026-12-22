package operator

import (
	"fmt"
	"testing"

	"github.com/bassemZohdy/dastur/studioclient"
)

// FEAT-030.3: Studio's FORBIDDEN is a refusal of the object, shown in its
// status, not a failure to ask that is retried at the retry speed.
func TestForbiddenIsARefusalOfTheObject(t *testing.T) {
	for code, want := range map[string]bool{"FORBIDDEN": true, "CONFLICT": true, "INVALID_POLICY": true, "INTERNAL": false} {
		err := fmt.Errorf("apply: %w", &studioclient.Error{Status: 403, Code: code, Message: "m"})
		if _, got := refusedByStudio(err); got != want {
			t.Errorf("%s: refused = %v, want %v", code, got, want)
		}
	}
	if _, got := refusedByStudio(nil); got {
		t.Error("no error is no refusal")
	}
}
