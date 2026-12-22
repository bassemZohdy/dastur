package core

// unavailable is the onUnavailable of an evaluator leaf (ADR-030): what the
// leaf is when its evaluator does not answer. A leaf without it is
// INDETERMINATE, which is the default and fails closed.
type unavailable struct {
	mode     string // skip, fixed or fallback; indeterminate is no unavailable
	outcome  any
	reason   string
	fallback *leafEval // one other evaluator of the same type, with a breaker of its own
}

// compileUnavailable reads and checks the onUnavailable of a leaf.
func (l *leafEval) compileUnavailable(raw map[string]any, path string, p *Policy, opts Options, fail func(code, path, format string, a ...any)) {
	o, ok := raw["onUnavailable"].(map[string]any)
	if !ok {
		return
	}
	mode, _ := o["mode"].(string)
	u := &unavailable{mode: mode}
	switch mode {
	case "skip":
	case "fixed":
		u.outcome, u.reason = toPlain(o["outcome"]), ""
		u.reason, _ = o["reason"].(string)
		if _, has := o["outcome"]; !has {
			fail("UNAVAILABLE_FIXED_OUTCOME", path+"/onUnavailable/outcome", "onUnavailable fixed needs an outcome")
		} else if msg := p.outcome.check(u.outcome); msg != "" {
			fail("UNAVAILABLE_FIXED_OUTCOME", path+"/onUnavailable/outcome", "%s", msg)
		}
	case "fallback":
		name, _ := o["fallback"].(string)
		fpath := path + "/onUnavailable/fallback"
		switch {
		case name == "":
			fail("UNAVAILABLE_FALLBACK_TYPE", fpath, "onUnavailable fallback needs the name of another evaluator of type %s", l.typ)
		case name == l.name:
			fail("UNAVAILABLE_FALLBACK_SELF", fpath, "the fallback of a leaf cannot be its own evaluator, %s", name)
		default:
			fb := &leafEval{name: name, typ: l.typ, timeout: l.timeout, params: l.params, classify: l.classify, send: l.send, failures: l.failures, cooldown: l.cooldown, res: opts.Evaluators}
			if opts.Evaluators != nil {
				ev, found := opts.Evaluators.Evaluator(name)
				switch {
				case !found:
					fail("EVALUATOR_NOT_FOUND", fpath, "there is no evaluator named %s here", name)
				case ev.Capabilities().Type != l.typ:
					fail("UNAVAILABLE_FALLBACK_TYPE", fpath, "evaluator %s is of type %s, and the leaf is of type %s", name, ev.Capabilities().Type, l.typ)
				}
			}
			var asked []string
			if l.classify != nil {
				asked = l.classify.labels
			}
			fb.applyModel(opts, fpath, asked, fail)
			u.fallback = fb
		}
	}
	l.unavail = u
}

// failedToAnswer says whether a result is the leaf's evaluator not
// answering: a failure, a timeout, a bad answer, an open circuit, or no
// evaluator bound. A text that cannot be sent (INVALID_INPUT) is not.
func failedToAnswer(res result) bool {
	if res.status != Indeterminate {
		return false
	}
	switch res.cause {
	case CauseEvaluatorError, CauseEvaluatorTimeout, CauseEvaluatorUnavailable, CauseInvalidOutcome:
		return true
	}
	return false
}

// answerUnavailable gives the result of a leaf whose evaluator did not
// answer (res), by the leaf's onUnavailable. The second value is the
// evaluator that gave the answer, and unavailable says whether the answer
// is onUnavailable's (it is not when the leaf stays INDETERMINATE).
func (p *Policy) answerUnavailable(n *node, in evalInput, res result) (out result, from *leafEval, unavailableAnswer bool) {
	u := n.leaf.unavail
	if u == nil || !failedToAnswer(res) {
		return res, n.leaf, false
	}
	switch u.mode {
	case "skip":
		return result{status: NotApplicable}, n.leaf, true
	case "fixed":
		return result{status: Fired, outcome: u.outcome, reason: u.reason}, n.leaf, true
	case "fallback":
		clone := *n
		clone.leaf = u.fallback
		if fres := p.askLeaf(&clone, in); fres.status != Indeterminate {
			return fres, u.fallback, true
		}
	}
	return res, n.leaf, false
}
