// Unit test of the send part of an evaluator leaf (FEAT-027).   node test/send.test.mjs
import { build } from 'esbuild';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-send-'));
const out = join(dir, 'send.mjs');
await build({ entryPoints: [join(root, 'src', 'send.ts')], bundle: true, format: 'esm', outfile: out, logLevel: 'warning' });
const { parseSend, sendText } = await import(pathToFileURL(out).href);
rmSync(dir, { recursive: true, force: true });

assert.deepEqual(parseSend(' message.text , risk.score,, '), ['message.text', 'risk.score']);
assert.deepEqual(parseSend(''), []);
assert.deepEqual(parseSend(' , '), []);
assert.equal(sendText(['message.text', 'risk.score']), 'message.text, risk.score');
assert.equal(sendText(undefined), '');
assert.equal(sendText([1, 'a']), 'a');
// The round trip: the text a leaf shows is the list it was read from.
for (const list of [['a'], ['message.text', 'risk.score']]) assert.deepEqual(parseSend(sendText(list)), list);
console.log('ok send');
