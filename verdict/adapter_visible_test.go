package verdict

import (
	"testing"

	"github.com/bassemZohdy/dastur/core"
)

// FEAT-017.3: the decision record says which setting decided, and a
// platform value that grants access where the default does not is flagged.
func TestAdapterBehaviorIsVisible(t *testing.T) {
	a := adapterSetting{name: "admission", def: DefaultBehavior, platform: &AdapterBehavior{OnEscalate: BehaviorAllowWithWarning}}
	esc := core.Output{Status: core.Escalate}
	if got := a.applied(nil, false, esc); got == nil || *got != (Applied{"onEscalate", BehaviorAllowWithWarning, SourcePlatform}) {
		t.Errorf("escalate: %+v", got)
	}
	if got := a.applied(nil, true, core.Output{}); got == nil || *got != (Applied{"onShadowOnly", BehaviorAllow, SourceDefault}) {
		t.Errorf("shadow-only: %+v", got)
	}
	if a.applied(nil, false, core.Output{Status: core.Fired}) != nil {
		t.Error("an ordinary decision has no adapter behavior")
	}
	if a.applied(nil, false, core.Output{Status: core.Escalate, Trace: core.Trace{Mode: core.ModeAdvisory}}) != nil {
		t.Error("an advisory answer never blocks")
	}
	if !widens(BehaviorAllow, BehaviorDeny) || !widens(BehaviorAllowWithWarning, BehaviorError) || widens(BehaviorAllow, BehaviorAllow) || widens(BehaviorDeny, BehaviorAllow) {
		t.Error("widens")
	}
}
