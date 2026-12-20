// Browser test of the DMN import (FEAT-018.6): a DMN file with one good and
// one refused decision goes through the Import page. The check shows the
// warnings and the refusal, the import makes the good decision a draft in
// shadow mode, and the policy's History shows where it came from with its
// warnings, and that a later edit of the draft is said. It builds and starts
// the real Studio binary with an in-memory Registry.
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const { chromium } = createRequire(import.meta.url)('playwright');

const repo = fileURLToPath(new URL('../..', import.meta.url));
const dmnFile = fileURLToPath(new URL('./import-dmn-mixed.dmn', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-import-dmn-'));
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
  page.on('console', m => { if (m.type() === 'error' && !/status of 404/.test(m.text()) && !m.text().includes('401') && !m.text().includes('422')) problems.push(`console: ${m.text()}`); });
  page.on('response', r => { if (r.status() === 404 && !r.url().endsWith('/import')) problems.push(`404: ${r.url()}`); });
  const policies = page.getByRole('navigation', { name: 'Policies' });

  await page.goto(base);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();

  // The Import page: a DMN file is recognised and said so. Studio has no
  // namespaces here, so there is no namespace choice, and no profiles.
  await page.getByRole('button', { name: 'Import', exact: true }).click();
  await page.getByRole('heading', { name: 'Import policies' }).waitFor();
  await page.getByLabel('Export file').setInputFiles(dmnFile);
  await page.getByText('DMN decision tables, subset dmn/1').waitFor();
  assert.equal(await page.getByLabel('Namespace of the drafts').count(), 0, 'no namespace choice without namespaces');
  assert.equal(await page.getByText('Include profiles').count(), 0, 'no profiles for a DMN file');

  // The check: the good decision would be a draft, the other is refused, and
  // both the warnings and the refusal are listed under their policy.
  const form = page.getByRole('main');
  await page.getByRole('button', { name: 'Check the import' }).click();
  await page.getByText('This is what the import would do').waitFor();
  await page.getByText('1 draft to be made, 1 decision refused.').waitFor();
  await page.getByText('Will be created as a draft', { exact: true }).waitFor();
  await page.getByText('Refused: outside the subset, not imported', { exact: true }).waitFor();
  await page.getByLabel('Warnings of tier-discount').getByText('EQUIVALENCE_NOT_CHECKED').waitFor();
  await page.getByLabel('Refusals of any-hits').getByText('HIT_POLICY_ANY').waitFor();
  assert.equal(await form.getByRole('button', { name: 'Import', exact: true }).isDisabled(), false, 'a refused decision does not stop the import');
  assert.equal((await call('GET', '/v1/policies/tier-discount/draft')).status, 404, 'the check stored nothing');

  // The import: the good decision becomes a draft in shadow mode; the refused one is stored nowhere.
  await form.getByRole('button', { name: 'Import', exact: true }).click();
  await page.getByRole('heading', { name: 'Imported', exact: true }).waitFor();
  await page.getByText('1 draft made, 1 decision refused.').waitFor();
  const draft = await must('GET', '/v1/policies/tier-discount/draft');
  assert.equal(draft.document.mode, 'shadow', 'the draft is in shadow mode');
  assert.equal(draft.revision, 1);
  assert.equal((await call('GET', '/v1/policies/any-hits/draft')).status, 404, 'a refused decision is not stored');
  assert.equal((await must('GET', '/v1/policies/tier-discount')).latestVersion, undefined, 'an import publishes nothing');
  await policies.getByRole('link', { name: /tier-discount/ }).waitFor();

  // The policy's History: where it came from, with the warnings. Then an
  // edit of the draft is said.
  await page.goto(`${base}/policies/tier-discount`);
  await page.getByRole('heading', { name: 'tier-discount', level: 1 }).waitFor();
  await page.getByRole('tab', { name: 'History' }).click();
  const card = page.getByRole('region', { name: 'Where the policy came from' });
  await card.getByRole('heading', { name: /Imported from DMN \(subset dmn\/1\)/ }).waitFor();
  await card.getByText('The draft may have changed since the import.').waitFor();
  await card.getByLabel('Warnings of the import').getByText('EQUIVALENCE_NOT_CHECKED').waitFor();
  await card.getByText('The warnings do not block a publish').waitFor();

  await must('PUT', '/v1/policies/tier-discount/draft', { document: { ...draft.document, description: 'Edited after the import' }, revision: draft.revision });
  await page.goto(`${base}/policies/tier-discount`);
  await page.getByRole('tab', { name: 'History' }).click();
  await page.getByRole('region', { name: 'Where the policy came from' }).getByText('The draft was edited after the import').waitFor();

  assert.deepEqual(problems, [], 'the page logged errors');
  console.log('Import DMN e2e passed: a DMN file was checked with its warnings and its refusal, imported as a shadow-mode draft with the refused decision left out, and the History shows where the draft came from, with its warnings and the edit after the import');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  studio.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
