// Unit test of decision tables as CSV.   node test/tablecsv.test.mjs
import { build } from 'esbuild';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-test-'));
const out = join(dir, 'tablecsv.mjs');
await build({ entryPoints: [join(root, 'src', 'tablecsv.ts')], bundle: true, format: 'esm', outfile: out, logLevel: 'warning' });
const { tableCSV, tableFromCSV, parseCSV, TableCSVError } = await import(pathToFileURL(out).href);
rmSync(dir, { recursive: true, force: true });

const table = () => ({
  kind: 'table', hitPolicy: 'priority', description: 'fees',
  columns: [{ id: 'tier', label: 'Customer tier' }, { id: 'amount' }],
  rows: [
    { id: 'gold', description: 'Gold, any amount', priority: 10, when: { tier: 'input.tier == "gold"' }, then: { outcome: 0, reason: 'Gold pays nothing' } },
    { id: 'small', when: { tier: 'input.tier == "standard"', amount: 'input.amount < 1000.0' }, then: { outcome: 1.5, reason: 'Flat fee, below 1000' } },
    { id: 'large', priority: -2, when: { amount: 'input.amount >= 1000.0' }, then: { outcomeExpr: 'input.amount * 0.002', obligations: [{ to: 'ops', type: 'notify' }] } },
    { id: 'odd', when: {}, then: { outcome: '=1+1', reason: 'two\nlines, a "quote" and \'more' } },
    { id: 'text-number', when: { amount: '-input.amount > 0.0' }, then: { outcome: '12' } },
    { id: 'empty-text', when: {}, then: { outcome: '' } },
    { id: 'apostrophe', when: {}, then: { outcome: '\'quoted', reason: '@here' } },
    { id: 'object', when: {}, then: { outcome: { fee: 12, kind: 'flat' } } },
    { id: 'yes', when: {}, then: { outcome: true } },
    { id: 'true-text', when: {}, then: { outcome: 'true' } },
  ],
});

// The file the command line writes for the same table (core/tablecsv.go):
// the two must stay in step. (Go writes the keys of a JSON object sorted,
// JavaScript in their order, so the keys here are sorted.)
const expected = `id,description,priority,when:tier,when:amount,outcome,outcomeExpr,reason,obligations
gold,"Gold, any amount",10,"input.tier == ""gold""",,0,,Gold pays nothing,
small,,,"input.tier == ""standard""",input.amount < 1000.0,1.5,,"Flat fee, below 1000",
large,,'-2,,input.amount >= 1000.0,,input.amount * 0.002,,"[{""to"":""ops"",""type"":""notify""}]"
odd,,,,,'=1+1,,"two
lines, a ""quote"" and 'more",
text-number,,,,'-input.amount > 0.0,"""12""",,,
empty-text,,,,,"""""",,,
apostrophe,,,,,''quoted,,'@here,
object,,,,,"{""fee"":12,""kind"":""flat""}",,,
yes,,,,,true,,,
true-text,,,,,"""true""",,,
`;
const csv = tableCSV(table());
assert.equal(csv, expected);

// The round trip gives the table back, and a second export the same file.
const back = tableFromCSV(csv, { ...table(), rows: [] });
assert.equal(back.rows, 10);
assert.deepEqual(back.body, table());
assert.equal(tableCSV(back.body), csv);
// The body given is not changed.
const given = table();
tableFromCSV('id,when:x,outcome\nr,true,1\n', given);
assert.deepEqual(given, table());

// By hand: another order, a byte order mark, CRLF, a new column, one left out.
const hand = tableFromCSV('\ufeffoutcome,when:region,id,when:tier\r\nALLOW,"input.region == ""eu""",eu,\r\n\r\n-1,,rest,"input.tier == ""gold"""\r\n', table());
assert.deepEqual(hand.body.columns, [{ id: 'region' }, { id: 'tier', label: 'Customer tier' }]);
assert.deepEqual(hand.body.rows, [
  { id: 'eu', when: { region: 'input.region == "eu"' }, then: { outcome: 'ALLOW' } },
  { id: 'rest', when: { tier: 'input.tier == "gold"' }, then: { outcome: -1 } },
]);
assert.equal(hand.body.hitPolicy, 'priority');

// parseCSV
assert.deepEqual(parseCSV('a,"b\r\nc",d\n1,2,3').map(r => r.cells), [['a', 'b\nc', 'd'], ['1', '2', '3']]);
assert.deepEqual(parseCSV('a,b\n"x\ny",z\n').map(r => r.line), [1, 2]);

// Mistakes, each with what the message says.
for (const [name, text, want] of [
  ['empty', '', /file is empty/],
  ['no rows', 'id,when:a,outcome\n', /no rows/],
  ['no id column', 'when:a,outcome\nx,1\n', /no id column/],
  ['no when column', 'id,outcome\nx,1\n', /no when:/],
  ['unknown column', 'id,when:a,result\nx,true,1\n', /Unknown column "result"/],
  ['column twice', 'id,when:a,when:a,outcome\nx,true,true,1\n', /twice/],
  ['when without id', 'id,when:,outcome\nx,true,1\n', /without a column id/],
  ['row without id', 'id,when:a,outcome\nx,true,1\n,true,2\n', /Line 3: the row has no id/],
  ['both', 'id,when:a,outcome,outcomeExpr\nx,true,1,input.a\n', /Line 2: the row has both/],
  ['neither', 'id,when:a,outcome,outcomeExpr\nx,true,,\n', /Line 2: the row has neither/],
  ['priority', 'id,priority,when:a,outcome\nx,high,true,1\n', /Line 2: priority "high"/],
  ['obligations', 'id,when:a,outcome,obligations\nx,true,1,{}\n', /Line 2: obligations must be a JSON array/],
  ['short line', 'id,when:a,outcome\nx,true\n', /Line 2: 2 cells, the header has 3/],
  ['open quote', 'id,when:a,outcome\nx,"true,1\n', /not closed/],
  ['bare quote', 'id,when:a,outcome\nx,a == "b",1\n', /quote inside a cell/],
]) {
  assert.throws(() => tableFromCSV(text, table()), e => e instanceof TableCSVError && want.test(e.message), name);
}
assert.throws(() => tableCSV({ kind: 'ruleSet' }), /not a decision table/);
assert.throws(() => tableFromCSV('id,when:a,outcome\nx,true,1\n', { kind: 'ruleSet' }), /not a decision table/);
console.log('tablecsv: ok');
