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
const { languageOf } = await import(pathToFileURL(out).href);

// DMN: by name, or by XML text.
assert.equal(languageOf('transfer.dmn', '{"id": "x"}'), 'dmn', 'a .dmn name');
assert.equal(languageOf('Transfer.DMN', ''), 'dmn', 'the extension in any case');
assert.equal(languageOf('decisions.xml', 'whatever'), 'dmn', 'a .xml name');
assert.equal(languageOf('unnamed', '  \n<?xml version="1.0"?><definitions/>'), 'dmn', 'XML text, with leading space');
// Cedar: by name, or by the text of a policy.
assert.equal(languageOf('access.cedar', '{}'), 'cedar', 'a .cedar name');
assert.equal(languageOf('unnamed', 'permit (principal, action, resource);'), 'cedar', 'permit');
assert.equal(languageOf('unnamed', 'forbid (principal, action, resource)\nwhen { true };'), 'cedar', 'forbid');
assert.equal(languageOf('unnamed', '// who may read\n\n@id("own")\npermit (principal, action, resource);'), 'cedar', 'comments and an annotation first');
assert.equal(languageOf('unnamed', 'permitted = 1'), 'json', 'a word that only starts like permit');
// JSON, and nothing chosen.
assert.equal(languageOf('policy.json', '{"id": "x"}'), 'json', 'JSON');
assert.equal(languageOf('export.json', '[]'), 'json', 'a JSON array');
assert.equal(languageOf('', ''), 'json', 'nothing chosen');
assert.equal(languageOf('notes.txt', 'DMN is not mentioned as a name here'), 'json', 'plain text');
rmSync(dir, { recursive: true, force: true });
console.log('importsource test passed');
