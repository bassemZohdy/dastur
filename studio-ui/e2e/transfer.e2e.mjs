// Browser test of the import and export of policies and rules (TASK-031):
// a policy is exported as a file, its rules are exported and imported into
// the editor, and an export file is imported on the Import page after a
// dry run; the rows of a decision table go to CSV and back. It builds and starts the real Studio binary with an in-memory
// Registry.
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const { chromium } = createRequire(import.meta.url)('playwright');

const repo = fileURLToPath(new URL('../..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-transfer-'));
const bin = join(dir, 'studio');
const port = 24000 + Math.floor(Math.random() * 1000);
const token = 'ui-e2e-token-0123456789abcdef';
const base = `http://127.0.0.1:${port}`;

execFileSync('go', ['build', '-o', bin, './studio-api/cmd/studio'], { cwd: repo, stdio: 'inherit' });
const studio = spawn(bin, [], {
  env: { PATH: process.env.PATH, DASTUR_STUDIO_REGISTRY_STORE: 'memory', DASTUR_STUDIO_AUTH_TOKEN: token, DASTUR_STUDIO_INTERFACES_LISTEN: `127.0.0.1:${port}`, DASTUR_STUDIO_LOG_LEVEL: 'warn' },
  stdio: ['ignore', 'inherit', 'inherit'],
});

async function waitUp() {
  for (let i = 0; i < 100; i++) {
    try { if ((await fetch(`${base}/healthz`)).ok) return; } catch { /* not yet */ }
    await new Promise(r => setTimeout(r, 100));
  }
  throw new Error('Studio did not start');
}

const call = async (method, path, body) => {
  const r = await fetch(base + path, { method, headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await r.text();
  assert.ok(r.ok, `${method} ${path}: ${r.status} ${text}`);
  return text ? JSON.parse(text) : undefined;
};

const policy = {
  id: 'maintenance-window',
  scope: { kind: 'deployment' },
  inputSchema: { type: 'object', required: ['hourUtc'], properties: { hourUtc: { type: 'integer' } } },
  language: 'cel@1',
  outcomeType: { kind: 'enum', values: ['HOLD'] },
  body: {
    kind: 'ruleSet', combinator: 'first-match',
    rules: [{ id: 'night', when: 'input.hourUtc >= 22', then: { outcome: 'HOLD' } }, { id: 'early', when: 'input.hourUtc < 5', then: { outcome: 'HOLD' } }],
  },
  default: 'none',
  onIndeterminate: { outcome: 'HOLD', reason: 'Cannot tell, holding' },
  mode: 'enforce',
};
// The policy of spec/examples/valid/business-rule-fee-table.yaml, and the
// CSV that `dastur table export` writes for it (cli/importexport_test.go).
const feeTable = {
  id: 'transfer-fee-table', scope: { kind: 'business-rule' }, language: 'cel@1',
  inputSchema: { type: 'object', required: ['tier', 'amount'], properties: { tier: { enum: ['standard', 'gold'] }, amount: { type: 'number', minimum: 0 } } },
  outcomeType: { kind: 'value', schema: { type: 'number', minimum: 0 } },
  body: {
    kind: 'table', hitPolicy: 'unique',
    columns: [{ id: 'tier', label: 'Customer tier' }, { id: 'amount', label: 'Amount' }],
    rows: [
      { id: 'gold-any', when: { tier: 'input.tier == "gold"' }, then: { outcome: 0, reason: 'Gold customers pay no fee' } },
      { id: 'standard-small', when: { tier: 'input.tier == "standard"', amount: 'input.amount < 1000.0' }, then: { outcome: 1.5, reason: 'Flat fee below 1000' } },
      { id: 'standard-large', when: { tier: 'input.tier == "standard"', amount: 'input.amount >= 1000.0' }, then: { outcomeExpr: 'input.amount * 0.002', reason: '0.2 percent from 1000' } },
    ],
  },
  default: 'none', onIndeterminate: 'error', mode: 'enforce',
};
const feeCSV = `id,description,priority,when:tier,when:amount,outcome,outcomeExpr,reason,obligations
gold-any,,,"input.tier == ""gold""",,0,,Gold customers pay no fee,
standard-small,,,"input.tier == ""standard""",input.amount < 1000.0,1.5,,Flat fee below 1000,
standard-large,,,"input.tier == ""standard""",input.amount >= 1000.0,,input.amount * 0.002,0.2 percent from 1000,
`;
const night = { name: 'night is frozen', input: { hourUtc: 23 }, expect: { status: 'FIRED', outcome: 'HOLD' } };

let browser;
let failed = false;
try {
  await waitUp();
  await call('POST', '/v1/policies', { document: policy });
  await call('PUT', '/v1/policies/maintenance-window/tests', { tests: [night] });
  await call('POST', '/v1/policies/maintenance-window/publish', {});

  browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 }, acceptDownloads: true });
  const problems = [];
  page.on('pageerror', e => problems.push(`page error: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error' && !/status of 404/.test(m.text()) && !m.text().includes('401') && !m.text().includes('422')) problems.push(`console: ${m.text()}`); });
  page.on('response', r => { if (r.status() === 404 && !r.url().endsWith('/import')) problems.push(`404: ${r.url()}`); });
  const policies = page.getByRole('navigation', { name: 'Policies' });
  const downloaded = async click => {
    const [download] = await Promise.all([page.waitForEvent('download'), click()]);
    const file = join(dir, `dl-${Date.now()}-${download.suggestedFilename()}`);
    await download.saveAs(file);
    return { name: download.suggestedFilename(), text: readFileSync(file, 'utf8'), file };
  };

  await page.goto(base);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await policies.getByRole('link', { name: /maintenance-window/ }).click();
  await page.getByRole('heading', { name: 'maintenance-window', level: 1 }).waitFor();

  // Export the policy: the latest version, with its test case.
  const exported = await downloaded(() => page.getByRole('button', { name: 'Export', exact: true }).click());
  assert.equal(exported.name, 'maintenance-window.policy.json');
  const envelope = JSON.parse(exported.text);
  assert.equal(envelope.format, 'dastur.export/v1');
  assert.equal(envelope.policies.length, 1);
  assert.equal(envelope.policies[0].source, 'version 1');
  assert.equal(envelope.policies[0].document.id, 'maintenance-window');
  assert.deepEqual(envelope.policies[0].tests, [night]);

  // Export the rules, then add them to the same policy: the ids clash and
  // are renamed, and the change is unsaved until the author saves.
  const rules = await downloaded(() => page.getByRole('button', { name: 'Export rules' }).click());
  assert.equal(rules.name, 'maintenance-window.rules.json');
  const rulesFile = JSON.parse(rules.text);
  assert.equal(rulesFile.format, 'dastur.rules/v1');
  assert.deepEqual(rulesFile.rules.map(r => r.id), ['night', 'early']);
  assert.equal(rulesFile.combinator, 'first-match');

  await page.getByLabel('Rules file to import').setInputFiles(rules.file);
  await page.getByText(/has 2 rules/).waitFor();
  await page.getByRole('radio', { name: 'Add to the end' }).check();
  await page.getByRole('button', { name: 'Import rules' }).click();
  await page.getByText(/night → night-2, early → early-2/).waitFor();
  await page.getByText(/unsaved changes/).waitFor();
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();
  await page.getByRole('button', { name: 'Save draft' }).click();
  await page.getByText('Draft saved.').waitFor();
  let draft = await call('GET', '/v1/policies/maintenance-window/draft');
  assert.deepEqual(draft.document.body.rules.map(r => r.id), ['night', 'early', 'night-2', 'early-2']);

  // A file that is not a rules file is refused and changes nothing.
  const bad = join(dir, 'bad-rules.json');
  writeFileSync(bad, JSON.stringify({ format: 'something-else', rules: [{ id: 'x' }] }));
  await page.getByLabel('Rules file to import').setInputFiles(bad);
  await page.getByText(/Unsupported format/).waitFor();
  assert.equal(await page.getByRole('button', { name: 'Import rules' }).isDisabled(), true);

  // Replace the rules with the file's.
  await page.getByLabel('Rules file to import').setInputFiles(rules.file);
  await page.getByRole('radio', { name: 'Replace the rules' }).check();
  await page.getByRole('button', { name: 'Import rules' }).click();
  await page.getByText(/2 rules replace the rules/).waitFor();
  await page.getByRole('button', { name: 'Save draft' }).click();
  await page.getByText('Draft saved.').waitFor();
  draft = await call('GET', '/v1/policies/maintenance-window/draft');
  assert.deepEqual(draft.document.body.rules.map(r => r.id), ['night', 'early']);

  // Import page: an export file of another Studio. The policy it holds is
  // new here; the one that exists is a conflict until the author chooses.
  const other = structuredClone(envelope.policies[0]);
  other.document.id = 'imported-window';
  other.document.description = 'From elsewhere';
  const file = {
    format: 'dastur.export/v1', exportedAt: '2026-12-14T09:00:00Z',
    policies: [other, { document: policy, tests: [night] }], outcomeTypes: [],
  };
  const importFile = join(dir, 'import.json');
  writeFileSync(importFile, JSON.stringify(file));
  await page.getByRole('button', { name: 'Import', exact: true }).click();
  await page.getByRole('heading', { name: 'Import policies' }).waitFor();
  const form = page.getByRole('main');
  assert.equal(await form.getByRole('button', { name: 'Import', exact: true }).isDisabled(), true, 'nothing is imported before the check');
  await page.getByLabel('Export file').setInputFiles(importFile);
  await page.getByRole('button', { name: 'Check the import' }).click();
  await page.getByText('The import would not go through').waitFor();
  await page.getByText('Already exists', { exact: true }).waitFor();
  assert.equal(await form.getByRole('button', { name: 'Import', exact: true }).isDisabled(), true, 'a conflict stops the import');
  assert.equal((await call('GET', '/v1/policies')).policies.length, 1, 'the check stored nothing');

  await page.getByRole('radio', { name: /Skip it/ }).check();
  await page.getByRole('button', { name: 'Check the import' }).click();
  await page.getByText('This is what the import would do').waitFor();
  await page.getByText('Left as it is', { exact: true }).waitFor();
  await page.getByText('Will be created as a draft', { exact: true }).waitFor();
  assert.equal((await call('GET', '/v1/policies')).policies.length, 1, 'the check stored nothing');
  await form.getByRole('button', { name: 'Import', exact: true }).click();
  await page.getByRole('heading', { name: 'Imported', exact: true }).waitFor();
  const imported = await call('GET', '/v1/policies/imported-window/draft');
  assert.equal(imported.document.description, 'From elsewhere');
  assert.equal(imported.revision, 1);
  assert.deepEqual((await call('GET', '/v1/policies/imported-window/tests')).tests, [night]);
  assert.equal((await call('GET', '/v1/policies/imported-window')).latestVersion, undefined, 'an import publishes nothing');
  await policies.getByRole('link', { name: /imported-window/ }).waitFor();

  // Pasting a policy document works the same way, and an error in it is
  // reported at the check.
  await page.getByRole('button', { name: 'Import', exact: true }).first().click();
  await page.getByLabel('Or paste the JSON').fill(JSON.stringify({ ...policy, id: 'pasted-window', default: { outcome: 'NOPE' } }));
  await page.getByRole('radio', { name: /Stop and report/ }).check();
  await page.getByRole('button', { name: 'Check the import' }).click();
  await page.getByText('The import would not go through').waitFor();
  await page.getByText('Cannot be imported', { exact: true }).waitFor();
  await page.getByLabel('Or paste the JSON').fill(JSON.stringify({ ...policy, id: 'pasted-window' }));
  await page.getByRole('button', { name: 'Check the import' }).click();
  await page.getByText('This is what the import would do').waitFor();
  await form.getByRole('button', { name: 'Import', exact: true }).click();
  await page.getByRole('heading', { name: 'Imported', exact: true }).waitFor();
  await call('GET', '/v1/policies/pasted-window/draft');

  // A decision table as CSV (FEAT-013.4): export, change a row and add one
  // in the file, import it in place of the rows, save.
  await call('POST', '/v1/policies', { document: feeTable });
  await call('POST', '/v1/policies/transfer-fee-table/publish', {});
  await page.goto(base);
  await policies.getByRole('link', { name: /transfer-fee-table/ }).click();
  await page.getByRole('heading', { name: 'transfer-fee-table', level: 1 }).waitFor();
  const csv = await downloaded(() => page.getByRole('button', { name: 'Export CSV' }).click());
  assert.equal(await page.getByRole('button', { name: 'Export rules' }).count(), 0, 'a table has no rules card');
  assert.equal(csv.name, 'transfer-fee-table.table.csv');
  assert.equal(csv.text, feeCSV);
  const edited = join(dir, 'fee.csv');
  writeFileSync(edited, feeCSV.replace(',1.5,', ',2.25,') + 'platinum,,,"input.tier == ""gold""",input.amount > 5000.0,0,,Large gold transfers,\n');
  await page.getByLabel('CSV file to import').setInputFiles(edited);
  await page.getByText(/fee\.csv has 4 rows/).waitFor();
  await page.getByRole('button', { name: 'Replace the rows' }).click();
  await page.getByText(/4 rows replace the rows of the table/).waitFor();
  await page.getByText(/unsaved changes/).waitFor();
  await page.getByRole('button', { name: 'Save draft' }).click();
  await page.getByText('Draft saved.').waitFor();
  draft = await call('GET', '/v1/policies/transfer-fee-table/draft');
  assert.deepEqual(draft.document.body.rows.map(r => r.id), ['gold-any', 'standard-small', 'standard-large', 'platinum']);
  assert.equal(draft.document.body.rows[1].then.outcome, 2.25);
  assert.deepEqual(draft.document.body.columns, feeTable.body.columns);
  assert.equal(draft.document.body.hitPolicy, 'unique');
  // A file with a mistake is refused with its line, and changes nothing.
  const badCSV = join(dir, 'bad.csv');
  writeFileSync(badCSV, 'id,when:tier,outcome,outcomeExpr\nx,true,1,input.amount\n');
  await page.getByLabel('CSV file to import').setInputFiles(badCSV);
  await page.getByText(/bad\.csv: Line 2: the row has both outcome and outcomeExpr/).waitFor();
  assert.equal(await page.getByRole('button', { name: 'Replace the rows' }).isDisabled(), true);

  assert.deepEqual(problems, [], 'the page logged errors');
  console.log('Transfer e2e passed: a policy and its rules were exported as files, rules were added and replaced in the editor with clashing ids renamed, and an export file was checked, then imported as drafts, with a conflict, a skip and a pasted document; a decision table went to CSV and back');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  studio.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
