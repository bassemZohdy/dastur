// Browser test of sign-in through a real Keycloak and of the renewal of the
// session before its token expires (ADR-019, amendment 1). Keycloak runs in
// a throwaway container from a pinned image, with the realm of
// e2e/keycloak/dastur-realm.json. The user's password in that realm is a
// fixture for that container and nothing else.
//   node e2e/keycloak.e2e.mjs
//   DASTUR_E2E_REQUIRE_KEYCLOAK=1   fail, rather than skip, when Docker is not available
//   KEYCLOAK_IMAGE=...              another image (its start options must match)
import { execFileSync, spawn, spawnSync } from 'node:child_process';
import { copyFileSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { randomBytes } from 'node:crypto';
import { createRequire } from 'node:module';
import assert from 'node:assert/strict';

const require = createRequire(import.meta.url);
const repo = fileURLToPath(new URL('../..', import.meta.url));
const realm = fileURLToPath(new URL('keycloak/dastur-realm.json', import.meta.url));
const image = process.env.KEYCLOAK_IMAGE ?? 'quay.io/keycloak/keycloak:26.8.3@sha256:d4b6ba7b426d96b94d4b47d631d6eaa435c86a4857785491522aec92c51bc222';
const studioPort = 19741;
const keycloakPort = 19742;
const base = `http://127.0.0.1:${studioPort}`;
const keycloak = `http://127.0.0.1:${keycloakPort}`;
const issuer = `${keycloak}/realms/dastur`;
const clientId = 'dastur-studio';
const container = `dastur-e2e-keycloak-${process.pid}`;
const sleep = ms => new Promise(r => setTimeout(r, ms));

if (spawnSync('docker', ['info'], { stdio: 'ignore' }).status !== 0) {
  if (process.env.DASTUR_E2E_REQUIRE_KEYCLOAK === '1') {
    console.error('keycloak e2e: Docker is not available, and DASTUR_E2E_REQUIRE_KEYCLOAK=1 requires it');
    process.exit(1);
  }
  console.log('keycloak: Docker is not available: Keycloak is NOT tested (set DASTUR_E2E_REQUIRE_KEYCLOAK=1 to fail instead)');
  process.exit(0);
}

// The realm is copied to a temp dir: a file mounted into a sibling
// container must live where the Docker daemon can see it (TMPDIR).
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-keycloak-'));
const realmCopy = join(dir, 'dastur-realm.json');
copyFileSync(realm, realmCopy);
const bin = join(dir, 'studio');

function startKeycloak() {
  execFileSync('docker', [
    'run', '-d', '--name', container, '-p', `127.0.0.1:${keycloakPort}:8080`,
    '-e', 'KC_BOOTSTRAP_ADMIN_USERNAME=admin',
    '-e', `KC_BOOTSTRAP_ADMIN_PASSWORD=${randomBytes(16).toString('hex')}`,
    '-v', `${realmCopy}:/opt/keycloak/data/import/dastur-realm.json:ro`,
    image, 'start-dev', '--import-realm',
  ], { stdio: ['ignore', 'ignore', 'inherit'] });
}

async function waitForKeycloak() {
  for (let i = 0; i < 240; i++) {
    try { if ((await fetch(`${issuer}/.well-known/openid-configuration`)).ok) return; } catch { /* not yet */ }
    await sleep(500);
  }
  throw new Error(`Keycloak did not serve the realm; its log:\n${spawnSync('docker', ['logs', container], { encoding: 'utf8' }).stdout}`);
}

async function waitForStudio() {
  for (let i = 0; i < 100; i++) {
    try { if ((await fetch(`${base}/healthz`)).ok) return; } catch { /* not yet */ }
    await sleep(100);
  }
  throw new Error('Studio did not start');
}

let browser;
let studio;
let failed = false;
try {
  startKeycloak();
  await waitForKeycloak();
  execFileSync('go', ['build', '-o', bin, './studio-api/cmd/studio'], { cwd: repo, stdio: 'inherit' });
  studio = spawn(bin, [], {
    env: {
      PATH: process.env.PATH, DASTUR_STUDIO_REGISTRY_STORE: 'memory', DASTUR_STUDIO_INTERFACES_LISTEN: `127.0.0.1:${studioPort}`, DASTUR_STUDIO_LOG_LEVEL: 'warn', DASTUR_STUDIO_ENVIRONMENTS: 'dev,prod',
      DASTUR_STUDIO_AUTH_MODE: 'oidc', DASTUR_STUDIO_AUTH_OIDC_ISSUER: issuer, DASTUR_STUDIO_AUTH_OIDC_AUDIENCE: clientId, DASTUR_STUDIO_AUTH_OIDC_CLIENT_ID: clientId,
      DASTUR_STUDIO_AUTH_OIDC_ROLES_CLAIM: 'realm_access.roles', DASTUR_STUDIO_AUTH_OIDC_ACTOR_CLAIM: 'preferred_username',
    },
    stdio: ['ignore', 'inherit', 'inherit'],
  });
  await waitForStudio();

  const { chromium } = require('playwright');
  browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const problems = [];
  page.on('pageerror', e => problems.push(`page error: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error' && !m.text().includes('Failed to load resource')) problems.push(`console: ${m.text()}`); });
  const renewals = [];
  page.on('response', r => { if (r.url() === `${base}/v1/auth/refresh` && r.request().method() === 'POST') renewals.push(r.status()); });
  const storedToken = () => page.evaluate(() => sessionStorage.getItem('dastur.studio.token'));

  // Sign in through Keycloak's own login form.
  await page.goto(`${base}/`);
  await page.getByText("Sign in with your organisation's account.").waitFor();
  const tokenAnswer = page.waitForResponse(r => r.url() === `${base}/v1/auth/token` && r.request().method() === 'POST');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(url => url.origin === keycloak);
  await page.fill('#username', 'dana');
  await page.fill('#password', 'dana-fixture-password');
  await page.click('#kc-login');
  await page.getByText('dana · author').waitFor();
  const first = await (await tokenAnswer).json();
  assert.ok(first.refreshToken, 'Keycloak issues a refresh token to the public client');
  const expiresAt = Date.parse(first.expiresAt);
  const lifetime = expiresAt - Date.now();
  assert.ok(lifetime > 0 && lifetime <= 60_000, `the ID token is short-lived for this test (${lifetime} ms left)`);
  assert.deepEqual(first.roles, ['author'], 'the realm role reaches Studio through the ID token');
  assert.equal(new URL(page.url()).search, '', 'the authorization code does not stay in the address bar');

  // The UI renews before the token expires: the renewal answers 200 while
  // the first token is still valid.
  const renewal = await page.waitForResponse(
    r => r.url() === `${base}/v1/auth/refresh` && r.request().method() === 'POST',
    { timeout: Math.max(1000, expiresAt - Date.now()) },
  ).catch(() => { throw new Error('no renewal before the first token expired'); });
  assert.equal(renewal.status(), 200, 'the renewal is accepted');
  const renewed = await renewal.json();
  assert.equal(renewed.actor, 'dana', 'the renewed session is the same user');
  assert.notEqual(renewed.token, first.token, 'the renewal brings a new ID token');
  assert.ok(Date.parse(renewed.expiresAt) > expiresAt, 'the new ID token outlives the first one');

  // With a token that lives 30 s, the UI renews again while the session is in
  // use: the second renewal comes about when the first token would expire.
  const again = await page.waitForResponse(
    r => r.url() === `${base}/v1/auth/refresh` && r.request().method() === 'POST',
    { timeout: 60_000 },
  );
  assert.equal(again.status(), 200, 'the second renewal is accepted');

  // Once the first token's expiry has passed, the session still works: a
  // reload lists the policies with the renewed token, and nobody is asked
  // to sign in again.
  await sleep(Math.max(0, expiresAt - Date.now()) + 2000);
  assert.notEqual(await storedToken(), first.token, 'the stored token was replaced');
  await page.reload();
  await page.getByText('dana · author').waitFor();
  await page.getByRole('button', { name: 'New policy' }).first().waitFor();
  assert.equal(await page.getByText("Sign in with your organisation's account.").count(), 0, 'no sign-in screen after the first expiry');
  assert.ok(renewals.length >= 2 && renewals.every(s => s === 200), `the session renewed itself while in use: ${renewals.join(', ')}`);

  await page.getByRole('button', { name: 'Sign out' }).click();
  await page.getByText("Sign in with your organisation's account.").waitFor();
  assert.equal(await page.evaluate(() => sessionStorage.getItem('dastur.studio.refresh')), null, 'sign-out forgets the refresh token');
  assert.deepEqual(problems, [], 'the page logged errors');
  console.log(`Keycloak e2e passed: sign-in through Keycloak's login form on a ${Math.round(lifetime / 1000)} s token, ${renewals.length} renewal(s) while in use, all answered 200, and sign-out`);
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  if (studio) studio.kill('SIGTERM');
  spawnSync('docker', ['rm', '-f', container], { stdio: 'ignore' });
  rmSync(dir, { recursive: true, force: true });
}
process.exit(failed ? 1 : 0);
