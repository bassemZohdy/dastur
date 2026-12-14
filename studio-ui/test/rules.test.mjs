// Unit test of the import and export of rules.   node test/rules.test.mjs
import { build } from 'esbuild';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-test-'));
const out = join(dir, 'rules.mjs');
await build({ entryPoints: [join(root, 'src', 'rules.ts')], bundle: true, format: 'esm', outfile: out, logLevel: 'warning' });
const { parseRulesFile, rulesOf, mergeRules, uniqueId, rulesFileText, RulesError, RULES_FORMAT } = await import(pathToFileURL(out).href);
rmSync(dir, { recursive: true, force: true });

const rule = (id, extra = {}) => ({ id, when: 'input.x > 1', then: { outcome: 'DENY' }, ...extra });
const doc = () => ({ id: 'p', body: { kind: 'ruleSet', combinator: 'first-match', rules: [rule('a'), rule('b')] } });
const file = (rules, extra = {}) => ({ format: RULES_FORMAT, rules, ...extra });
const ids = d => d.body.rules.map(r => r.id);

// parseRulesFile
assert.deepEqual(parseRulesFile(JSON.stringify(file([rule('x')], { combinator: 'sum' }))), file([rule('x')], { combinator: 'sum' }));
for (const [name, text, want] of [
  ['not JSON', 'nonsense', /not JSON/],
  ['an array', '[]', /JSON object/],
  ['another format', JSON.stringify({ format: 'x', rules: [rule('a')] }), /Unsupported format "x"/],
  ['no format', JSON.stringify({ rules: [rule('a')] }), /Unsupported format null/],
  ['no rules', JSON.stringify(file([])), /no rules/],
  ['rules that is not an array', JSON.stringify({ format: RULES_FORMAT, rules: {} }), /no rules/],
  ['a rule that is a string', JSON.stringify(file(['a'])), /Rule 1 is not an object/],
  ['a rule without an id', JSON.stringify(file([rule('a'), { when: 'true' }])), /Rule 2 has no id/],
  ['an unknown combinator', JSON.stringify(file([rule('a')], { combinator: 'random' })), /Unknown combinator/],
  ['an unknown field', JSON.stringify(file([rule('a')], { extra: 1 })), /Unknown field "extra"/],
]) {
  assert.throws(() => parseRulesFile(text), e => e instanceof RulesError && want.test(e.message), name);
}

// rulesOf
const exported = rulesOf(doc());
assert.deepEqual(exported, file([rule('a'), rule('b')], { combinator: 'first-match' }));
assert.throws(() => rulesOf({ body: { kind: 'rule', id: 'r' } }), /not a rule set/);
assert.deepEqual(JSON.parse(rulesFileText(exported)), exported);
assert.ok(rulesFileText(exported).endsWith('\n'));
// Export and import into an empty set of the same shape is lossless.
assert.deepEqual(mergeRules({ ...doc(), body: { ...doc().body, rules: [] } }, exported, 'append').doc.body.rules, exported.rules);

// Append: at the end, clashes renamed, the document not changed.
{
  const d = doc();
  const r = mergeRules(d, file([rule('c'), rule('a'), rule('b')]), 'append');
  assert.deepEqual(ids(r.doc), ['a', 'b', 'c', 'a-2', 'b-2']);
  assert.deepEqual(r.renamed, [{ from: 'a', to: 'a-2' }, { from: 'b', to: 'b-2' }]);
  assert.deepEqual(ids(d), ['a', 'b'], 'the document is not changed');
  assert.equal(r.doc.body.combinator, 'first-match');
}
// Append twice: suffixes go on counting.
{
  const f = file([rule('a')]);
  const once = mergeRules(doc(), f, 'append').doc;
  const twice = mergeRules(once, f, 'append');
  assert.deepEqual(ids(twice.doc), ['a', 'b', 'a-2', 'a-3']);
  assert.deepEqual(twice.renamed, [{ from: 'a', to: 'a-3' }]);
}
// A suffix that is taken is skipped; the file's own duplicates are renamed too.
{
  const d = { id: 'p', body: { kind: 'ruleSet', combinator: 'first-match', rules: [rule('a'), rule('a-2')] } };
  const r = mergeRules(d, file([rule('a'), rule('a')]), 'append');
  assert.deepEqual(ids(r.doc), ['a', 'a-2', 'a-3', 'a-4']);
}
// The combinator of the file is ignored when appending, taken when replacing.
assert.equal(mergeRules(doc(), file([rule('z')], { combinator: 'sum' }), 'append').doc.body.combinator, 'first-match');
{
  const r = mergeRules(doc(), file([rule('a'), rule('a')], { combinator: 'sum' }), 'replace');
  assert.deepEqual(ids(r.doc), ['a', 'a-2'], 'a replace keeps the ids of the file, apart from clashes within it');
  assert.equal(r.doc.body.combinator, 'sum');
  assert.deepEqual(r.renamed, [{ from: 'a', to: 'a-2' }]);
  assert.equal(mergeRules(doc(), file([rule('q')]), 'replace').doc.body.combinator, 'first-match');
}
// The id of the rule set itself counts, and nested rule sets are walked.
{
  const d = { id: 'p', body: { kind: 'ruleSet', id: 'root', combinator: 'first-match', rules: [{ kind: 'ruleSet', id: 'inner', combinator: 'sum', rules: [rule('deep')] }] } };
  const r = mergeRules(d, file([rule('root'), rule('deep'), { kind: 'ruleSet', id: 'inner', combinator: 'sum', rules: [rule('deep')] }]), 'append');
  assert.deepEqual(r.renamed, [{ from: 'root', to: 'root-2' }, { from: 'deep', to: 'deep-2' }, { from: 'inner', to: 'inner-2' }, { from: 'deep', to: 'deep-3' }]);
  assert.equal(r.doc.body.rules[3].rules[0].id, 'deep-3');
}
// Not a rule set.
assert.throws(() => mergeRules({ body: { kind: 'table', id: 't' } }, file([rule('a')]), 'append'), /rule set only/);
// A long id keeps within 63 characters.
{
  const long = 'x'.repeat(63);
  const u = uniqueId(long, new Set([long]));
  assert.equal(u.length, 63);
  assert.ok(u.endsWith('-2'));
}

console.log('rules tests passed');
