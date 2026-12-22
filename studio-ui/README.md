# Studio UI

The web UI of Dastur Studio: a form-based policy editor with live
validation, a test panel, and version history. It talks only to the Studio API
(`spec/studio-api.openapi.yaml`) and is served by the Studio binary itself.

- Preact + TypeScript, bundled with esbuild. No inline scripts or styles, so it
  runs under the `default-src 'self'` content security policy Studio sends.
- The build output is committed in `studio-api/ui/dist` and embedded into the
  Studio binary, so `go build` needs no Node toolchain.

## Commands

Run these in this folder (Node 20 or newer):

| Command | What it does |
| --- | --- |
| `npm ci` | Install the pinned dependencies |
| `npm run build` | Build into `../studio-api/ui/dist` |
| `npm run check` | Type-check, build, and verify the committed `dist` matches the sources |
| `npm run e2e` | Start a real Studio binary and drive the UI in Chromium: authoring and publishing, sign-in and roles, sign-in through a real Keycloak (needs Docker; skipped without it unless `DASTUR_E2E_REQUIRE_KEYCLOAK=1`), rollout, models, and the export and import pages. The scripts are listed below |

`npm run e2e` needs Go (to build Studio) and Playwright with Chromium. Playwright
is not a dependency of this package; install it once (`npm i --no-save
playwright@1.49.1 && npx playwright install chromium`) or point `NODE_PATH` at a
global install.

After changing anything under `src/`, run `npm run build` and commit the changed
`dist` files with the sources. CI fails when they differ.

## The Raw tab

The Raw tab shows the policy document as text, and edits the same document as
the form. Choose JSON or YAML with the two buttons above the text.

- YAML is read the way Studio reads YAML files (`spec.Decode`): the YAML 1.2
  core schema, so `no`, `on` and `yes` are text and `1.0` is a number; one
  document only; text keys only; no tags; no NaN or infinities; no integer that
  JSON cannot hold exactly; and aliases expand at most 100 times and to at most
  a million values.
- A plain (unquoted) scalar that Go reads as another value or type is refused:
  `0777`, `1_000`, `0b101`, `2026-12-22`, `2026-12-22 10:00:00`. Quote it to keep it
  text. Values both readers agree on (`08`, `+1`, `1e3`, `1.0.0`, `12:30`) are fine.
- Text that does not parse shows its line and column. The document keeps its last
  valid value and the text stays as typed. *Save draft* and *Publish* are off until
  the text parses, so the last valid document is never saved unseen. Changes made on
  other tabs are replaced by the Raw text once it parses, and the other tabs say so.
  *Undo changes* goes back to the stored document in that state, and leaving the
  page asks first.
- Printing quotes every string that would read back as something else, and writes
  characters Go refuses (such as U+0085 or U+2028) as escapes.
- YAML comments and layout are not stored, because the policy is saved as JSON.

The YAML is read and printed with the `yaml` package (pinned). The rules are in
`src/rawformat.ts`, tested by `test/rawformat.test.mjs` and, against Go, by `studio-api/yaml_meanings_test.go` with the fixtures in `test/testdata/`; the tab is in
`src/rawdoc.tsx`, and `e2e/raw-yaml.e2e.mjs` drives it in Chromium.

## Layout

| Path | Contents |
| --- | --- |
| `src/api.ts` | Studio API client and types |
| `src/auth.ts` | Sign-in with an identity provider (authorization code flow with PKCE) |
| `src/app.tsx` | Shell, routing, policy list, editor tabs, and the Reviews, Decisions and Runtimes pages |
| `src/form.tsx` | The policy form (about, input, outcome, rules, defaults) |
| `src/builder.tsx` | The condition builder of a rule and the decision table editor |
| `src/conditions.ts` | Reads and writes the conditions the builder can show; tested by `test/conditions.test.mjs` (`npm test`) |
| `src/fields.tsx` | Shared form controls |
| `src/rawdoc.tsx`, `src/rawformat.ts` | The Raw tab, and the JSON and YAML text of the document |
| `src/overview.tsx`, `src/models.tsx`, `src/outcometypes.tsx` | The Overview, Models and outcome type pages |
| `src/transfer.tsx`, `src/importsource.ts` | The export and import pages, and the detection of a file's language |
| `src/rules.ts`, `src/tablecsv.ts`, `src/files.ts` | Rules and decision tables as files, and downloads |
| `src/styles.css` | All styles |
| `e2e/ui.e2e.mjs` | Browser test against a real Studio |
| `e2e/raw-yaml.e2e.mjs` | Browser test of editing the document as YAML, its live validation, and a text that does not parse |
| `e2e/signin.e2e.mjs` | Browser test of sign-in and roles, with an identity provider that runs inside the script |
| `e2e/rollout.e2e.mjs` | Browser test of gradual rollout and rollback on the Runtimes page |
| `e2e/keycloak.e2e.mjs` | Browser test of sign-in and session renewal against a real Keycloak |
| `e2e/model.e2e.mjs` | Browser test of a shared outcome type, a reference to another policy and escalate |
| `e2e/models.e2e.mjs`, `e2e/model-leaf.e2e.mjs` | Browser tests of the Models page and of a leaf that uses a declared model |
| `e2e/transfer.e2e.mjs`, `e2e/import-dmn.e2e.mjs`, `e2e/import-cedar.e2e.mjs`, `e2e/import-rego.e2e.mjs` | Browser tests of export and import |
