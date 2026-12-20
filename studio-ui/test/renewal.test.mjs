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
const { renewalDelay } = await import(pathToFileURL(out).href);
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

console.log('renewal tests passed: the renewal time is 60 s before expiry, or half of the time left under 2 minutes');
