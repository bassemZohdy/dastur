package studio

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ---- check now (FEAT-022.5) ------------------------------------------------
//
// A check is a token and a time on an environment. The answer to the bundle
// poll of that environment carries the token; a Verdict that sees a token it
// has not handled probes its bound models and echoes the token with the
// results. Studio never opens a connection to a node. An old Verdict ignores
// the header.

// HeaderProbe is the header of the bundle answer that asks for a probe.
// ActionModelCheck is the audit action of a request to check the models of
// an environment.
const ActionModelCheck = "model.check"

const HeaderProbe = "X-Dastur-Probe"

const (
	checkEvery    = 10 * time.Second // one check per environment in this time
	checkTokenFor = time.Hour        // how long the answer carries a token
	CodeRateLimit = "RATE_LIMITED"
)

// ModelCheck is the latest request to check the models of an environment.
type ModelCheck struct {
	Environment string    `json:"environment"`
	Token       string    `json:"token"`
	At          time.Time `json:"at"`
}

func checkSetting(env string) string { return "modelcheck." + env }

func parseCheck(env, v string) (ModelCheck, bool) {
	tok, at, ok := strings.Cut(v, " ")
	n, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil || !validCheckToken(tok) {
		return ModelCheck{}, false
	}
	return ModelCheck{Environment: env, Token: tok, At: time.Unix(0, n).UTC()}, true
}

// validCheckToken is what Studio makes and what a node may echo: 32 hex.
func validCheckToken(t string) bool {
	if len(t) != 32 {
		return false
	}
	for i := 0; i < len(t); i++ {
		if c := t[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// CheckModels asks the nodes of an environment to probe their models, at
// their next poll. At most one request per environment in checkEvery.
func (s *Service) CheckModels(ctx context.Context, env string) (*ModelCheck, *Error) {
	known := false
	for _, e := range s.environments() {
		known = known || e == env
	}
	if !known {
		return nil, errf(CodeNotFound, "'%s' is not an environment of this Studio", env)
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return nil, internal(err)
	}
	now := s.now()
	check := ModelCheck{Environment: env, Token: hex.EncodeToString(raw), At: now.UTC()}
	var wait time.Duration
	err := s.Store.Update(ctx, func(tx Tx) error {
		if v, ok, err := tx.Setting(checkSetting(env)); err != nil {
			return err
		} else if prev, ok2 := parseCheck(env, v); ok && ok2 && now.Sub(prev.At) < checkEvery {
			wait = checkEvery - now.Sub(prev.At)
			return nil
		}
		if err := tx.PutSetting(checkSetting(env), check.Token+" "+strconv.FormatInt(now.UnixNano(), 10)); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionModelCheck, "", map[string]any{"environment": env, "token": check.Token[:8]})
	})
	if err != nil {
		return nil, internal(err)
	}
	if wait > 0 {
		e := errf(CodeRateLimit, "the models of '%s' were asked to be checked a moment ago; try again in %d seconds", env, int(wait.Seconds())+1)
		e.Details = map[string]any{"retryAfterSeconds": int(wait.Seconds()) + 1}
		return nil, e
	}
	return &check, nil
}

// latestCheck is the latest request of the environment, or nil.
func (s *Service) latestCheck(ctx context.Context, env string) *ModelCheck {
	var out *ModelCheck
	s.Store.View(ctx, func(tx Tx) error {
		out = checkIn(tx, env)
		return nil
	})
	return out
}

// checkIn is latestCheck inside a transaction that is already open.
func checkIn(tx Tx, env string) *ModelCheck {
	if v, ok, err := tx.Setting(checkSetting(env)); err == nil && ok {
		if c, ok := parseCheck(env, v); ok {
			return &c
		}
	}
	return nil
}

// probeToken is what the bundle answer of the environment carries: the token
// of a recent check, or empty.
func (s *Service) probeToken(ctx context.Context, env string) string {
	if c := s.latestCheck(ctx, env); c != nil && s.now().Sub(c.At) < checkTokenFor {
		return c.Token
	}
	return ""
}

func (s *Service) modelCheckRoutes(api func(string, string, func(http.ResponseWriter, *http.Request) (int, any, *Error))) {
	api("POST /v1/environments/{environment}/models/check", PermWrite, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		if !identityOf(r.Context()).CanEverywhere(PermWrite) {
			return 0, nil, errf(CodeForbidden, "this asks every node of an environment and needs the permission '%s' without a namespace limit", PermWrite)
		}
		c, e := s.CheckModels(r.Context(), r.PathValue("environment"))
		if e != nil {
			return 0, nil, e
		}
		return http.StatusAccepted, c, nil
	})
}
