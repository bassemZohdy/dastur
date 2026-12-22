// Unit test of when the UI renews its session (ADR-019, amendment 1).   node test/renewal.test.mjs
import { build } from 'esbuild';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-test-'));
const out = join(dir, 'api.mjs');
await build({ entryPoints: [join(root, 'src', 'api.ts')], bundle: true, format: 'esm', outfile: out, logLevel: 'warning' });
const { renewalDelay, storeSession, scheduleRenewal, setUnauthenticatedHandler } = await import(pathToFileURL(out).href);
rmSync(dir, { recursive: true, force: true });

const s = 1000; // ms
const at = 1_000_000; // an arbitrary "now"

// Sixty seconds before expiry while more than two minutes remain.
assert.equal(renewalDelay(at + 600 * s, at), 540 * s, '10 minutes left: renew with 60 s to spare');
assert.equal(renewalDelay(at + 120 * s, at), 60 * s, 'exactly 2 minutes left: renew 60 s before expiry');

// Half of what remains when less than two minutes remain.
assert.equal(renewalDelay(at + 119 * s, at), 59.5 * s, 'under 2 minutes: renew at half of what remains');
assert.equal(renewalDelay(at + 30 * s, at), 15 * s, 'a 30 s token renews after 15 s');

// Nothing left to wait for: renew now, not in the past.
assert.equal(renewalDelay(at, at), 0, 'a token that expires now renews at once');
assert.equal(renewalDelay(at - 5 * s, at), 0, 'an expired token renews at once');

// The browser runs in the test: a session store, a timer that records its
// delays and does not fire, and a fetch that answers what the test sets.
const stored = new Map();
globalThis.sessionStorage = { getItem: k => (stored.has(k) ? stored.get(k) : null), setItem: (k, v) => stored.set(k, String(v)), removeItem: k => stored.delete(k) };
let timers = [];
globalThis.setTimeout = (fn, ms) => { timers.push({ fn, ms, armedAt: Date.now() }); return timers.length; };
globalThis.clearTimeout = () => {};
let fetchCalls = 0;
let answer = () => ({});
globalThis.fetch = async () => { fetchCalls++; const body = answer(); return { ok: true, status: 200, json: async () => body, text: async () => JSON.stringify(body) }; };
setUnauthenticatedHandler(() => {});
const MAX_TIMER = 2_147_483_647; // the largest delay setTimeout takes (2^31 - 1 ms)
const session = (expiresAt) => ({ token: 't', actor: 'a', roles: [], permissions: [], expiresAt: new Date(expiresAt).toISOString(), refreshToken: 'r' });
const flush = () => new Promise(r => setImmediate(r));
// fireAt runs a timer callback as if the clock read at: the timer's wait has passed.
function fireAt(timer, at) {
  const real = Date.now;
  Date.now = () => at;
  try { timer.fn(); } finally { Date.now = real; }
}

// A browser clock ten minutes ahead of the server: every answered session has
// expired already. Each renewal must still wait, so the renewals do not loop.
{
  const clock = Date.now();
  timers = []; fetchCalls = 0;
  answer = () => session(clock - 5 * 60 * s);
  storeSession(session(clock - 5 * 60 * s));
  assert.equal(timers.length, 1, 'a stored session arms one renewal');
  const slack = 100; // ms the clock moves between the store and the arming
  assert.ok(timers[0].ms >= 30 * s - slack, `a session that expired already waits 30 s, not ${timers[0].ms}`);
  fireAt(timers[0], timers[0].armedAt + timers[0].ms);
  await flush();
  assert.equal(fetchCalls, 1, 'the renewal is sent once');
  assert.ok(timers[1].ms >= 30 * s - slack, `the next renewal waits 30 s too, not ${timers[1].ms}`);
}

// A 30 s token keeps its own short life: renewed after 15 s, not 30 s.
{
  const clock = Date.now();
  timers = [];
  storeSession(session(clock + 30 * s));
  assert.ok(timers[0].ms <= 15 * s + 50, `a 30 s token renews within its life, got ${timers[0].ms}`);
  assert.ok(timers[0].ms >= 14 * s, `a 30 s token renews near half its life, got ${timers[0].ms}`);
}

// A token that lives longer than the timer can wait: the timer is capped below
// the overflow, and firing it arms the next wait instead of renewing.
{
  const clock = Date.now();
  timers = []; fetchCalls = 0;
  const day = 24 * 3600 * s;
  storeSession(session(clock + 40 * day));
  assert.equal(timers[0].ms, MAX_TIMER, 'a wait over the timer limit is capped at the limit');
  fireAt(timers[0], timers[0].armedAt + MAX_TIMER);
  await flush();
  assert.equal(fetchCalls, 0, 'a capped timer is not a renewal');
  assert.equal(timers.length, 2, 'the capped timer re-arms');
  assert.equal(timers[1].ms, 40 * day - 60 * s - MAX_TIMER, 'after the first wait, the timer arms the time left');
  // The renewal is due: the timer that fires then renews.
  fireAt(timers[1], timers[1].armedAt + timers[1].ms);
  await flush();
  assert.equal(fetchCalls, 1, 'once the renewal is due, the timer renews');
}

console.log('renewal tests passed: the renewal time is 60 s before expiry, or half of the time left under 2 minutes; renewals are at least 30 s apart; the timer is capped below the overflow');
