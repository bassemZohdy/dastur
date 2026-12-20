// Browser test of the Models page (FEAT-022.6, 022.7): the list with kind,
// locality, pin, version, approval and the state in each environment with
// node counts; the detail with questions, defaults and the instances behind
// the state; markup in the declaration shown as text; then edit and create
// (errors by path, a new version), approve (SELF_APPROVAL, a stale version,
// the real approval), check now (fed by a stand-in node that echoes the
// token), the model warnings and the refusal of a promotion, and what a
// reader sees. Studio runs in oidc mode against a small key set served
// here, so that people can be told apart: the test mints their tokens. It
// builds and starts the real Studio binary with an in-memory Registry.
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createServer } from 'node:http';
import { generateKeyPairSync, sign } from 'node:crypto';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const { chromium } = createRequire(import.meta.url)('playwright');

const repo = fileURLToPath(new URL('../..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-models-'));
const bin = join(dir, 'studio');
const port = 23000 + Math.floor(Math.random() * 1000);
const clientId = 'policy-studio';
const idpPort = port + 1000;
const issuer = `http://127.0.0.1:${idpPort}`;
const bundleKey = 'bundle-e2e-key-0123456789abcdef';
const base = `http://127.0.0.1:${port}`;
const shots = process.env.SCREENSHOT_DIR;

// ---- who is who: an issuer with a key set, and tokens minted here ----------
const { publicKey, privateKey } = generateKeyPairSync('ec', { namedCurve: 'P-256' });
const b64 = v => Buffer.from(v).toString('base64url');
const jwt = (sub, roles) => {
  const now = Math.floor(Date.now() / 1000);
  const head = b64(JSON.stringify({ alg: 'ES256', typ: 'JWT', kid: 'k1' }));
  const body = b64(JSON.stringify({ iss: issuer, aud: clientId, sub, roles, iat: now, exp: now + 3000 }));
  return `${head}.${body}.${sign('sha256', Buffer.from(`${head}.${body}`), { key: privateKey, dsaEncoding: 'ieee-p1363' }).toString('base64url')}`;
};
const people = { ann: jwt('ann', ['admin']), bob: jwt('bob', ['reviewer']), vic: jwt('vic', ['viewer']) };
const token = people.ann;
const idp = createServer((req, res) => {
  const url = new URL(req.url, issuer);
  res.writeHead(200, { 'Content-Type': 'application/json' });
  if (url.pathname === '/.well-known/openid-configuration') return res.end(JSON.stringify({ issuer, jwks_uri: `${issuer}/keys`, authorization_endpoint: `${issuer}/authorize`, token_endpoint: `${issuer}/token` }));
  return res.end(JSON.stringify({ keys: [{ ...publicKey.export({ format: 'jwk' }), kid: 'k1', use: 'sig', alg: 'ES256' }] }));
});
await new Promise(r => idp.listen(idpPort, '127.0.0.1', r));

execFileSync('go', ['build', '-o', bin, './studio-api/cmd/studio'], { cwd: repo, stdio: 'inherit' });
const studio = spawn(bin, [], {
  env: {
    PATH: process.env.PATH, DASTUR_STUDIO_REGISTRY_STORE: 'memory', DASTUR_STUDIO_AUTH_MODE: 'oidc', DASTUR_STUDIO_AUTH_OIDC_ISSUER: issuer, DASTUR_STUDIO_AUTH_OIDC_AUDIENCE: clientId, DASTUR_STUDIO_AUTH_OIDC_CLIENT_ID: clientId,
    DASTUR_STUDIO_INTERFACES_LISTEN: `127.0.0.1:${port}`, DASTUR_STUDIO_LOG_LEVEL: 'warn',
    DASTUR_STUDIO_ENVIRONMENTS: 'dev,staging,prod', DASTUR_STUDIO_MODEL_CHECK: 'prod=block', DASTUR_STUDIO_INTERFACES_BUNDLES_API_KEY: bundleKey,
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
const report = (env, instance, models, t) => fetch(`${base}/v1/bundles/latest?environment=${env}`, {
  headers: { Authorization: `Bearer ${bundleKey}`, 'X-Verdict-Instance': instance, 'X-Verdict-Interval': '600', 'X-Verdict-Models': JSON.stringify(t ? { m: models, t } : { m: models }) },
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
  const watch = pg => {
    pg.on('pageerror', e => problems.push(`page error: ${e.message}`));
    pg.on('console', m => { if (m.type() === 'error' && !/status of (40[1349]|422|429)/.test(m.text())) problems.push(`console: ${m.text()}`); });
    pg.on('dialog', d => d.accept());
  };
  // Another person, in a window of their own.
  const as = async who => {
    const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 } });
    await ctx.addInitScript(t => sessionStorage.setItem('dastur.studio.token', t), people[who]);
    const pg = await ctx.newPage();
    watch(pg);
    return pg;
  };
  page.on('console', m => { if (m.type() === 'error' && !/status of 404/.test(m.text()) && !/status of (40[1349]|422|429)/.test(m.text())) problems.push(`console: ${m.text()}`); });
  // The 404 of a missing model is expected: this page is shown for it on purpose.
  page.on('response', r => { if (r.status() === 404 && !r.url().endsWith('/import') && !r.url().endsWith('/v1/models/nothing-here')) problems.push(`404: ${r.url()}`); });
  const shot = async name => { if (shots) await page.screenshot({ path: join(shots, `${name}.png`), fullPage: true }); };

  await page.addInitScript(t => sessionStorage.setItem('dastur.studio.token', t), people.ann);
  await page.goto(base);
  await page.getByRole('link', { name: 'Models', exact: true }).click();
  await page.getByRole('heading', { name: 'Models', level: 1 }).waitFor();

  // The list.
  const fraud = page.getByTestId('models').getByRole('row', { name: /fraud-signal/ });
  await fraud.waitFor();
  const cells = await fraud.getByRole('cell').allTextContents();
  assert.deepEqual(cells.slice(0, 5), ['system-one', 'external', 'jev-1.14.0', '1', 'not approved']);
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


  // ---- FEAT-022.7: edit, create, approve, check, warn --------------------
  await page.goto(`${base}/models/fraud-signal`);
  await page.getByRole('heading', { name: 'fraud-signal', level: 1 }).waitFor();
  watch(page);

  // A form with problems: each is shown next to its field, by path, and
  // nothing is stored.
  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  const form = page.getByRole('form', { name: 'Edit fraud-signal' });
  await form.getByLabel('Pinned model').fill('jev-latest');
  await form.getByRole('button', { name: 'Save as a new version' }).click();
  await form.locator('[data-path="pinnedModel"]').waitFor();
  await form.getByText('Not saved: the declaration has problems. Nothing changed.').waitFor();
  assert.equal((await call('GET', '/v1/models/fraud-signal')).version, 1, 'a refused edit stored nothing');
  await form.getByLabel('Pinned model').fill('jev-1.14.0');
  await form.getByLabel('Question id').first().fill('Not A Valid Id');
  await form.getByRole('button', { name: 'Save as a new version' }).click();
  await form.locator('[data-path="questions/0/id"]').waitFor();
  assert.equal(await form.locator('[data-path="pinnedModel"]').count(), 0, 'the old error is gone');
  // The markup the notes hold is in the text area as typed.
  assert.equal(await form.getByLabel('Notes').inputValue(), `Data handling: ${markup}`);

  // The fixed form stores version 2, and the approval is not part of it.
  await form.getByLabel('Question id').first().fill('is-fraud');
  await form.getByLabel('Notes').fill('Terms reviewed with the provider');
  await form.getByLabel('Default timeout').fill('900ms');
  await form.getByRole('button', { name: 'Save as a new version' }).click();
  await page.getByTestId('declaration').getByText('2', { exact: true }).waitFor();
  await page.getByText('Timeout: 900ms').waitFor();
  const v2 = await call('GET', '/v1/models/fraud-signal');
  assert.equal(v2.version, 2);
  assert.equal(v2.notes, 'Terms reviewed with the provider');
  assert.equal(v2.externalApproval, undefined);
  assert.equal(await page.getByTestId('approval').innerText(), 'not approved');
  await shot('models-edited');

  // Create from the list.
  await page.getByRole('link', { name: 'All models' }).click();
  await page.getByRole('button', { name: 'New model' }).click();
  const made = page.getByRole('form', { name: 'New model' });
  await made.getByLabel('Name', { exact: true }).fill('ui-made');
  await made.getByLabel('Pinned model').fill('ui-1.0.0');
  await made.getByRole('button', { name: 'Add a question' }).click();
  await made.getByLabel('Question id').fill('ok');
  await made.getByRole('button', { name: 'Add a question' }).click();
  await made.getByRole('group', { name: 'Question 2' }).getByLabel('Question id').fill('how');
  await made.getByRole('group', { name: 'Question 2' }).getByLabel('Question type').selectOption('scale');
  await made.getByRole('group', { name: 'Question 2' }).getByLabel('Levels').fill('low\nhigh');
  await made.getByRole('button', { name: 'Save as a new version' }).click();
  await page.getByRole('heading', { name: 'ui-made', level: 1 }).waitFor();
  const stored = await call('GET', '/v1/models/ui-made');
  assert.deepEqual([stored.version, stored.pinnedModel, stored.questions], [1, 'ui-1.0.0', [{ id: 'ok', type: 'yes-no' }, { id: 'how', type: 'scale', levels: ['low', 'high'] }]]);

  // Approving by the person who stored the version is refused.
  await page.goto(`${base}/models/fraud-signal`);
  await page.getByRole('button', { name: 'Approve version 2' }).click();
  await page.getByTestId('approve-note').getByText(/You stored this version, so you cannot approve it/).waitFor();
  assert.equal((await call('GET', '/v1/models/fraud-signal')).externalApproval, undefined);

  // Another person with the review permission: no form, no check, an approve
  // button. The author stores another version after they opened the page,
  // and their approval of the version they read is refused as stale.
  await call('PUT', '/v1/models/ext-two', { kind: 'llm', locality: 'external', pinnedModel: 'gpt-4o-2024-08-06' });
  const bob = await as('bob');
  await bob.goto(`${base}/models/fraud-signal`);
  await bob.getByRole('button', { name: 'Approve version 2' }).waitFor();
  assert.equal(await bob.getByRole('button', { name: 'Edit', exact: true }).count(), 0, 'a reviewer has no form');
  assert.equal(await bob.getByRole('button', { name: /Check now/ }).count(), 0, 'a reviewer has no check button');
  await call('PUT', '/v1/models/fraud-signal', { ...v2, version: undefined, name: undefined, notes: 'Terms changed after the review' });
  await bob.route('**/approve-external', r => r.continue({ postData: JSON.stringify({ version: 2 }) }));
  await bob.getByRole('button', { name: /Approve version/ }).click();
  await bob.getByTestId('approve-note').getByText(/changed after you opened this page, so nothing was approved/).waitFor();
  assert.match(await bob.getByTestId('approve-note').innerText(), /3/, 'the message names the latest version');
  assert.equal((await call('GET', '/v1/models/fraud-signal')).externalApproval, undefined, 'a stale approval stored nothing');
  await bob.unroute('**/approve-external');
  await bob.getByTestId('declaration').getByText('Terms changed after the review').waitFor();
  const sent = bob.waitForRequest(r => r.url().includes('/approve-external'));
  await bob.getByRole('button', { name: 'Approve version 3' }).click();
  assert.deepEqual(JSON.parse((await sent).postData()), { version: 3 }, 'the version shown is the version sent');
  await bob.getByTestId('approval').getByText('approved by bob, requested by ann', { exact: true }).waitFor();
  assert.equal(await bob.getByRole('button', { name: /Approve version/ }).count(), 0, 'an approved model has no approve button');
  await bob.close();

  // A reader sees the model and nothing to change.
  const vic = await as('vic');
  await vic.goto(`${base}/models/ext-two`);
  await vic.getByRole('heading', { name: 'ext-two', level: 1 }).waitFor();
  await vic.getByTestId('approval').getByText('not approved', { exact: true }).waitFor();
  for (const name of [/Approve version/, /^Edit$/, /Check now/]) assert.equal(await vic.getByRole('button', { name }).count(), 0, `a reader has no ${name}`);
  await vic.goto(`${base}/models`);
  await vic.getByTestId('models').getByRole('row', { name: /ext-two/ }).waitFor();
  assert.equal(await vic.getByRole('button', { name: 'New model' }).count(), 0, 'a reader has no form');
  await vic.close();

  // Check now: asked, waiting, then the state after a node echoes the token.
  await page.goto(`${base}/models/fraud-signal`);
  const row = page.getByTestId('health').getByRole('row', { name: /^dev/ });
  await row.getByText('Unreachable', { exact: true }).waitFor();
  const asked = page.waitForResponse(r => r.url().includes('/environments/dev/models/check'));
  await page.getByRole('button', { name: 'Check now in dev' }).click();
  const ticket = (await (await asked).json()).token;
  assert.match(ticket, /^[0-9a-f]{32}$/);
  await page.getByTestId('check-dev').getByText('asked, waiting for the nodes').waitFor();
  assert.equal(await row.getByTestId('checked').count(), 0, 'nothing is checked before a node answers');
  assert.ok((await report('dev', 'node-1', [{ n: 'fraud-signal', s: 'healthy', c: 1, f: 0, l: 9, i: 'jev-1.14.0', p: 'ok' }], ticket)).status < 500);
  await row.getByText('Healthy', { exact: true }).waitFor({ timeout: 10000 });
  await row.getByTestId('checked').getByText(/by 1 node/).waitFor();
  assert.equal(await page.getByTestId('check-dev').count(), 0, 'the waiting message goes once a node answered');
  // A second request at once is limited, in plain words.
  await page.getByRole('button', { name: 'Check now in dev' }).click();
  await page.getByTestId('check-dev').getByText('Wait a few seconds, then ask again.').waitFor();
  await shot('models-checked');

  // A policy that uses a model whose health differs per environment. The
  // publish into dev, and the promotion into staging, warn; prod is set to
  // block and refuses the promotion, naming the model.
  await call('PUT', '/v1/models/local-screen', { kind: 'system-one', locality: 'internal', pinnedModel: 'screen-2026-02', questions: [{ id: 'toxic', type: 'yes-no' }] });
  assert.ok((await report('dev', 'node-10', [{ n: 'local-screen', s: 'healthy' }])).status < 500);
  assert.ok((await report('staging', 'node-11', [{ n: 'local-screen', s: 'degraded', c: 4, f: 2, l: 800 }])).status < 500);
  assert.ok((await report('prod', 'node-12', [{ n: 'local-screen', s: 'unreachable', p: 'fail' }])).status < 500);
  await call('POST', '/v1/policies', { document: {
    id: 'screen-text', scope: { kind: 'agent-output' }, language: 'cel@1', mode: 'enforce',
    inputSchema: { type: 'object', properties: { text: { type: 'string' } }, required: ['text'] },
    outcomeType: { kind: 'enum', values: ['ALLOW', 'DENY'], closed: 'DENY', open: 'ALLOW' },
    body: { kind: 'ruleSet', combinator: 'first-match', rules: [{ kind: 'evaluator', id: 'screen', evaluator: 'local-screen', type: 'classifier', timeout: '500ms',
      classify: { text: 'text', labels: [{ label: 'toxic', atLeast: 0.7, then: { outcome: 'DENY', reason: 'Toxic text' } }] } }] },
    default: { outcome: 'ALLOW' }, onIndeterminate: 'fail-closed',
  } });
  const published = await call('POST', '/v1/policies/screen-text/publish');
  assert.equal(published.modelWarnings, undefined, 'a healthy model in dev is no warning');
  await page.goto(`${base}/policies/screen-text`);
  await page.getByRole('tab', { name: 'History' }).click();
  await page.getByRole('button', { name: 'Promote version 1 to staging' }).click();
  const warned = page.getByTestId('model-warnings');
  await warned.getByText('local-screen', { exact: true }).waitFor();
  assert.match(await warned.innerText(), /local-screen: Degraded \(1 degraded\)/);
  await page.getByText('Version 1 is active in staging.').waitFor();
  await page.getByRole('button', { name: 'Promote version 1 to prod' }).click();
  const refusal = page.getByRole('alert').filter({ hasText: 'Refused, nothing changed' });
  await refusal.waitFor();
  assert.match(await refusal.innerText(), /local-screen/, 'the refusal names the model');
  assert.equal(await page.getByTestId('model-warnings').count(), 0, 'a refusal is not shown as a warning');
  assert.equal((await call('GET', '/v1/policies/screen-text')).deployed.some(d => d.environment === 'prod'), false, 'nothing reached prod');
  await shot('models-refused');

  assert.deepEqual(problems, [], 'the page logged errors');
  console.log('Models e2e passed: the list shows kind, locality, pin, version, approval and the state with node counts per environment; the detail shows questions, defaults and the drifted instance; markup is shown as text; edit stores a new version with errors by path; create; SELF_APPROVAL, a stale approval and the real approval; check now answered by a node; model warnings and a refused promotion; a reader has no controls');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  studio.kill('SIGTERM');
  idp.close();
}
process.exit(failed ? 1 : 0);
