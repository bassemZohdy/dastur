package verdict

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"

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
	OnShadowOnly    string `json:"onShadowOnly,omitempty"`    // allow | deny | error: the policy has only a shadow version
	OnIndeterminate string `json:"onIndeterminate,omitempty"` // error | deny | allow-with-warning
	OnEscalate      string `json:"onEscalate,omitempty"`      // error | deny | allow-with-warning
	ResultShape     string `json:"resultShape,omitempty"`     // value | boolean; only the OPA-style endpoint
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

// adapterSpec says where one adapter's settings are: the option that
// enables it, its interface and its name in a policy, the prefix of its
// options and its default.
type adapterSpec struct {
	on, iface, key, prefix string
	def                    AdapterBehavior
}

// adapterSpecs are the adapters that map a decision onto a caller's
// protocol. The OPA-style endpoint has its own default and is handled by
// opaSetting.
var adapterSpecs = []adapterSpec{
	{"interfaces.http.adapters.authzen", InterfaceAuthZEN, "authzen", "interfaces.http.authzen", YesNoDefaults},
	{"interfaces.http.adapters.guardrail", InterfaceGuardrail, "guardrail", "interfaces.http.guardrail", YesNoDefaults},
	{"interfaces.http.adapters.admission", InterfaceAdmission, "admission", "interfaces.http.admission", DefaultBehavior},
	{"interfaces.grpc.adapters.extAuthz", InterfaceExtAuthz, "extAuthz", "interfaces.grpc.extAuthz", YesNoDefaults},
}

// opaDefault is the default of the OPA-style endpoint (see behaviorOfOPA).
var opaDefault = AdapterBehavior{OnShadowOnly: BehaviorDeny, OnIndeterminate: BehaviorError, OnEscalate: BehaviorError, ResultShape: ShapeValue}

// opaSetting is the setting of the OPA-style endpoint: platform
// configuration over the `adapters.opa` member of the policy that answered,
// over the default.
func (r *Runtime) opaSetting(prefix string) adapterSetting {
	return adapterSetting{name: "opa", def: opaDefault, platform: &AdapterBehavior{
		OnShadowOnly:    r.cfg.String(prefix + ".behavior.onShadowOnly"),
		OnIndeterminate: r.cfg.String(prefix + ".behavior.onIndeterminate"),
		OnEscalate:      r.cfg.String(prefix + ".behavior.onEscalate"),
		ResultShape:     r.cfg.String(prefix + ".behavior.resultShape"),
	}}
}

// settingOf is the setting of the adapter behind an interface.
func (r *Runtime) settingOf(iface string) (adapterSetting, bool) {
	if iface == InterfaceOPA {
		return r.opaSetting("interfaces.http.opa"), true
	}
	for _, a := range adapterSpecs {
		if a.iface == iface {
			return r.behaviorOver(a.key, a.def, a.prefix), true
		}
	}
	return adapterSetting{}, false
}

// maxAdaptersHeaderBytes is the most the adapter report may take in its
// header. Studio reads a header of at most 2048 bytes and drops the whole
// report above that, so path shapes are left out before anything else.
const maxAdaptersHeaderBytes = 2048

// ReportedAdapter is one adapter as the fleet view receives it: its effective
// behavior and, for the OPA-style endpoint, the result shapes that paths set
// for themselves (ADR-007 amendment).
type ReportedAdapter struct {
	AdapterBehavior
	ResultShapes map[string]string `json:"resultShapes,omitempty"`
}

// reported is the effective platform behavior of every enabled adapter,
// by the name it has in a policy, with every path shape of the OPA-style
// endpoint.
func (r *Runtime) reported() map[string]ReportedAdapter {
	out := map[string]ReportedAdapter{}
	for _, a := range adapterSpecs {
		if r.cfg.Bool(a.on) {
			out[a.key] = ReportedAdapter{AdapterBehavior: r.behaviorOver(a.key, a.def, a.prefix).effective()}
		}
	}
	if r.cfg.Bool("interfaces.http.adapters.opa") {
		out["opa"] = ReportedAdapter{AdapterBehavior: r.opaSetting("interfaces.http.opa").effective(),
			ResultShapes: pairs(r.cfg.String("interfaces.http.opa.resultShapes"))}
	}
	return out
}

// adaptersHeader is the JSON of the fleet report for the header, or empty
// when there is nothing to report. Path shapes go in path order, and only
// while the whole report stays within maxAdaptersHeaderBytes.
func (r *Runtime) adaptersHeader() string {
	a := r.reported()
	if len(a) == 0 {
		return ""
	}
	opa, ok := a["opa"]
	if !ok || len(opa.ResultShapes) == 0 {
		b, _ := json.Marshal(a)
		return string(b)
	}
	all := opa.ResultShapes
	kept := map[string]string{}
	var best []byte
	for _, path := range slices.Sorted(maps.Keys(all)) {
		kept[path] = all[path]
		opa.ResultShapes = kept
		a["opa"] = opa
		b, err := json.Marshal(a)
		if err != nil || len(b) > maxAdaptersHeaderBytes {
			delete(kept, path)
			break
		}
		best = b
	}
	if best == nil {
		opa.ResultShapes = nil
		a["opa"] = opa
		best, _ = json.Marshal(a)
	}
	return string(best)
}

// Layers a setting can come from.
const (
	SourcePlatform = "platform"
	SourceBundle   = "bundle"
	SourceDefault  = "default"
)

// settings lists the three settings that decide what an adapter answers
// for a decision that is not a yes, with their place in AdapterBehavior.
var settings = []struct {
	name string
	of   func(*AdapterBehavior) string
}{
	{"onShadowOnly", func(b *AdapterBehavior) string { return b.OnShadowOnly }},
	{"onIndeterminate", func(b *AdapterBehavior) string { return b.OnIndeterminate }},
	{"onEscalate", func(b *AdapterBehavior) string { return b.OnEscalate }},
}

// sourceOf says which layer decides one setting: platform configuration,
// the policy that answered, or the default. get picks the setting.
func (a adapterSetting) sourceOf(p *core.Policy, get func(*AdapterBehavior) string) string {
	if a.platform != nil && get(a.platform) != "" {
		return SourcePlatform
	}
	if s := p.Adapter(a.name); s != nil && get(&AdapterBehavior{OnShadowOnly: s.OnShadowOnly, OnIndeterminate: s.OnIndeterminate, OnEscalate: s.OnEscalate}) != "" {
		return SourceBundle
	}
	return SourceDefault
}

// widens says that a platform value grants access where the default does
// not: allow or allow-with-warning over something else.
func widens(value, def string) bool {
	grants := func(v string) bool { return v == BehaviorAllow || v == BehaviorAllowWithWarning }
	return grants(value) && !grants(def)
}

// logBehavior says at start what each enabled adapter answers, which
// layer each setting comes from, and warns when platform configuration
// widens what the adapter answers (ADR-007 amendment).
func (r *Runtime) logBehavior(adapter string, a adapterSetting) {
	b := a.effective()
	src := func(get func(*AdapterBehavior) string) string {
		if a.platform != nil && get(a.platform) != "" {
			return SourcePlatform
		}
		return SourceDefault
	}
	attrs := []any{"adapter", adapter, "onShadowOnly", b.OnShadowOnly, "onIndeterminate", b.OnIndeterminate, "onEscalate", b.OnEscalate}
	sources := []any{}
	for _, s := range settings {
		sources = append(sources, s.name, src(s.of))
	}
	if adapter == InterfaceOPA {
		attrs = append(attrs, "resultShape", b.ResultShape)
		sources = append(sources, "resultShape", src(func(x *AdapterBehavior) string { return x.ResultShape }))
	}
	attrs = append(attrs, slog.Group("source", sources...))
	r.log.Info("adapter behavior", attrs...)
	for _, s := range settings {
		if src(s.of) == SourcePlatform && widens(s.of(&b), s.of(&a.def)) {
			r.log.Warn("platform override widens what this adapter answers", "adapter", adapter, "setting", s.name, "value", s.of(&b), "default", s.of(&a.def))
		}
	}
}

// Applied is what the adapter's settings did to one decision, for the
// decision record: the setting that decided what the caller got, its
// value and the layer it came from.
type Applied struct {
	Setting string `json:"setting"`
	Value   string `json:"value"`
	Source  string `json:"source"`
}

// applied says which setting decided a decision that is not a yes: a
// shadow-only policy, INDETERMINATE or ESCALATE. An advisory answer never
// blocks, so no setting applies. It is nil for every other decision.
func (a adapterSetting) applied(p *core.Policy, noVerdict bool, out core.Output) *Applied {
	var name string
	switch {
	case noVerdict:
		name = "onShadowOnly"
	case out.Trace.Mode == core.ModeAdvisory:
		return nil
	case out.Status == core.Indeterminate:
		name = "onIndeterminate"
	case out.Status == core.Escalate:
		name = "onEscalate"
	default:
		return nil
	}
	b := a.forPolicy(p)
	for _, s := range settings {
		if s.name == name {
			return &Applied{Setting: name, Value: s.of(&b), Source: a.sourceOf(p, s.of)}
		}
	}
	return nil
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
