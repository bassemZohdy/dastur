// Browser test of the Models page (FEAT-022.6, read-only): the list with
// kind, locality, pin, version, approval and the state in each environment
// with node counts; the detail with questions, defaults and the instances
// behind the state; markup in the declaration shown as text. It builds and
// starts the real Studio binary with an in-memory Registry.
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const { chromium } = createRequire(import.meta.url)('playwright');

const repo = fileURLToPath(new URL('../..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-models-'));
const bin = join(dir, 'studio');
const port = 23000 + Math.floor(Math.random() * 1000);
const token = 'ui-e2e-token-0123456789abcdef';
const bundleKey = 'bundle-e2e-key-0123456789abcdef';
const base = `http://127.0.0.1:${port}`;
const shots = process.env.SCREENSHOT_DIR;

execFileSync('go', ['build', '-o', bin, './studio-api/cmd/studio'], { cwd: repo, stdio: 'inherit' });
const studio = spawn(bin, [], {
  env: {
    PATH: process.env.PATH, DASTUR_STUDIO_REGISTRY_STORE: 'memory', DASTUR_STUDIO_AUTH_TOKEN: token,
    DASTUR_STUDIO_INTERFACES_LISTEN: `127.0.0.1:${port}`, DASTUR_STUDIO_LOG_LEVEL: 'warn',
    DASTUR_STUDIO_ENVIRONMENTS: 'dev,prod', DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY: bundleKey,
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

// A node's bundle poll with the health of its models, as Verdict sends it.
const report = (env, instance, models) => fetch(`${base}/v1/bundles/latest?environment=${env}`, {
  headers: { Authorization: `Bearer ${bundleKey}`, 'X-Verdict-Instance': instance, 'X-Verdict-Interval': '600', 'X-Verdict-Models': JSON.stringify({ m: models }) },
});

const markup = '<img src=x onerror="window.pwned=1">';

let browser;
let failed = false;
try {
  await waitUp();
  await call('PUT', '/v1/models/fraud-signal', {
    kind: 'system-one', locality: 'external', pinnedModel: 'jev-1.14.0',
    questions: [
      { id: 'is-fraud', type: 'yes-no', instructions: `Does it show fraud? ${markup}` },
      { id: 'channel', type: 'choice', instructions: 'Through which channel?', options: ['web', 'mobile', 'branch'] },
    ],
    defaults: { timeout: '800ms', breaker: { failures: 5, cooldown: '30s' }, onUnavailable: 'indeterminate' },
    notes: `Data handling: ${markup}`,
  });
  await call('PUT', '/v1/models/local-screen', {
    kind: 'system-one', locality: 'internal', pinnedModel: 'screen-2026-01',
    questions: [{ id: 'toxic', type: 'yes-no' }],
  });
  await call('PUT', '/v1/models/local-screen', {
    kind: 'system-one', locality: 'internal', pinnedModel: 'screen-2026-02',
    questions: [{ id: 'toxic', type: 'yes-no' }],
  });
  // Health: dev has one node that cannot reach fraud-signal; prod has one
  // that answers and one that sees another model than the pin.
  assert.ok((await report('dev', 'node-1', [{ n: 'fraud-signal', s: 'unreachable', p: 'fail' }])).status < 500);
  assert.ok((await report('prod', 'node-2', [{ n: 'fraud-signal', s: 'healthy', c: 5, f: 0, l: 12, i: 'jev-1.14.0', p: 'ok' }])).status < 500);
  assert.ok((await report('prod', 'node-3', [{ n: 'fraud-signal', s: 'drifted', c: 5, f: 0, l: 12, i: 'jev-1.15.0' }])).status < 500);

  browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const problems = [];
  page.on('pageerror', e => problems.push(`page error: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error' && !m.text().includes('401') && !m.text().includes('404')) problems.push(`console: ${m.text()}`); });
  const shot = async name => { if (shots) await page.screenshot({ path: join(shots, `${name}.png`), fullPage: true }); };

  await page.goto(base);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Models', exact: true }).click();
  await page.getByRole('heading', { name: 'Models', level: 1 }).waitFor();

  // The list.
  const fraud = page.getByTestId('models').getByRole('row', { name: /fraud-signal/ });
  await fraud.waitFor();
  const cells = await fraud.getByRole('cell').allTextContents();
  assert.deepEqual(cells.slice(0, 5), ['system-one', 'external', 'jev-1.14.0', '1', 'waiting for approval']);
  const text = (await fraud.innerText());
  assert.match(text, /Unreachable\s*1 unreachable/, 'dev state with its node count');
  assert.match(text, /Drifted\s*1 drifted, 1 healthy/, 'prod state with its node counts');
  const local = page.getByTestId('models').getByRole('row', { name: /local-screen/ });
  assert.deepEqual((await local.getByRole('cell').allTextContents()).slice(0, 5), ['system-one', 'internal', 'screen-2026-02', '2', 'not needed']);
  assert.match(await local.innerText(), /no node reports it/);
  await shot('models-list');

  // The detail: questions, defaults, the state and the instance that drifted.
  await page.getByRole('link', { name: 'fraud-signal' }).click();
  await page.getByRole('heading', { name: 'fraud-signal', level: 1 }).waitFor();
  const questions = page.getByTestId('questions');
  await questions.getByRole('row', { name: /channel/ }).getByText('web, mobile, branch').waitFor();
  await page.getByText('Timeout: 800ms').waitFor();
  await page.getByText('Breaker: 5 failures, cooldown 30s').waitFor();
  const prod = page.getByTestId('health').getByRole('row', { name: /^prod/ });
  await prod.getByText('Drifted', { exact: true }).waitFor();
  await prod.getByText('node-3').waitFor();
  assert.equal(await prod.getByText('node-2').count(), 0, 'a healthy instance is not marked as drifted');
  await page.getByTestId('health').getByRole('row', { name: /^dev/ }).getByText('Unreachable', { exact: true }).waitFor();

  // Markup in the declaration is text.
  assert.equal(await page.getByTestId('notes').innerText(), `Data handling: ${markup}`);
  await questions.getByText(`Does it show fraud? ${markup}`).waitFor();
  assert.equal(await page.locator('main img').count(), 0, 'no element was made from the markup');
  assert.equal(await page.evaluate(() => window.pwned), undefined, 'the markup did not run');
  await shot('models-detail');

  // A model that no node reports says so; one that does not exist says so.
  await page.getByRole('link', { name: 'All models' }).click();
  await page.getByRole('link', { name: 'local-screen' }).click();
  await page.getByTestId('health-empty').waitFor();
  await page.goto(`${base}/models/nothing-here`);
  await page.getByText('There is no model with this name.').waitFor();

  assert.deepEqual(problems, [], 'the page logged errors');
  console.log('Models e2e passed: the list shows kind, locality, pin, version, approval and the state with node counts per environment; the detail shows questions, defaults and the drifted instance; markup is shown as text');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  studio.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
