package bundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/core/engine"
	"github.com/bassemZohdy/dastur/core/engine/celgo"
	"github.com/bassemZohdy/dastur/core/engine/scripted"
	"github.com/bassemZohdy/dastur/core/sign"
	"github.com/bassemZohdy/dastur/spec"
)

var cel = engine.Single{Engine: celgo.MustNew()}

func example(t *testing.T, name string, version int) map[string]any {
	t.Helper()
	raw, err := spec.Files.ReadFile("examples/valid/" + name)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := core.ParseDocument(name, raw)
	if err != nil {
		t.Fatal(err)
	}
	doc["version"] = version
	return doc
}

func TestSameInputsGiveTheSameHash(t *testing.T) {
	a := example(t, "guardrail-agent-tool.yaml", 2)
	b := example(t, "authorization-records-access.yaml", 1)
	c := example(t, "business-rule-transfer-fee.yaml", 5)
	raw1, hash1, err := Build("default", []map[string]any{a, b, c})
	if err != nil {
		t.Fatal(err)
	}
	// Other order, freshly parsed documents.
	raw2, hash2, err := Build("default", []map[string]any{example(t, "business-rule-transfer-fee.yaml", 5), example(t, "guardrail-agent-tool.yaml", 2), example(t, "authorization-records-access.yaml", 1)})
	if err != nil {
		t.Fatal(err)
	}
	if hash1 != hash2 || !bytes.Equal(raw1, raw2) {
		t.Fatalf("the same inputs gave different bundles: %s and %s", hash1, hash2)
	}
	if !strings.HasPrefix(hash1, "sha256:") || len(hash1) != 71 {
		t.Errorf("unexpected hash format %q", hash1)
	}
	// Any change changes the hash.
	_, hash3, _ := Build("default", []map[string]any{a, b, example(t, "business-rule-transfer-fee.yaml", 6)})
	_, hash4, _ := Build("staging", []map[string]any{a, b, c})
	if hash3 == hash1 || hash4 == hash1 {
		t.Error("a different version or environment must change the hash")
	}

	l, err := Load(raw1, cel, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if l.Hash != hash1 || l.Count() != 3 || l.Environment != "default" {
		t.Errorf("loaded bundle: %+v", l)
	}
	if p, found := l.Policy("transfer-fee", 0); !found || p == nil || p.Version != 5 {
		t.Error("the active version must be found")
	}
	if p, found := l.Policy("transfer-fee", 4); !found || p != nil {
		t.Error("an unknown version of a known policy must be found=true, policy=nil")
	}
	if _, found := l.Policy("nope", 0); found {
		t.Error("an unknown policy must not be found")
	}
}

func TestBadBundlesAreRejectedWhole(t *testing.T) {
	good, _, err := Build("default", []map[string]any{example(t, "guardrail-agent-tool.yaml", 1), example(t, "authorization-records-access.yaml", 1)})
	if err != nil {
		t.Fatal(err)
	}
	invalid := example(t, "guardrail-agent-tool.yaml", 1)
	invalid["body"].(map[string]any)["rules"].([]any)[0].(map[string]any)["when"] = "input.tool == "
	withInvalid, _, _ := Build("default", []map[string]any{invalid, example(t, "authorization-records-access.yaml", 1)})
	noDefault := example(t, "guardrail-agent-tool.yaml", 1)
	delete(noDefault, "default")
	withNoDefault, _, _ := Build("default", []map[string]any{noDefault})
	otherLanguage := example(t, "guardrail-agent-tool.yaml", 1)
	otherLanguage["language"] = "rego@1"
	withOtherLanguage, _, _ := Build("default", []map[string]any{otherLanguage})

	flipped := append([]byte(nil), good...)
	flipped[len(flipped)/2] ^= 0x01 // inside a policy file: breaks the gzip checksum or the file hash

	cases := map[string]struct {
		raw  []byte
		want string
	}{
		"empty":                  {nil, "not a gzip archive"},
		"not an archive":         {[]byte("hello, this is not a bundle"), "not a gzip archive"},
		"truncated":              {good[:len(good)/2], "corrupt archive"},
		"bit flipped":            {flipped, ""},
		"invalid policy":         {withInvalid, "invalid policies"},
		"policy with no default": {withNoDefault, "invalid policies"},
		"unsupported language":   {withOtherLanguage, "no engine is registered for the language rego@1"},
		"over the size limit":    {good, "larger than the limit"},
	}
	for name, c := range cases {
		opts := LoadOptions{}
		if name == "over the size limit" {
			opts.MaxBytes = 100
		}
		l, err := Load(c.raw, cel, opts)
		if err == nil || l != nil {
			t.Errorf("%s: the bundle must be rejected", name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error should mention %q, got: %v", name, c.want, err)
		}
	}
	// The scripted engine does not run cel@1 policies (FR-6.11).
	if _, err := Load(good, engine.Single{Engine: scripted.New()}, LoadOptions{}); err == nil || !strings.Contains(err.Error(), "cel@1") {
		t.Errorf("a bundle that needs an unsupported language must be refused with the reason, got %v", err)
	}
	if _, _, err := Build("default", []map[string]any{{"id": "x"}}); err == nil {
		t.Error("a policy without a version cannot be bundled")
	}
}

// FEAT-017.2: the adapters member is part of the document, so a change to a
// setting changes the bundle and its hash, the policy keeps the member, and
// a value outside the closed sets does not compile.
func TestAdapterSettingsAreInTheHash(t *testing.T) {
	with := example(t, "guardrail-adapter-settings.yaml", 1)
	without := example(t, "guardrail-adapter-settings.yaml", 1)
	delete(without, "adapters")
	changed := example(t, "guardrail-adapter-settings.yaml", 1)
	changed["adapters"].(map[string]any)["guardrail"].(map[string]any)["onIndeterminate"] = "error"
	hashes := map[string]bool{}
	for _, d := range []map[string]any{with, without, changed} {
		_, h, err := Build("default", []map[string]any{d})
		if err != nil {
			t.Fatal(err)
		}
		hashes[h] = true
	}
	if len(hashes) != 3 {
		t.Errorf("the adapters member must change the hash, got %d distinct of 3", len(hashes))
	}
	p, issues := core.Compile(example(t, "guardrail-adapter-settings.yaml", 1), cel, core.Options{})
	if p == nil {
		t.Fatal(issues)
	}
	if s := p.Adapter("guardrail"); s == nil || s.OnIndeterminate != "deny" || s.OnEscalate != "allow-with-warning" {
		t.Errorf("guardrail: %+v", s)
	}
	if p.Adapter("authzen") != nil {
		t.Error("authzen sets nothing")
	}
	bad := example(t, "guardrail-adapter-settings.yaml", 1)
	bad["adapters"].(map[string]any)["guardrail"].(map[string]any)["onEscalate"] = "allow"
	if p, issues := core.Compile(bad, cel, core.Options{}); p != nil || !issues.HasErrors() {
		t.Error("allow is not an answer for ESCALATE")
	}
}

func declaration(t *testing.T, name string) map[string]any {
	t.Helper()
	raw, err := spec.Files.ReadFile("examples/models/valid/" + name)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := core.ParseDocument(name, raw)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// A bundle with no models is written as before, byte for byte: these
// hashes were taken before the manifest gained Models.
func TestBundleWithoutModelsKeepsItsHash(t *testing.T) {
	pol := []map[string]any{example(t, "guardrail-agent-tool.yaml", 2), example(t, "authorization-records-access.yaml", 1)}
	_, h, err := Build("default", pol)
	if err != nil {
		t.Fatal(err)
	}
	if want := "sha256:cbbe2beefbb5ac8ab6c4215fd6ff56169c7ac3990d0b4cfd943969ddacc6ed68"; h != want {
		t.Errorf("Build hash changed: %s", h)
	}
	_, h, _ = BuildSequenced("default", 7, pol[:1])
	if want := "sha256:fb312119c6f0e7ec5e4a79c60d8aa0f2de56905e434a4ef2ca272dd71a488cd0"; h != want {
		t.Errorf("BuildSequenced hash changed: %s", h)
	}
	_, h, _ = BuildFull("default", 0, pol, nil)
	if h != "sha256:cbbe2beefbb5ac8ab6c4215fd6ff56169c7ac3990d0b4cfd943969ddacc6ed68" {
		t.Errorf("BuildFull with no models must equal Build: %s", h)
	}
}

func TestModelsChangeTheBundleHash(t *testing.T) {
	pol := []map[string]any{example(t, "guardrail-agent-tool.yaml", 1)}
	_, none, _ := Build("default", pol)
	_, one, err := BuildFull("default", 0, pol, []map[string]any{declaration(t, "fraud-signal.yaml")})
	if err != nil {
		t.Fatal(err)
	}
	changed := declaration(t, "fraud-signal.yaml")
	changed["version"] = 4
	_, two, _ := BuildFull("default", 0, pol, []map[string]any{changed})
	if none == one || one == two || none == two {
		t.Error("a model, and a change to it, must change the hash")
	}
	if _, _, err := BuildFull("default", 0, pol, []map[string]any{declaration(t, "fraud-signal.yaml"), declaration(t, "fraud-signal.yaml")}); err == nil {
		t.Error("a model listed twice must be refused")
	}
	if _, _, err := BuildFull("default", 0, pol, []map[string]any{{"name": "x"}}); err == nil {
		t.Error("a model without a version must be refused")
	}
}

func TestLoadedModels(t *testing.T) {
	raw, _, err := BuildFull("default", 3, []map[string]any{example(t, "guardrail-agent-tool.yaml", 1)},
		[]map[string]any{declaration(t, "tone-scorer.yaml"), declaration(t, "fraud-signal.yaml")})
	if err != nil {
		t.Fatal(err)
	}
	l, err := Load(raw, cel, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ms := l.Models()
	if len(ms) != 2 || ms[0].Name != "fraud-signal" || ms[1].Name != "tone-scorer" {
		t.Fatalf("models: %+v", ms)
	}
	if ms[0].Version != 3 || ms[0].Kind != "system-one" || ms[0].PinnedModel != "jev-1.14.0" || len(ms[0].Questions) != 2 {
		t.Errorf("the declaration did not round-trip: %+v", ms[0])
	}
	if l.Count() != 1 {
		t.Errorf("Count is policies only, got %d", l.Count())
	}
	plain, _, _ := Build("default", []map[string]any{example(t, "guardrail-agent-tool.yaml", 1)})
	if l2, err := Load(plain, cel, LoadOptions{}); err != nil || len(l2.Models()) != 0 {
		t.Errorf("a bundle without models: %v", err)
	}
}

func TestLoadRefusesInvalidDeclaration(t *testing.T) {
	bad := declaration(t, "fraud-signal.yaml")
	bad["pinnedModel"] = "jev-latest" // an alias for a system-one model
	raw, _, err := BuildFull("default", 0, []map[string]any{example(t, "guardrail-agent-tool.yaml", 1)}, []map[string]any{bad})
	if err != nil {
		t.Fatal(err)
	}
	l, err := Load(raw, cel, LoadOptions{})
	if err == nil || l != nil || !strings.Contains(err.Error(), "MODEL_ALIAS_PIN") {
		t.Errorf("an invalid declaration must refuse the bundle, got %v", err)
	}
}

func TestModelsAreSigned(t *testing.T) {
	priv, pub, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := sign.ParsePrivateKey(priv)
	verifier, _ := sign.ParseTrustedKeys(pub)
	raw, _, err := BuildFull("default", 0, []map[string]any{example(t, "guardrail-agent-tool.yaml", 1)}, []map[string]any{declaration(t, "fraud-signal.yaml")})
	if err != nil {
		t.Fatal(err)
	}
	sig := signer.Sign(raw)
	if err := verifier.Verify(raw, sig); err != nil {
		t.Fatal(err)
	}
	changed := declaration(t, "fraud-signal.yaml")
	changed["notes"] = "changed"
	other, _, _ := BuildFull("default", 0, []map[string]any{example(t, "guardrail-agent-tool.yaml", 1)}, []map[string]any{changed})
	if err := verifier.Verify(other, sig); err == nil {
		t.Error("a changed declaration must fail verification")
	}
	// The declaration file is covered by the manifest hash too.
	i := bytes.Index(raw, []byte("fraud"))
	if i >= 0 {
		flipped := append([]byte(nil), raw...)
		flipped[i] ^= 0x20
		if err := verifier.Verify(flipped, sig); err == nil {
			t.Error("a flipped byte must fail verification")
		}
	}
}

// The bundle's declarations are what its policies are compiled against
// (FEAT-021.5): a label that is no question of the model refuses the bundle.
func TestBundleCompilesPoliciesAgainstItsModels(t *testing.T) {
	policy := func(label string) map[string]any {
		doc, err := core.ParseDocument("p.yaml", []byte(`
id: fraud-check
version: 1
scope: {kind: agent-action}
inputSchema: {type: object}
language: cel@1
outcomeType: {kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW}
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - kind: evaluator
      id: fraud
      evaluator: fraud-signal
      type: classifier
      timeout: 800ms
      classify:
        text: message.text
        labels:
          - {label: `+label+`, atLeast: 0.8, then: {outcome: DENY, reason: Fraud}}
default: {outcome: ALLOW}
onIndeterminate: fail-closed
mode: enforce
`))
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	approved := declaration(t, "fraud-signal.yaml")
	approved["externalApproval"] = map[string]any{"requestedBy": "alice", "approvedBy": "bob"}
	models := []map[string]any{approved}
	good, _, err := BuildFull("default", 1, []map[string]any{policy("channel:web")}, models)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Load(good, cel, LoadOptions{}); err != nil {
		t.Fatalf("a label of the model: %v", err)
	}
	bad, _, err := BuildFull("default", 1, []map[string]any{policy("channel:post")}, models)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bad, cel, LoadOptions{}); err == nil || !strings.Contains(err.Error(), "is not a question of model fraud-signal") {
		t.Fatalf("a label that is not a question: %v", err)
	}
}

func TestLoadRefusesTwoManifestEntriesForOneModel(t *testing.T) {
	raw, _, err := BuildFull("default", 0, []map[string]any{example(t, "guardrail-agent-tool.yaml", 1)}, []map[string]any{declaration(t, "tone-scorer.yaml")})
	if err != nil {
		t.Fatal(err)
	}
	// Repack the archive with the model listed twice in the manifest.
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	for {
		hdr, err := tr.Next()
		if err != nil {
			break
		}
		data, _ := io.ReadAll(tr)
		if hdr.Name == "manifest.json" {
			var m Manifest
			if err := json.Unmarshal(data, &m); err != nil || len(m.Models) != 1 {
				t.Fatalf("manifest: %v %+v", err, m)
			}
			m.Models = append(m.Models, m.Models[0])
			data, _ = json.Marshal(m)
			hdr.Size = int64(len(data))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		tw.Write(data)
	}
	tw.Close()
	var packed bytes.Buffer
	w := gzip.NewWriter(&packed)
	w.Write(out.Bytes())
	w.Close()
	if _, err := Load(packed.Bytes(), cel, LoadOptions{}); err == nil || !strings.Contains(err.Error(), "tone-scorer twice") {
		t.Errorf("a manifest that lists a model twice must be refused, got %v", err)
	}
	if v, err := ModelVersions(raw); err != nil || v["tone-scorer"] == 0 {
		t.Errorf("ModelVersions: %v %v", v, err)
	}
}
