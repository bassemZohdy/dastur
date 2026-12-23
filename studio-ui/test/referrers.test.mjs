// Unit test of the sentences about the policies that refer to a policy (ADR-028).   node test/referrers.test.mjs
import { build } from 'esbuild';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-referrers-'));
const out = join(dir, 'referrers.mjs');
await build({ entryPoints: [join(root, 'src', 'referrers.ts')], bundle: true, format: 'esm', outfile: out, logLevel: 'warning' });
const { referrersIn, referrerSentence } = await import(pathToFileURL(out).href);
rmSync(dir, { recursive: true, force: true });

const ref = (policy, environment, direct = true) => ({ policy, environment, version: 1, direct });

assert.equal(referrerSentence([], 'base'), '', 'no referrers, no sentence');
assert.equal(referrerSentence([ref('company-a', 'prod')], 'base'), 'company-a refers to base, so its decision can change too.');
assert.equal(
  referrerSentence([ref('company-a', 'prod'), ref('company-b', 'prod')], 'base'),
  'company-a and company-b refer to base, so their decisions can change too.',
);
assert.equal(
  referrerSentence([ref('company-a', 'prod'), ref('company-b', 'prod', false), ref('company-c', 'prod')], 'base'),
  'company-a, company-b (through another policy) and company-c refer to base, so their decisions can change too.',
  'a policy that refers only through another one is marked',
);
assert.equal(
  referrerSentence([ref('company-b', 'prod', false)], 'base'),
  'company-b (through another policy) refers to base, so its decision can change too.',
);

const all = [ref('a', 'dev'), ref('a', 'prod'), ref('b', 'prod'), ref('c', 'dev', false)];
assert.deepEqual(referrersIn(all, 'prod').map(r => r.policy), ['a', 'b'], 'only the referrers active in the environment');
assert.deepEqual(referrersIn(all, 'staging'), [], 'an environment with none');
