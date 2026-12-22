// Browser test of the evaluator leaf picking a declared model (FEAT-022.8):
// the defaults are copied into the leaf (never linked), the classify labels
// come from the questions, a changed default stays in the leaf, a saved
// leaf reopens with the same values, the policy has no reference to the
// declaration, and an evaluator without a declaration works as before. It
// builds and starts the real Studio binary with an in-memory Registry.
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const { chromium } = createRequire(import.meta.url)('playwright');

const repo = fileURLToPath(new URL('../..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-leaf-'));
const bin = join(dir, 'studio');
const port = 24000 + Math.floor(Math.random() * 1000);
const token = 'ui-e2e-token-0123456789abcdef';
const base = `http://127.0.0.1:${port}`;
const shots = process.env.SCREENSHOT_DIR;

execFileSync('go', ['build', '-o', bin, './studio-api/cmd/studio'], { cwd: repo, stdio: 'inherit' });
const studio = spawn(bin, [], {
  env: {
    PATH: process.env.PATH, DASTUR_STUDIO_REGISTRY_STORE: 'memory', DASTUR_STUDIO_AUTH_TOKEN: token,
    DASTUR_STUDIO_INTERFACES_LISTEN: `127.0.0.1:${port}`, DASTUR_STUDIO_LOG_LEVEL: 'warn',
  },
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

const markup = '<img src=x onerror="window.pwned=1">';

let browser;
let failed = false;
try {
  await waitUp();
  await call('PUT', '/v1/models/local-screen', {
    kind: 'system-one', locality: 'internal', pinnedModel: 'screen-2026-02',
    questions: [
      { id: 'toxic', type: 'yes-no', instructions: markup },
      { id: 'channel', type: 'choice', options: ['web', 'mobile'] },
      { id: 'risk', type: 'scale', levels: ['low', 'high'] },
    ],
    defaults: { timeout: '800ms', breaker: { failures: 3, cooldown: '20s' }, onUnavailable: 'skip' },
    notes: markup,
  });

  browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const problems = [];
  page.on('pageerror', e => problems.push(`page error: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error' && !m.text().includes('401')) problems.push(`console: ${m.text()}`); });
  page.on('dialog', d => d.accept());

  await page.goto(base);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('button', { name: 'New policy' }).first().click();
  await page.getByRole('radio', { name: /Guardrail/ }).check();
  await page.getByLabel('Policy id').fill('leaf-policy');
  await page.getByRole('button', { name: 'Create draft' }).click();
  await page.getByRole('heading', { name: 'leaf-policy', level: 1 }).waitFor();
  await page.getByRole('button', { name: 'Add field' }).click();
  await page.getByLabel('Name of field 1').fill('tool');
  await page.getByLabel('Name of field 1').blur();

  const rawLeaves = async () => {
    await page.getByRole('tab', { name: 'Raw JSON' }).click();
    const doc = JSON.parse(await page.getByLabel('Document (JSON)').inputValue());
    await page.getByRole('tab', { name: 'Edit' }).click();
    return doc.body.rules.filter(r => r.kind === 'evaluator');
  };
  const leaf = i => page.locator('fieldset.rule').filter({ hasText: 'evaluator' }).nth(i);

  // Picking the model fills the leaf from the defaults.
  await page.getByRole('button', { name: 'Ask an evaluator' }).click();
  const one = leaf(0);
  await one.getByLabel('Declared model').selectOption('local-screen');
  assert.equal(await one.getByLabel('Evaluator', { exact: true }).inputValue(), 'local-screen');
  assert.equal(await one.getByLabel('Type', { exact: true }).inputValue(), 'classifier');
  assert.equal(await one.getByLabel('Wait at most').inputValue(), '800ms');
  assert.equal(await one.getByLabel('Circuit breaker: failures in a row').inputValue(), '3');
  assert.equal(await one.getByLabel('Circuit breaker: cooldown').inputValue(), '20s');
  assert.equal(await one.getByLabel('When it does not answer', { exact: true }).inputValue(), 'skip');
  // The labels come from the questions.
  assert.deepEqual(await one.locator('datalist[id$=-labels] option').evaluateAll(os => os.map(o => o.getAttribute('value'))),
    ['toxic', 'channel:web', 'channel:mobile', 'risk:low', 'risk:high']);
  await one.getByText('Labels of local-screen: toxic, channel:web, channel:mobile, risk:low, risk:high').waitFor();
  assert.equal(await one.getByLabel('Label 1', { exact: true }).inputValue(), 'toxic');
  await one.getByLabel('Label 1', { exact: true }).fill('channel:mobile');
  await one.getByLabel('Label 1', { exact: true }).fill('toxic');
  await one.getByLabel('Text to classify').fill('tool');
  await one.getByLabel('Input fields to send').fill('tool, amount');
  await one.getByLabel('Score of label 1 is at least').fill('0.7');
  await one.getByLabel('Reason of label 1').fill('Toxic text');
  await one.getByLabel('Outcome of label 1').selectOption('DENY');

  // A default changed in the leaf stays in the leaf.
  await one.getByLabel('Wait at most').fill('1s');
  await one.getByLabel('Circuit breaker: failures in a row').fill('7');
  await one.getByLabel('When it does not answer', { exact: true }).selectOption('fixed');
  await one.getByLabel('Outcome when it does not answer').selectOption('DENY');
  await one.getByLabel('Reason when it does not answer').fill('Screen is down');
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();
  const declared = await call('GET', '/v1/models/local-screen');
  assert.equal(declared.defaults.timeout, '800ms', 'the declaration is not changed by the leaf');
  assert.equal(declared.version, 1);
  await one.getByLabel('Declared model').selectOption('local-screen'); // picking again copies the defaults again
  assert.equal(await one.getByLabel('Wait at most').inputValue(), '800ms');
  await one.getByLabel('Wait at most').fill('1s');
  await one.getByLabel('Circuit breaker: failures in a row').fill('7');
  await one.getByLabel('When it does not answer', { exact: true }).selectOption('fallback');
  await one.getByLabel('Fallback evaluator').fill('other-screen');
  await one.getByLabel('When it does not answer', { exact: true }).selectOption('fixed');
  await one.getByLabel('Outcome when it does not answer').selectOption('DENY');
  await one.getByLabel('Reason when it does not answer').fill('Screen is down');
  await one.getByLabel('Label 1', { exact: true }).fill('toxic');
  await one.getByLabel('Text to classify').fill('tool');
  await one.getByLabel('Input fields to send').fill('tool, amount');

  // An evaluator with no declaration is typed by name and works as before.
  await page.getByRole('button', { name: 'Ask an evaluator' }).click();
  const two = leaf(1);
  await two.getByLabel('Evaluator', { exact: true }).fill('risk-engine');
  await two.getByLabel('Wait at most').fill('300ms');
  assert.equal(await two.getByLabel('When it does not answer', { exact: true }).inputValue(), 'indeterminate');
  assert.equal(await two.getByLabel('Input fields to send').count(), 0);
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();

  const expected = {
    kind: 'evaluator', id: 'rule-2', evaluator: 'local-screen', type: 'classifier', timeout: '1s',
    breaker: { failures: 7, cooldown: '20s' },
    onUnavailable: { mode: 'fixed', outcome: 'DENY', reason: 'Screen is down' },
    params: { state: ['tool', 'amount'] },
    classify: { text: 'tool', labels: [{ label: 'toxic', atLeast: 0.7, then: { outcome: 'DENY', reason: 'Toxic text' } }] },
  };
  const plain = { kind: 'evaluator', id: 'rule-3', evaluator: 'risk-engine', type: 'engine', timeout: '300ms' };
  assert.deepEqual(await rawLeaves(), [expected, plain]);

  // Saved and reopened, the leaf shows the same values.
  await page.getByRole('button', { name: 'Save draft' }).click();
  await page.getByText('Draft saved.').waitFor();
  await page.reload();
  await page.getByRole('heading', { name: 'leaf-policy', level: 1 }).waitFor();
  const again = leaf(0);
  await again.getByLabel('Evaluator', { exact: true }).waitFor();
  assert.equal(await again.getByLabel('Declared model').inputValue(), 'local-screen');
  assert.equal(await again.getByLabel('Wait at most').inputValue(), '1s');
  assert.equal(await again.getByLabel('Circuit breaker: failures in a row').inputValue(), '7');
  assert.equal(await again.getByLabel('Circuit breaker: cooldown').inputValue(), '20s');
  assert.equal(await again.getByLabel('When it does not answer', { exact: true }).inputValue(), 'fixed');
  assert.equal(await again.getByLabel('Reason when it does not answer').inputValue(), 'Screen is down');
  assert.equal(await again.getByLabel('Input fields to send').inputValue(), 'tool, amount');
  assert.equal(await leaf(1).getByLabel('Evaluator', { exact: true }).inputValue(), 'risk-engine');
  assert.deepEqual(await rawLeaves(), [expected, plain]);
  // The policy holds values only: nothing of the declaration is in it.
  const draft = await call('GET', '/v1/policies/leaf-policy/draft');
  const saved = JSON.stringify(draft.document ?? draft);
  for (const word of ['pinnedModel', 'screen-2026-02', 'questions', 'locality', 'channel', 'instructions']) assert.ok(!saved.includes(word), `the policy mentions ${word}`);

  // An llm is used by an agent leaf, and that leaf names the fields it is sent (FEAT-027).
  await call('PUT', '/v1/models/local-llm', { kind: 'llm', locality: 'internal', pinnedModel: 'llm-2026-06', defaults: { timeout: '2s' } });
  // The list of declared models is read every few seconds: reload to see the new one.
  await page.reload();
  await page.getByRole('heading', { name: 'leaf-policy', level: 1 }).waitFor();
  await page.getByRole('button', { name: 'Ask an evaluator' }).click();
  const three = leaf(2);
  await three.getByLabel('Declared model').selectOption('local-llm');
  assert.equal(await three.getByLabel('Type', { exact: true }).inputValue(), 'agent');
  await three.getByText('Required for a declared llm').waitFor();
  await three.getByLabel('Input fields sent').fill('tool, amount');
  const llm = (await rawLeaves()).find(l => l.evaluator === 'local-llm');
  assert.deepEqual(llm, { kind: 'evaluator', id: 'rule-4', evaluator: 'local-llm', type: 'agent', timeout: '2s', send: ['tool', 'amount'] });
  await three.getByLabel('Input fields sent').fill('');
  assert.equal((await rawLeaves()).find(l => l.evaluator === 'local-llm').send, undefined, 'an empty list is not written');
  await three.getByLabel('Input fields sent').fill('tool, amount');

  // Markup in a declaration is text, wherever it is shown.
  assert.equal(await page.locator('main img').count(), 0);
  assert.equal(await page.evaluate(() => window.pwned), undefined);

  assert.deepEqual(problems, [], 'the page logged errors');
  console.log('Model leaf e2e passed: picking a model fills the defaults and the labels; a changed default stays in the leaf; the saved leaf reopens the same; the policy holds no reference to the declaration; an undeclared evaluator works as before');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  studio.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
