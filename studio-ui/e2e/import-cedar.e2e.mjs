// Browser test of the Cedar import (FEAT-018.5): a Cedar policy set is chosen
// as a file, given a policy id, checked and imported as a shadow-mode draft
// whose History shows where it came from, with its standing warnings. A policy
// set outside the subset is pasted and refused: it creates nothing. It builds
// and starts the real Studio binary with an in-memory Registry.
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const { chromium } = createRequire(import.meta.url)('playwright');

const repo = fileURLToPath(new URL('../..', import.meta.url));
const cedarFile = fileURLToPath(new URL('./import-cedar-access.cedar', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-import-cedar-'));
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
  return { status: r.status, body: text ? JSON.parse(text) : undefined };
};
const must = async (method, path, body) => {
  const r = await call(method, path, body);
  assert.ok(r.status < 300, `${method} ${path}: ${r.status} ${JSON.stringify(r.body)}`);
  return r.body;
};

let browser;
let failed = false;
try {
  await waitUp();
  browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const problems = [];
  page.on('pageerror', e => problems.push(`page error: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error' && !m.text().includes('401') && !m.text().includes('422')) problems.push(`console: ${m.text()}`); });
  const policies = page.getByRole('navigation', { name: 'Policies' });
  const form = page.getByRole('main');

  await page.goto(base);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();

  // A Cedar file by its name: detected, said so, and given a policy id.
  await page.getByRole('button', { name: 'Import', exact: true }).click();
  await page.getByRole('heading', { name: 'Import policies' }).waitFor();
  await page.getByLabel('Export file').setInputFiles(cedarFile);
  await page.getByText('Cedar policies, subset cedar/1').waitFor();
  assert.equal(await page.getByLabel('Language of the file').inputValue(), 'auto', 'the language is detected by default');
  assert.equal(await form.getByRole('button', { name: 'Check the import' }).isDisabled(), true, 'a check needs a policy id');
  await page.getByLabel('Policy id').fill('Not Valid');
  await page.getByText('The policy id is not valid.').waitFor();
  await page.getByLabel('Policy id').fill('docs-access');

  // The check shows the draft and the standing warnings, and stores nothing.
  await form.getByRole('button', { name: 'Check the import' }).click();
  await page.getByText('This is what the import would do').waitFor();
  await page.getByText('1 draft to be made, 0 policy sets refused.').waitFor();
  const warnings = page.getByLabel('Warnings of docs-access');
  for (const code of ['CEDAR_ERROR_SKIPPED', 'ENTITY_DATA_NOT_IMPORTED', 'EQUIVALENCE_NOT_CHECKED']) {
    await warnings.getByText(code).waitFor();
  }
  assert.equal((await call('GET', '/v1/policies/docs-access/draft')).status, 404, 'the check stored nothing');

  // The import: a shadow-mode draft, with a deny-overrides rule set of three rules.
  await form.getByRole('button', { name: 'Import', exact: true }).click();
  await page.getByRole('heading', { name: 'Imported', exact: true }).waitFor();
  const draft = await must('GET', '/v1/policies/docs-access/draft');
  assert.equal(draft.document.mode, 'shadow', 'the draft is in shadow mode');
  assert.equal(draft.document.body.combinator, 'deny-overrides', 'the rules are deny-overrides');
  assert.equal(draft.document.body.rules.length, 3, 'one rule per policy of the set');
  assert.equal(draft.document.default.outcome, 'DENY');
  assert.equal((await must('GET', '/v1/policies/docs-access')).latestVersion, undefined, 'an import publishes nothing');
  await policies.getByRole('link', { name: /docs-access/ }).waitFor();

  // The History of the policy: where it came from, with its warnings.
  await page.goto(`${base}/policies/docs-access`);
  await page.getByRole('heading', { name: 'docs-access', level: 1 }).waitFor();
  await page.getByRole('tab', { name: 'History' }).click();
  const card = page.getByRole('region', { name: 'Where the policy came from' });
  await card.getByRole('heading', { name: /Imported from Cedar \(subset cedar\/1\)/ }).waitFor();
  await card.getByLabel('Warnings of the import').getByText('ENTITY_DATA_NOT_IMPORTED').waitFor();
  await card.getByText('The draft may have changed since the import.').waitFor();

  // A policy set outside the subset is pasted: refused, and nothing is stored.
  await page.goto(base);
  await page.getByRole('button', { name: 'Import', exact: true }).click();
  await page.getByLabel('Or paste the JSON, the DMN, the Cedar or the Rego text').fill('permit (principal in Group::"admins", action, resource);');
  await page.getByLabel('Policy id').fill('refused-set');
  await form.getByRole('button', { name: 'Check the import' }).click();
  await page.getByText('1 policy set refused.').waitFor();
  await page.getByLabel('Refusals of refused-set').getByText('SCOPE_IN').waitFor();
  await form.getByRole('button', { name: 'Import', exact: true }).click();
  // Nothing is stored, so nothing is applied: the report says so.
  await page.getByRole('heading', { name: 'Nothing was imported', exact: true }).waitFor();
  await page.getByText('0 drafts made, 1 policy set refused.').waitFor();
  assert.equal((await call('GET', '/v1/policies/refused-set/draft')).status, 404, 'a refused policy set is not stored');

  assert.deepEqual(problems, [], 'the page logged errors');
  console.log('Import Cedar e2e passed: a Cedar file was detected, given a policy id, checked with its standing warnings and imported as a shadow-mode deny-overrides draft, whose History shows where it came from; a pasted policy set outside the subset was refused and stored nowhere');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  studio.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
