// Browser test of the Raw tab in YAML (FR-2.2). A policy is opened and its
// document is edited as YAML: a schema error shows live, the draft is saved,
// and after a reload the change shows in the form, in JSON and in YAML. A text
// that does not parse shows where, keeps its text when the format changes, and
// does not change the document, and saving is off until it parses.
// It builds and starts the real Studio binary with an in-memory Registry.
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const { chromium } = createRequire(import.meta.url)('playwright');

const repo = fileURLToPath(new URL('../..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-raw-yaml-'));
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
  await must('POST', '/v1/policies', { document: {
    id: 'raw-yaml', scope: { kind: 'agent-action' }, language: 'cel@1', mode: 'enforce',
    inputSchema: { type: 'object', properties: { tool: { type: 'string' } }, required: ['tool'] },
    outcomeType: { kind: 'enum', values: ['ALLOW', 'DENY'], closed: 'DENY', open: 'ALLOW' },
    body: { id: 'no-shell', when: 'input.tool == "shell"', then: { outcome: 'DENY', reason: 'Shell access is not allowed' } },
    default: { outcome: 'ALLOW' }, onIndeterminate: 'fail-closed',
  } });

  browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const problems = [];
  page.on('pageerror', e => problems.push(`page error: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error' && !m.text().includes('401') && !m.text().includes('422')) problems.push(`console: ${m.text()}`); });
  // Dialogs are accepted; the leave-page prompt is recorded by its type.
  page.on('dialog', d => d.accept());
  const formatButton = name => page.getByRole('group', { name: 'Text format' }).getByRole('button', { name, exact: true });
  const save = page.getByRole('button', { name: 'Save draft' });
  const draftMode = async () => (await must('GET', '/v1/policies/raw-yaml/draft')).document.mode;

  await page.goto(base);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();

  await page.goto(`${base}/policies/raw-yaml`);
  await page.getByRole('heading', { name: 'raw-yaml', level: 1 }).waitFor();
  await page.getByRole('tab', { name: 'Raw', exact: true }).click();
  assert.equal(await formatButton('JSON').getAttribute('aria-pressed'), 'true', 'the text starts as JSON');

  // Switch to YAML: the document is shown as YAML, with the keys in their order.
  await formatButton('YAML').click();
  const yamlBox = page.getByLabel('Document (YAML)');
  const yamlText = await yamlBox.inputValue();
  assert.match(yamlText, /^mode: enforce$/m, 'the YAML shows the mode');
  assert.ok(yamlText.indexOf('id: raw-yaml') < yamlText.indexOf('mode: enforce'), 'key order is kept');

  // A schema error shows live, and saving is not blocked by a valid text.
  await yamlBox.fill(yamlText.replace('mode: enforce', 'mode: sometimes'));
  await page.getByText(/to fix before publishing/).waitFor();
  assert.equal(await save.isDisabled(), false, 'a text that parses can be saved');

  // The fix is valid: the policy is valid and the draft is saved.
  await yamlBox.fill(yamlText.replace('mode: enforce', 'mode: shadow'));
  await page.getByText('Valid', { exact: true }).waitFor();
  await save.click();
  await page.getByText('Draft saved.').waitFor();
  assert.equal(await draftMode(), 'shadow', 'the draft has the change');

  // Reopen: the form, JSON and YAML all show the change.
  await page.goto(`${base}/policies/raw-yaml`);
  await page.getByRole('heading', { name: 'raw-yaml', level: 1 }).waitFor();
  assert.equal(await page.getByLabel('Mode').inputValue(), 'shadow', 'the form shows the change');
  await page.getByRole('tab', { name: 'Raw', exact: true }).click();
  assert.match(await page.getByLabel('Document (JSON)').inputValue(), /"mode": "shadow"/, 'JSON shows the change');
  await formatButton('YAML').click();
  assert.match(await page.getByLabel('Document (YAML)').inputValue(), /^mode: shadow$/m, 'YAML shows the change');

  // A text that does not parse: it says where, the document does not change,
  // saving is off, the text survives a change of format, and the form shows
  // the last valid document.
  const broken = (await page.getByLabel('Document (YAML)').inputValue()).replace('mode: shadow', 'mode: [shadow');
  await page.getByLabel('Document (YAML)').fill(broken);
  const problem = page.locator('.field-error', { hasText: 'Not valid YAML yet' });
  await problem.waitFor();
  assert.match(await problem.textContent(), /line \d+, column \d+/, 'the error has a line and a column');
  assert.equal(await save.isDisabled(), true, 'saving is off while the text does not parse');
  await formatButton('JSON').click();
  assert.equal(await page.getByLabel('Document (JSON)').inputValue(), broken, 'the text is kept when the format changes');
  await page.getByText('Not valid JSON yet').waitFor();
  await page.getByRole('tab', { name: 'Edit', exact: true }).click();
  assert.equal(await page.getByLabel('Mode').inputValue(), 'shadow', 'the form shows the last valid document');
  await page.getByText(/Save is off until it parses|Saving is off until it parses/).waitFor();
  assert.equal(await draftMode(), 'shadow', 'the stored draft did not change');

  // Fixing the text turns saving back on.
  await page.getByRole('tab', { name: 'Raw', exact: true }).click();
  await formatButton('YAML').click();
  await page.getByLabel('Document (YAML)').fill(broken.replace('mode: [shadow', 'mode: enforce'));
  await page.getByText('Valid', { exact: true }).waitFor();
  assert.equal(await save.isDisabled(), false, 'saving is on again');

  // A plain scalar that Go reads as another value is refused, with the reason.
  await yamlBox.fill(yamlText.replace('mode: enforce', 'mode: 0777'));
  await page.locator('.field-error', { hasText: 'read differently by other YAML tools' }).waitFor();
  // The form still shows the last valid document; its tab says the Raw text replaces its changes.
  await page.getByRole('tab', { name: 'Edit', exact: true }).click();
  await page.getByText('Changes made here are replaced by the Raw text once it parses.').waitFor();
  assert.equal(await page.getByLabel('Mode').inputValue(), 'enforce', 'the form keeps the last valid document');
  // Undo goes back to the stored document, though the text does not parse.
  await page.getByRole('button', { name: 'Undo changes', exact: true }).click();
  await page.getByRole('tab', { name: 'Raw', exact: true }).click();
  assert.match(await page.getByLabel('Document (YAML)').inputValue(), /^mode: shadow$/m, 'the stored document is back');
  assert.equal(await page.locator('.field-error').count(), 0, 'the broken text is dropped');

  // A text that does not parse on an unchanged document still asks before leaving.
  await page.getByLabel('Document (YAML)').fill('mode: [shadow');
  await page.locator('.field-error', { hasText: 'Not valid YAML yet' }).waitFor();
  // The leave-page listener is attached in an effect after the error is painted, so the page settles first.
  await page.waitForTimeout(300);
  const leavePrompt = page.waitForEvent('dialog', { timeout: 10000 }).then(d => d.type()).catch(() => '');
  await page.goto(`${base}/policies/raw-yaml`).catch(() => { /* the prompt is accepted, which ends the navigation */ });
  assert.equal(await leavePrompt, 'beforeunload', 'leaving with a text that does not parse asks first');

  assert.deepEqual(problems, [], 'the page logged errors');
  console.log('Raw YAML e2e passed: a YAML edit showed a schema error live, the draft was saved and the change showed in the form, JSON and YAML after a reload; a text that does not parse showed its line and column, kept its text across a format change, left the document unchanged and kept saving off; a plain scalar that Go reads differently was refused with its reason; Undo went back to the stored document; and leaving with a text that does not parse asked first');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  studio.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
