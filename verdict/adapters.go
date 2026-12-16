package verdict

import (
	"fmt"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/service"
)

// Adapter behavior (ADR-007 amendment, FEAT-017): how an adapter maps a
// decision onto the protocol of its caller. No setting changes what a
// policy decides; they only decide what the adapter says. A setting comes
// from platform configuration, else from the bundle (the adapters member of the policy that answers, FEAT-017.2),
// else from the default. docs/adapter-behavior.md explains it.

// Values of the settings.
const (
	BehaviorAllow            = "allow"
	BehaviorDeny             = "deny"
	BehaviorError            = "error"
	BehaviorAllowWithWarning = "allow-with-warning"
	BehaviorUndefined        = "undefined" // only the OPA-style endpoint: answer {} for INDETERMINATE or ESCALATE
	BehaviorFalse            = "false"     // only the OPA-style endpoint: answer false
	ShapeValue               = "value"
	ShapeBoolean             = "boolean"
)

// AdapterBehavior is the closed set of settings of one adapter. An empty
// field is unset: the next layer decides.
type AdapterBehavior struct {
	OnShadowOnly    string // allow | deny | error: the policy has only a shadow version
	OnIndeterminate string // error | deny | allow-with-warning
	OnEscalate      string // error | deny | allow-with-warning
	ResultShape     string // value | boolean; only the OPA-style endpoint
}

// DefaultBehavior is the default of the owner's decision: a shadow-only
// policy is allowed (and what it would have said is logged), INDETERMINATE
// and ESCALATE are errors, and an answer is the value.
var DefaultBehavior = AdapterBehavior{OnShadowOnly: BehaviorAllow, OnIndeterminate: BehaviorError, OnEscalate: BehaviorError, ResultShape: ShapeValue}

// YesNoDefaults is the default of the adapters that existed before the
// setting (AuthZEN, guardrail, ext_authz): they keep answering no for a
// shadow-only policy, a failure and an escalation (ADR-029, ADR-034).
var YesNoDefaults = AdapterBehavior{OnShadowOnly: BehaviorDeny, OnIndeterminate: BehaviorDeny, OnEscalate: BehaviorDeny, ResultShape: ShapeValue}

// Validate refuses a value outside the closed set; unset is valid.
func (b AdapterBehavior) Validate() error {
	check := func(name, v string, ok ...string) error {
		if v == "" {
			return nil
		}
		for _, o := range ok {
			if v == o {
				return nil
			}
		}
		return fmt.Errorf("%s: '%s' is not one of %v", name, v, ok)
	}
	for _, err := range []error{
		check("onShadowOnly", b.OnShadowOnly, BehaviorAllow, BehaviorDeny, BehaviorError),
		check("onIndeterminate", b.OnIndeterminate, BehaviorError, BehaviorDeny, BehaviorAllowWithWarning),
		check("onEscalate", b.OnEscalate, BehaviorError, BehaviorDeny, BehaviorAllowWithWarning),
		check("resultShape", b.ResultShape, ShapeValue, ShapeBoolean),
	} {
		if err != nil {
			return err
		}
	}
	return nil
}

// Resolve gives each setting from platform configuration, else from the
// bundle, else from DefaultBehavior. Either layer may be nil.
func Resolve(platform, bundle *AdapterBehavior) AdapterBehavior {
	return ResolveOver(DefaultBehavior, platform, bundle)
}

// ResolveOver is Resolve with the default of one adapter.
func ResolveOver(def AdapterBehavior, platform, bundle *AdapterBehavior) AdapterBehavior {
	out := def
	for _, l := range []*AdapterBehavior{bundle, platform} { // the later wins
		if l == nil {
			continue
		}
		for _, f := range []struct {
			dst *string
			src string
		}{
			{&out.OnShadowOnly, l.OnShadowOnly}, {&out.OnIndeterminate, l.OnIndeterminate},
			{&out.OnEscalate, l.OnEscalate}, {&out.ResultShape, l.ResultShape},
		} {
			if f.src != "" {
				*f.dst = f.src
			}
		}
	}
	return out
}

// adapterSetting is what one adapter knows of its behavior: its default
// and the platform layer. The bundle layer is read per decision, from the
// policy that answers (FEAT-017.2).
type adapterSetting struct {
	name     string // the adapter's name in the adapters member of a policy
	def      AdapterBehavior
	platform *AdapterBehavior
}

// effective is the behavior without a bundle layer, as logged at start.
func (a adapterSetting) effective() AdapterBehavior { return ResolveOver(a.def, a.platform, nil) }

// forPolicy resolves the behavior for the policy that answered: platform
// configuration, else the policy (with the namespace defaults Studio copied
// into it), else the default.
func (a adapterSetting) forPolicy(p *core.Policy) AdapterBehavior {
	var bundle *AdapterBehavior
	if s := p.Adapter(a.name); s != nil {
		bundle = &AdapterBehavior{OnShadowOnly: s.OnShadowOnly, OnIndeterminate: s.OnIndeterminate, OnEscalate: s.OnEscalate, ResultShape: s.ResultShape}
	}
	return ResolveOver(a.def, a.platform, bundle)
}

// answer reads a decision under the behavior of the policy that answered.
func (a adapterSetting) answer(d service.Decision) yesNo { return a.forPolicy(d.Policy).answer(d) }

// behaviorOf reads the platform layer of one adapter from the options
// under prefix.behavior; the bundle layer is added per decision. The adapter
// answers yes or no unless its own default says otherwise (behaviorOver).
func (r *Runtime) behaviorOf(name, prefix string) adapterSetting {
	return r.behaviorOver(name, YesNoDefaults, prefix)
}

// behaviorOver is behaviorOf with the default of one adapter.
func (r *Runtime) behaviorOver(name string, def AdapterBehavior, prefix string) adapterSetting {
	p := &AdapterBehavior{
		OnShadowOnly:    r.cfg.String(prefix + ".behavior.onShadowOnly"),
		OnIndeterminate: r.cfg.String(prefix + ".behavior.onIndeterminate"),
		OnEscalate:      r.cfg.String(prefix + ".behavior.onEscalate"),
	}
	return adapterSetting{name: name, def: def, platform: p}
}

// logBehavior says at start what each enabled yes/no adapter answers.
func (r *Runtime) logBehavior(adapter string, b AdapterBehavior) {
	attrs := []any{"adapter", adapter, "onShadowOnly", b.OnShadowOnly, "onIndeterminate", b.OnIndeterminate, "onEscalate", b.OnEscalate}
	if adapter == InterfaceOPA {
		attrs = append(attrs, "resultShape", b.ResultShape)
	}
	r.log.Info("adapter behavior", attrs...)
}

// yesNo is what an adapter that can only say yes or no tells its caller.
type yesNo struct {
	binding, advice, advisory bool
	warning                   string // set when yes was said although the policy did not say yes
	err                       *service.Error
}

// answer reads a decision under the behavior. With the yes/no defaults it
// is service.Verdict. An advisory answer never blocks, so only an enforced
// policy is subject to the settings for INDETERMINATE and ESCALATE.
func (b AdapterBehavior) answer(d service.Decision) yesNo {
	binding, advice, advisory := service.Verdict(d)
	a := yesNo{binding: binding, advice: advice, advisory: advisory}
	if advisory {
		return a
	}
	var setting, what string
	switch {
	case d.NoVerdict:
		setting, what = b.OnShadowOnly, "the policy has only a shadow version"
	case d.Output.Status == core.Indeterminate:
		setting, what = b.OnIndeterminate, "the policy could not be evaluated (INDETERMINATE)"
	case d.Output.Status == core.Escalate:
		setting, what = b.OnEscalate, "the policy asks for the decision to be escalated (ESCALATE)"
	default:
		return a
	}
	switch setting {
	case BehaviorAllow, BehaviorAllowWithWarning:
		a.binding, a.advice, a.warning = true, true, what
	case BehaviorError:
		a.err = &service.Error{Code: service.Internal, Message: "no answer: " + what}
	}
	return a
}

// told logs what an adapter said although the policy did not say yes, with
// what the policy did say, so that a shadow-only or failed answer that was
// allowed can be found afterwards.
func (r *Runtime) told(adapter string, d service.Decision, a yesNo) {
	if a.warning == "" {
		return
	}
	said := d.Output
	if d.NoVerdict && len(d.Shadows) > 0 {
		said = d.Shadows[0].Output
	}
	r.log.Debug("adapter allowed a decision that is not a yes", "adapter", adapter, "reason", a.warning, "policy", d.Output.Trace.Policy, "status", said.Status, "outcome", said.Outcome)
}
