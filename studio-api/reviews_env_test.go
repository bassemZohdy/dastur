package studio

import "testing"

// A namespace that requires review keeps it in every environment; the
// environment list narrows only the Studio-wide requirement (ADR-025).
func TestEnvironmentListNeverRemovesANamespaceReview(t *testing.T) {
	s := &Service{
		ReviewEnvironments: []string{"prod"},
		Namespaces:         []Namespace{{ID: "strict", Review: "required"}, {ID: "plain"}},
	}
	for _, c := range []struct {
		ns, env string
		want    bool
	}{
		{"strict", "dev", true}, // the namespace asked for review everywhere
		{"strict", "prod", true},
		{"plain", "dev", false}, // outside the list
		{"plain", "prod", true}, // in the list
		{"", "prod", true},
		{"", "dev", false},
	} {
		if got := s.reviewRequired(c.ns, c.env); got != c.want {
			t.Errorf("namespace %q, environment %s: %v, want %v", c.ns, c.env, got, c.want)
		}
	}
	s.ReviewEnvironments = nil
	if !s.reviewRequired("strict", "dev") || s.reviewRequired("plain", "dev") {
		t.Error("without a list, review follows the namespace and the Studio-wide setting")
	}
}
