// Unit test of the language of an import file.   node test/importsource.test.mjs
import { build } from 'esbuild';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-test-'));
const out = join(dir, 'importsource.mjs');
await build({ entryPoints: [join(root, 'src', 'importsource.ts')], bundle: true, format: 'esm', outfile: out, logLevel: 'warning' });
const { isDMN } = await import(pathToFileURL(out).href);

assert.equal(isDMN('transfer.dmn', '{"id": "x"}'), true, 'a .dmn name');
assert.equal(isDMN('Transfer.DMN', ''), true, 'the extension in any case');
assert.equal(isDMN('decisions.xml', 'whatever'), true, 'a .xml name');
assert.equal(isDMN('unnamed', '  \n<?xml version="1.0"?><definitions/>'), true, 'XML text, with leading space');
assert.equal(isDMN('policy.json', '{"id": "x"}'), false, 'JSON');
assert.equal(isDMN('export.json', '[]'), false, 'a JSON array');
assert.equal(isDMN('', ''), false, 'nothing chosen');
assert.equal(isDMN('notes.txt', 'DMN is not mentioned as a name here'), false, 'plain text');
rmSync(dir, { recursive: true, force: true });
console.log('importsource test passed');
