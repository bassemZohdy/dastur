// Unit test of the JSON and YAML text of the policy document (FR-2.2).
// The YAML rules follow the Go side (spec.Decode): YAML 1.2 core schema,
// one document, string keys, and only values JSON can hold.   node test/rawformat.test.mjs
import { build } from 'esbuild';
import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-rawformat-'));
const out = join(dir, 'rawformat.mjs');
await build({ entryPoints: [join(root, 'src', 'rawformat.ts')], bundle: true, format: 'esm', outfile: out, logLevel: 'warning' });
const { parseRaw, printRaw } = await import(pathToFileURL(out).href);
rmSync(dir, { recursive: true, force: true });

const yaml = text => parseRaw('yaml', text);
// Characters Go refuses in YAML text: they must be written as escapes.
const RAW_REFUSED = /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f\u2028\u2029\ufeff\ufffe\uffff]/;
const value = text => { const r = yaml(text); assert.equal(r.ok, true, `expected ${JSON.stringify(text)} to parse: ${JSON.stringify(r)}`); return r.value; };
const refused = text => { const r = yaml(text); assert.equal(r.ok, false, `expected ${JSON.stringify(text)} to be refused`); return r; };
const at = (text, line, column) => { const r = refused(text); assert.deepEqual([r.at?.line, r.at?.column], [line, column], `position of ${JSON.stringify(r)}`); return r; };

// Round trip: what the view prints is read back as the same document.
const docs = [
  { name: 'Ada', rules: [{ when: 'a', then: 1 }], enabled: true, nothing: null },
  { a: 'no', b: 'yes', c: 'on', d: 'off', e: 'true', f: 'null', g: '~' },
  { version: '1.0', n: '1', date: '2026-12-22', time: '2026-12-22T10:00:00Z', hex: '0x1F', signed: '+1' },
  { empty: '', spaces: '  lead and trail  ', tab: 'a\tb', newline: 'x\n', lines: 'one\ntwo  \n\n three' },
  { unicode: 'héllo ✓ 日本', dash: '- item', hash: '# not a comment', colon: 'a: b', quote: '"dq" and \'sq\'' },
  { cel: 'request.amount > 100 && user.name == "x" # note', pattern: '^[a-z]+$', star: '*alias', amp: '&anchor' },
  { list: [1, 'two', { w: false }, [], {}], deep: { deeper: { deepest: 0.5 } }, big: 1e21, small: 1e-7, minus: -3 },
  { '': 'empty key', 'with space': 1, 'x:y': 2, '1': 'numeric key text' },
  { order: 1, alpha: 2, zeta: 3 },
];
for (const doc of docs) {
  const text = printRaw('yaml', doc);
  assert.deepEqual(value(text), doc, `round trip of\n${text}`);
}
// Key order is kept.
assert.deepEqual(Object.keys(value(printRaw('yaml', { z: 1, a: 2, m: 3 }))), ['z', 'a', 'm']);
// A string that looks like another type is printed quoted, so it stays a string.
assert.equal(value(printRaw('yaml', { v: '1.0' })).v, '1.0');
assert.equal(value(printRaw('yaml', { v: 'no' })).v, 'no');
// Negative zero is stored as zero.
assert.equal(Object.is(value('a: -0.0').a, 0), true);

// YAML 1.2 core meanings.
assert.deepEqual(value('a: no\nb: on\nc: yes\nd: off\n'), { a: 'no', b: 'on', c: 'yes', d: 'off' });
assert.equal(value('a: True').a, true);
assert.equal(value('a: FALSE').a, false);
assert.equal(value('"on": 1').on, 1);
assert.equal(value('a: 1.0').a, 1);
assert.equal(value('a: 0o17').a, 15);
assert.equal(value('a: 0x1F').a, 31);
assert.equal(value('a: .5').a, 0.5);
assert.equal(value('a: 1e3').a, 1000);
assert.throws(() => value('a: 2026-12-22'), /read differently/, 'an unquoted date is refused');
assert.equal(value('a: "2026-12-22"').a, '2026-12-22', 'a quoted date is text');
assert.equal(value('a: "2026-12-22T10:00:00Z"').a, '2026-12-22T10:00:00Z', 'a quoted time is text');
assert.equal(value('a: 2026-12-22T10:00:00').a, '2026-12-22T10:00:00', 'a time without a zone is text in both readers');
assert.equal(value('a: ~').a, null);
assert.equal(value('a: null').a, null);
assert.equal(value('a:').a, null);
assert.equal(value('a: "1"').a, '1');
assert.equal(value('a: 9007199254740992').a, 9007199254740992, 'the largest exact integer is kept');
assert.equal(value('a: -9007199254740992').a, -9007199254740992);
assert.equal(value('# a comment only\na: 1 # trailing\n').a, 1, 'comments are read and dropped');
assert.deepEqual(value('base: &b {k: 1}\ncopy: *b\n').copy, { k: 1 }, 'an alias is expanded');
assert.deepEqual(value(''), null, 'an empty text is no value');
assert.deepEqual(value('just text\n'), 'just text');

// Refusals, each with the position of the first problem.
{ const r = at('a: 1\na: 2\n', 2, 1); assert.match(r.message, /written twice/); }
{ const r = refused('a: 1\n---\nb: 2\n'); assert.match(r.message, /more than one/); assert.equal(r.at.line, 2); }
{ const r = at('a: 1\nb: !foo bar\n', 2, 4); assert.match(r.message, /tag/i); }
{ const r = at('a: !!binary aGk=\n', 1, 4); assert.match(r.message, /tag/i); }
{ const r = at('a: !!str no\n', 1, 4); assert.match(r.message, /tag/i, 'even the core string tag is refused'); }
{ const r = at('a: 1\nb: .nan\n', 2, 4); assert.match(r.message, /NaN|infinit/i); }
{ const r = at('a: .inf\n', 1, 4); assert.match(r.message, /NaN|infinit/i); }
{ const r = at('a: -.inf\n', 1, 4); assert.match(r.message, /NaN|infinit/i); }
{ const r = at('a: 1\nb: 9007199254740993\n', 2, 4); assert.match(r.message, /9007199254740993/); assert.match(r.message, /exactly/); }
{ const r = at('a: -9007199254740993\n', 1, 4); assert.match(r.message, /exactly/); }
{ const r = at('a: 1' + '0'.repeat(400) + '\n', 1, 4); assert.match(r.message, /exactly/); }
{ const r = at('1: x\n', 1, 1); assert.match(r.message, /text/); }
// A plain merge key is refused: Go merges the fields, so the text would mean something else here.
{ const r = at('base: &b {k: 1}\nx: {<<: *b, j: 2}\n', 2, 5); assert.match(r.message, /merge/); }
assert.deepEqual(value('"<<": 1\n'), { '<<': 1 }, 'a quoted << is only text');
{ const r = at('true: x\n', 1, 1); assert.match(r.message, /text/); }
{ const r = at('~: x\n', 1, 1); assert.match(r.message, /text/); }
{ const r = at('a:\n  b: 1\n c: 2\n', 3, 1); assert.ok(r.message.length > 0); }
{ const r = refused('a: [1, 2'); assert.equal(r.at.line, 1); assert.ok(r.at.column >= 1); assert.ok(r.message.length > 0); }
{ const r = refused('a: 1\n\tb: 2\n'); assert.ok(r.at.line >= 1); }

// A plain scalar that yaml.v3 (the Go reader) reads as another value or type is
// refused, with its position: the same text would mean something else in a file.
for (const [text, line, col] of [
  ['a: 0777', 1, 4], ['a: 1_000', 1, 4], ['a: 0b101', 1, 4], ['a: 0x_1', 1, 4], ['a: -0b1', 1, 4],
  ['a: +0o7', 1, 4], ['a: 1_', 1, 4], ['a: 1_0.5', 1, 4], ['a: 2026-12-22', 1, 4],
  ['a: 2026-12-22 10:00:00', 1, 4], ['a: 2026-12-22T10:00:00Z', 1, 4], ['a: 2026-12-22T10:00:00+02:00', 1, 4],
  ['a: 2026-12-22t10:00:00.5Z', 1, 4], ['x: 1\n1_000: y\n', 2, 1],
]) {
  const r = at(text, line, col);
  assert.match(r.message, /read differently by other YAML tools; put it in quotes/, text);
}
// Where Go and the UI agree on the value, the text is accepted, and it keeps that value.
for (const [text, expected] of [
  ['a: 08', 8], ['a: 007', 7], ['a: +1', 1], ['a: .5', 0.5], ['a: 1.', 1], ['a: 1e3', 1000], ['a: 1E+3', 1000],
  ['a: 0o17', 15], ['a: 0x1F', 31], ['a: 1.0', 1], ['a: -0', 0],
  ['a: 10.0.0.0/8', '10.0.0.0/8'], ['a: 1.0.0', '1.0.0'], ['a: 12:30', '12:30'], ['a: 12:30:45', '12:30:45'], ['a: 1:30', '1:30'],
  ['a: --', '--'], ['a: _1', '_1'], ['a: 0b', '0b'], ['a: y', 'y'], ['a: yes', 'yes'], ['a: =', '='],
  ['a: 1 2026-12-22', '1 2026-12-22'], ['a: 2026-13-45', '2026-13-45'], ['a: 2026-02-30', '2026-02-30'], ['a: 2026-12-22x', '2026-12-22x'],
  ['a: "0777"', '0777'], ["a: '1_000'", '1_000'], ['a: "2026-12-22"', '2026-12-22'], ['a: <<', '<<'],
]) {
  const r = yaml(text);
  assert.equal(r.ok, true, `${text}: ${JSON.stringify(r)}`);
  assert.equal(r.value.a, expected, text);
}
// Go reads a sign after a lower-case 0b or 0o prefix (0b-1 is -1, 0o-0 is 0), so
// those texts are refused too.
for (const text of ['a: 0b-1', 'a: 0o-0', 'a: 0b+1', '- 0b-1']) {
  const r = yaml(text + '\n');
  assert.equal(r.ok, false, text);
  assert.match(r.message, /read differently by other YAML tools/, text);
}
// A decimal that starts with a dot and holds underscores is read by Go with them
// removed (.9_1 is 0.91), so it is refused like the other underscore forms.
for (const [text, col] of [['a: .9_1', 4], ['a: .171_19e2', 4], ['a: .71e+0_1', 4]]) {
  const r = at(text + '\n', 1, col);
  assert.match(r.message, /read differently by other YAML tools/, text);
}
// A timestamp shape is a timestamp for Go whatever its zone, so an impossible
// zone is refused as well: refusing a little too much is harmless. A space before
// a time takes no zone in Go's layouts, so a zone after it is text.
assert.equal(value('a: 2026-12-22 10:00:00+02:60').a, '2026-12-22 10:00:00+02:60');
for (const text of ['a: 2026-12-22T10:00:00+02:60', 'a: 2026-12-22T10:00:00+24:08']) {
  const r = refused(text + '\n');
  assert.match(r.message, /read differently by other YAML tools/, text);
}
// An anchor or alias name holds only letters, digits, - and _; with any other
// character Go reads the name short and the rest as text.
{ const r = at('a: &1?8+9 x\n', 1, 4); assert.match(r.message, /anchor name/); }
{ const r = refused('a: &ok x\nb: *ok.z\n'); assert.ok(r.message.length > 0); }
assert.equal(value('a: &ok-1_B x\nb: *ok-1_B\n').b, 'x', 'a valid anchor name is accepted');

// A raw character Go refuses cannot appear in the text; it is written as an escape.
{ const r = at('a: "x\u0085y"\n', 1, 1 + 'a: "x'.length); assert.match(r.message, /escape/); }
{ const r = at('a: \u2028\n', 1, 4); assert.match(r.message, /escape/); }
{ const r = at('a: \uffff\n', 1, 4); assert.match(r.message, /escape/); }
assert.equal(value('a: "\\u0085"').a, '\u0085', 'an escaped character is text');

// A multi-line text that Go would not read back exactly is printed in double quotes.
for (const s of [' \n\n', '\n a', 'a \nb', 'a\n \nb', 'a\n\tb', '\nb']) {
  const printed = printRaw('yaml', { a: s });
  assert.deepEqual(value(printed), { a: s }, JSON.stringify(s) + ' in ' + printed);
  assert.doesNotMatch(printed, /: \|/, 'a text that Go would not read back is not a block scalar: ' + JSON.stringify(s));
}
assert.match(printRaw('yaml', { a: 'one\ntwo' }), /a: \|-\n  one\n  two\n/, 'ordinary multi-line text stays a block scalar');

// Printing: a string Go or the UI would not read back as text from its plain
// form is written in double quotes, as a value and as a key.
for (const s of ['0777', '1_000', '0b101', '2026-12-22', '2026-12-22 10:00:00', '2026-12-22T10:00:00Z', '0o17', '0x1F', '+1', '1.', '1e3', '~', 'null', 'true', '.inf', '<<', '', '\u0085', '\u2028', '\ufeff', '\u007f', '\u0000', '\u001b', 'a\tb', 'a\rb', '\ufffe', '\uffff']) {
  for (const doc of [{ [s]: 'v' }, { k: s }]) {
    const printed = printRaw('yaml', doc);
    assert.deepEqual(value(printed), doc, JSON.stringify(s) + ' in ' + printed);
    assert.doesNotMatch(printed, RAW_REFUSED, 'no raw refused character');
  }
}
assert.match(printRaw('yaml', { a: '0777' }), /"0777"/);
assert.match(printRaw('yaml', { a: '1_000' }), /"1_000"/);
assert.match(printRaw('yaml', { a: '2026-12-22' }), /"2026-12-22"/);
assert.match(printRaw('yaml', { '<<': 'x' }), /^"<<": /m, 'the merge key is quoted');
assert.match(printRaw('yaml', { a: '\u0085' }), /\\u0085/, 'U+0085 is an escape');
assert.match(printRaw('yaml', { a: '\u2028x' }), /\\u2028x/, 'U+2028 is an escape');
assert.match(printRaw('yaml', { a: '\ufeffx' }), /\\ufeffx/, 'U+FEFF is an escape');
assert.equal(printRaw('yaml', { a: 'plain words' }).trim(), 'a: plain words', 'ordinary text stays plain');

// Alias bombs and self references are refused quickly.
{
  const laughs = ['a: &a [x,x,x,x,x,x,x,x,x,x]'];
  for (let i = 1; i < 9; i++) laughs.push(`l${i}: &l${i} [${Array(10).fill(`*l${i - 1}`).join(',')}]`);
  const started = Date.now();
  const r = refused(laughs.join('\n') + '\n');
  assert.match(r.message, /alias|expand/i);
  assert.ok(Date.now() - started < 2000, 'the alias bomb is refused quickly');
}
{ const r = refused('a: &a [*a]\n'); assert.match(r.message, /itself|alias/i); }
{
  // Aliases that stay small are accepted.
  assert.deepEqual(value('x: &x [1, 2]\ny: *x\nz: *x\n'), { x: [1, 2], y: [1, 2], z: [1, 2] });
}

// JSON keeps its rules; a position comes from the parser's message when it has one.
{
  const r = parseRaw('json', '{"a": 1,}');
  assert.equal(r.ok, false);
  assert.ok(r.message.length > 0);
  assert.equal(parseRaw('json', '{"a": 1}').value.a, 1);
}
// The same YAML values are read by the Go side (studio-api/yaml_meanings_test.go).
for (const c of JSON.parse(readFileSync(join(root, 'test', 'testdata', 'yaml-meanings.json'), 'utf8'))) {
  const r = yaml(c.yaml);
  assert.equal(r.ok, true, `${c.name}: ${JSON.stringify(r)}`);
  assert.deepEqual(r.value, c.value, c.name);
}
// The printed text the Go side reads back (studio-api/yaml_meanings_test.go) is what printRaw prints.
for (const c of JSON.parse(readFileSync(join(root, 'test', 'testdata', 'yaml-printed.json'), 'utf8'))) {
  assert.equal(printRaw('yaml', c.doc), c.printed, `printed text of ${c.name}`);
  assert.deepEqual(value(c.printed), c.doc, `read back of ${c.name}`);
}
console.log('ok rawformat');
