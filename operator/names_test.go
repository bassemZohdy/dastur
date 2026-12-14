package operator_test

import (
	"os"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/operator"
)

// The names are the owner's (ADR-039): a group under bassem.dev, and a
// finalizer in that group. The manifests must carry the same group, or an
// operator would watch a resource the cluster does not have.
func TestNamesUnderBassemDev(t *testing.T) {
	if operator.Group != "policymanager.bassem.dev" {
		t.Errorf("group = %q", operator.Group)
	}
	if operator.Finalizer != "policymanager.bassem.dev/retire-policy" {
		t.Errorf("finalizer = %q", operator.Finalizer)
	}
	for _, f := range []string{"crd.yaml", "operator.yaml", "example-policy.yaml"} {
		b, err := os.ReadFile("../deploy/kubernetes/" + f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), operator.Group) {
			t.Errorf("%s does not name the group %s", f, operator.Group)
		}
		if strings.Contains(string(b), "bassemzohdy") {
			t.Errorf("%s still names the old group", f)
		}
	}
}
