// The text of a policy document in JSON or YAML (FR-2.2). The browser parses
// and prints YAML with the yaml package. What it accepts means what the Go side
// means (spec.Decode): YAML 1.2 core schema, one document, string keys, no
// tags, and only values JSON can hold. Comments and layout are not kept: the
// document is stored as JSON.
import { Document, isScalar, parseDocument, visit } from 'yaml';
import type { Node } from 'yaml';

export type Format = 'json' | 'yaml';

/** A line and a column, both counted from 1. */
export type Position = { line: number; column: number };

/** The result of reading a text: the value, or the first problem and where it is. */
export type ParseResult = { ok: true; value: unknown } | { ok: false; message: string; at?: Position };

// Aliases may expand at most this many times, and the expanded value may have
// at most this many values. Both stop a small text from freezing the page.
const MAX_ALIAS_COUNT = 100;
const MAX_EXPANDED_VALUES = 1_000_000;

// Characters that Go's YAML reader refuses in text (tab, line feed and carriage return are allowed).
const RAW_REFUSED = /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f\u2028\u2029\ufeff\ufffe\uffff]/;
// Characters written as escapes when printed (tab and line feed stay as they are).
const ESCAPED = /[\u0000-\u0008\u000b-\u001f\u007f-\u009f\u2028\u2029\ufeff\ufffe\uffff]/g;
// Text with a character from either list, or a tab, is printed in double quotes.
const FORCE_DOUBLE = /[\u0000-\u0009\u000b-\u001f\u007f-\u009f\u2028\u2029\ufeff\ufffe\uffff]/;

// An anchor or alias name, as Go's reader takes it.
const ANCHOR_NAME = /^[A-Za-z0-9_-]+$/;

const YAML_OPTIONS = { version: '1.2', schema: 'core', uniqueKeys: true, intAsBigInt: true, maxAliasCount: MAX_ALIAS_COUNT, prettyErrors: false } as const;

/** Reads a text in the given format. A value is returned only when the whole text is accepted. */
export function parseRaw(format: Format, text: string): ParseResult {
  return format === 'yaml' ? parseYaml(text) : parseJson(text);
}

/** Prints a value in the given format; reading the result back gives the same value. */
export function printRaw(format: Format, value: unknown): string {
  return format === 'yaml' ? printYaml(value) : JSON.stringify(value, null, 2);
}

/** positionOf gives the line and column of a character offset in a text. */
export function positionOf(text: string, offset: number): Position {
  const before = text.slice(0, offset);
  return { line: before.split('\n').length, column: offset - before.lastIndexOf('\n') };
}

/** isMapping tells a document (a JSON object) from a list, a text or a number. */
export function isMapping(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function parseJson(text: string): ParseResult {
  try {
    return { ok: true, value: JSON.parse(text) };
  } catch (e) {
    const message = e instanceof Error ? e.message : String(e);
    const found = /\(line (\d+) column (\d+)\)/.exec(message);
    const offset = /position (\d+)/.exec(message);
    const at = found ? { line: Number(found[1]), column: Number(found[2]) } : offset ? positionOf(text, Number(offset[1])) : undefined;
    return { ok: false, message: message.replace(/ in JSON at position \d+.*$/, '').replace(/ \(line \d+ column \d+\)$/, ''), at };
  }
}

function parseYaml(text: string): ParseResult {
  const refusedChar = RAW_REFUSED.exec(text);
  if (refusedChar) {
    const hex = refusedChar[0].charCodeAt(0).toString(16).padStart(4, '0').toUpperCase();
    return { ok: false, message: `The character U+${hex} cannot appear in YAML text; write it as an escape such as \\u${hex.toLowerCase()} inside double quotes`, at: positionOf(text, refusedChar.index) };
  }
  const doc = parseDocument(text, YAML_OPTIONS);
  const syntax = doc.errors[0];
  if (syntax) return { ok: false, message: yamlMessage(syntax.code, syntax.message), at: positionOf(text, syntax.pos[0]) };

  const refusals: { offset: number; message: string }[] = [];
  const refuse = (offset: number | undefined, message: string): void => {
    refusals.push({ offset: offset ?? 0, message });
  };
  const tagged = (node: Node) => {
    if (!node.tag) return;
    // The node's range starts after its tag, so the tag is the "!" word before it.
    const start = node.range ? /!\S*\s*$/.exec(text.slice(0, node.range[0]))?.index : undefined;
    refuse(start ?? node.range?.[0], `The tag ${node.tag.replace('tag:yaml.org,2002:', '!!')} is not supported; write the value without a tag`);
  };
  // An anchor name is read by Go up to the first character outside letters, digits, - and _.
  const anchored = (node: Node) => {
    const name = (node as { anchor?: string }).anchor;
    if (name === undefined || ANCHOR_NAME.test(name)) return;
    refuse(node.range ? text.lastIndexOf(`&${name}`, node.range[0]) : undefined, `The anchor name &${name} may only hold letters, digits, - and _`);
  };
  let firstAlias: number | undefined;
  visit(doc, {
    // yaml calls only the most specific of these for a node, so each one checks tags.
    Collection(_, node) {
      tagged(node);
      anchored(node);
    },
    Pair(_, pair) {
      const key = pair.key as Node | null;
      if (!isScalar(key) || typeof key.value !== 'string') { refuse(key?.range?.[0], 'A key must be text: numbers, true, false and null are not keys'); return; }
      // A plain << is a merge key in Go's reader and text in the core schema; it is refused rather than read differently.
      if (key.value === '<<' && key.range && text.slice(key.range[0], key.range[1]) === '<<') refuse(key.range[0], 'The merge key << is not supported; write the fields out');
    },
    Scalar(_, node) {
      tagged(node);
      anchored(node);
      const v = node.value;
      if (typeof v === 'bigint' && !exactNumber(v)) refuse(node.range?.[0], `The integer ${text.slice(node.range?.[0], node.range?.[1])} cannot be stored exactly; use text, or a number JSON holds exactly`);
      else if (node.type === 'PLAIN' && node.range && readsDifferently(v, goInput(text, node.range))) {
        const source = text.slice(node.range[0], node.range[1]).trim();
        refuse(node.range[0], `${source} is read differently by other YAML tools; put it in quotes to keep it as text`);
      }
      if (typeof v === 'number' && !Number.isFinite(v)) refuse(node.range?.[0], 'NaN and infinities (.nan, .inf, -.inf) are not supported');
    },
    Alias(_, node) {
      if (firstAlias === undefined) firstAlias = node.range?.[0];
      const name = node.source ?? '';
      if (!ANCHOR_NAME.test(name)) refuse(node.range ? text.indexOf(`*${name}`, node.range[0]) : undefined, `The alias name *${name} may only hold letters, digits, - and _`);
    },
  });
  if (refusals.length > 0) {
    const first = refusals.reduce((a, b) => (b.offset < a.offset ? b : a));
    return { ok: false, message: first.message, at: positionOf(text, first.offset) };
  }

  let raw: unknown;
  try {
    raw = doc.toJS({ maxAliasCount: MAX_ALIAS_COUNT });
  } catch (e) {
    const message = e instanceof Error ? e.message : String(e);
    const expands = /alias count/i.test(message);
    return { ok: false, message: expands ? 'The aliases expand to too many values; remove some aliases' : message, at: positionAt(text, firstAlias) };
  }
  try {
    return { ok: true, value: plain(raw, { left: MAX_EXPANDED_VALUES, active: new Set() }) };
  } catch (e) {
    if (!(e instanceof RangeError)) throw e;
    const message = e.message === 'cycle' ? 'An alias refers to the value it is part of, which JSON cannot hold' : 'The aliases expand to too many values; remove some aliases';
    return { ok: false, message, at: positionAt(text, firstAlias) };
  }
}

// yamlMessage replaces the parser's messages that a policy author would not
// know with plain words, and drops the position the parser adds to its text.
function yamlMessage(code: string, message: string): string {
  if (code === 'DUPLICATE_KEY') return 'This key is written twice in the same mapping';
  if (code === 'MULTIPLE_DOCS') return 'The text holds more than one YAML document; write one document only';
  return message.replace(/ at line \d+, column \d+.*$/s, '').trim();
}

function positionAt(text: string, offset: number | undefined): Position | undefined {
  return offset === undefined ? undefined : positionOf(text, offset);
}

// exactNumber tells whether an integer is the same number as a JSON number.
function exactNumber(v: bigint): boolean {
  const n = Number(v);
  return Number.isFinite(n) && BigInt(n) === v;
}

// plain copies a value read from YAML into plain JSON values, with -0 as 0,
// and stops at a value that is too big or contains itself.
function plain(value: unknown, state: { left: number; active: Set<object> }): unknown {
  state.left -= 1;
  if (state.left < 0) throw new RangeError('expanded');
  if (typeof value === 'bigint') return Number(value);
  if (typeof value === 'number') return value === 0 ? 0 : value;
  if (value === null || typeof value !== 'object') return value;
  if (state.active.has(value)) throw new RangeError('cycle');
  state.active.add(value);
  try {
    if (Array.isArray(value)) return value.map(v => plain(v, state));
    return Object.fromEntries(Object.entries(value).map(([k, v]) => [k, plain(v, state)]));
  } finally {
    state.active.delete(value);
  }
}

function printYaml(value: unknown): string {
  // A JSON round trip turns -0 into 0 and drops undefined, as storing the document does.
  const json = value === undefined ? null : JSON.parse(JSON.stringify(value));
  const doc = new Document(json, { aliasDuplicateObjects: false });
  visit(doc, {
    Scalar(_, node) {
      if (typeof node.value === 'string' && needsDoubleQuotes(node.value)) node.type = 'QUOTE_DOUBLE';
    },
  });
  return doc.toString({ lineWidth: 0 }).replace(ESCAPED, c => `\\u${c.charCodeAt(0).toString(16).padStart(4, '0')}`);
}

// needsDoubleQuotes tells whether a string printed plain would read back as
// something else: another type or value in Go's reader, the merge key, or a
// character that has to be an escape.
function needsDoubleQuotes(s: string): boolean {
  return s === '<<' || FORCE_DOUBLE.test(s) || goResolve(s).kind !== 'str' || (s.includes('\n') && !blockSafe(s));
}

// blockSafe tells whether a block scalar reads a text with line breaks back
// exactly: no line starts or ends with a space or a tab, and the text does not
// start with a line break.
function blockSafe(s: string): boolean {
  return !s.startsWith('\n') && s.split('\n').every(line => !/^[ \t]/.test(line) && !/[ \t]$/.test(line));
}

// The text Go's reader resolves for a plain scalar: its own text, with the
// line breaks of a multi-line scalar folded into spaces.
function goInput(text: string, range: [number, number, number]): string {
  return text.slice(range[0], range[1]).trim().replace(/\s*\n\s*/g, ' ');
}

// readsDifferently tells whether a plain scalar that the UI reads as uiValue is
// read another way by yaml.v3, the reader of Go's YAML policy files.
function readsDifferently(uiValue: unknown, source: string): boolean {
  const input = typeof uiValue === 'string' ? uiValue : source;
  return !sameValue(uiValue, goResolve(input));
}

function sameValue(uiValue: unknown, go: GoValue): boolean {
  switch (go.kind) {
    case 'str': return typeof uiValue === 'string';
    case 'null': return uiValue === null;
    case 'bool': return uiValue === go.value;
    case 'num': {
      const n = typeof uiValue === 'bigint' ? Number(uiValue) : uiValue;
      return typeof n === 'number' && n === go.value;
    }
    case 'timestamp': return false;
  }
}

// GoValue is what yaml.v3 makes of an untagged plain scalar (its resolve function).
type GoValue = { kind: 'str' } | { kind: 'null' } | { kind: 'bool'; value: boolean } | { kind: 'num'; value: number } | { kind: 'timestamp' };

const STR: GoValue = { kind: 'str' };
const NULL: GoValue = { kind: 'null' };
const GO_WORDS = new Map<string, GoValue>([
  ['', NULL], ['~', NULL], ['null', NULL], ['Null', NULL], ['NULL', NULL],
  ['true', { kind: 'bool', value: true }], ['True', { kind: 'bool', value: true }], ['TRUE', { kind: 'bool', value: true }],
  ['false', { kind: 'bool', value: false }], ['False', { kind: 'bool', value: false }], ['FALSE', { kind: 'bool', value: false }],
  ['.nan', { kind: 'num', value: NaN }], ['.NaN', { kind: 'num', value: NaN }], ['.NAN', { kind: 'num', value: NaN }],
  ['.inf', { kind: 'num', value: Infinity }], ['.Inf', { kind: 'num', value: Infinity }], ['.INF', { kind: 'num', value: Infinity }],
  ['+.inf', { kind: 'num', value: Infinity }], ['+.Inf', { kind: 'num', value: Infinity }], ['+.INF', { kind: 'num', value: Infinity }],
  ['-.inf', { kind: 'num', value: -Infinity }], ['-.Inf', { kind: 'num', value: -Infinity }], ['-.INF', { kind: 'num', value: -Infinity }],
  ['<<', STR],
]);

const TS_DATE = '(\\d{4})-(\\d{1,2})-(\\d{1,2})';
const TS_TIME = '(\\d{1,2}):(\\d{1,2}):(\\d{1,2})(?:\\.\\d+)?';
// The layouts yaml.v3 accepts as timestamps: with T and a zone, with a space and no zone, or the date alone.
const TIMESTAMPS = [
  new RegExp(`^${TS_DATE}[Tt]${TS_TIME}(?:Z|([+-])(\\d{2}):(\\d{2}))$`),
  new RegExp(`^${TS_DATE} ${TS_TIME}$`),
  new RegExp(`^${TS_DATE}$`),
];

function isGoTimestamp(s: string): boolean {
  for (const re of TIMESTAMPS) {
    const m = re.exec(s);
    if (!m) continue;
    const [year, month, day] = [Number(m[1]), Number(m[2]), Number(m[3])];
    const daysInMonth = new Date(Date.UTC(year, month, 0)).getUTCDate();
    if (month < 1 || month > 12 || day < 1 || day > daysInMonth) return false;
    if (m.length > 4 && m[4] !== undefined) {
      const [hour, minute, second] = [Number(m[4]), Number(m[5]), Number(m[6])];
      if (hour > 23 || minute > 59 || second > 59) return false;
    }
    return true;
  }
  return false;
}

// goInt reads an integer as yaml.v3 does: underscores ignored, and the 0x, 0o,
// 0b and leading-zero octal forms. Undefined when it is not an integer it reads.
function goInt(plain: string): number | undefined {
  const m = /^([-+]?)(?:0[xX]([0-9a-fA-F]+)|0[oO]([0-7]+)|0[bB]([01]+)|0([0-7]+)|(0|[1-9][0-9]*))$/.exec(plain);
  if (!m) return undefined;
  const [sign, hex, oct, bin, legacy, dec] = [m[1], m[2], m[3], m[4], m[5], m[6]];
  const digits = hex !== undefined ? `0x${hex}` : oct !== undefined ? `0o${oct}` : bin !== undefined ? `0b${bin}` : legacy !== undefined ? `0o${legacy}` : dec;
  const value = BigInt(digits) * (sign === '-' ? BigInt(-1) : BigInt(1));
  if (value < -(BigInt(2) ** BigInt(63)) || value >= BigInt(2) ** BigInt(64)) return undefined;
  return Number(value);
}

// goPrefixedInt reads the lower-case 0b and 0o forms as yaml.v3 does after its
// general integer reading fails: the rest is read with its own sign, so 0b-1 is -1.
function goPrefixedInt(plain: string): number | undefined {
  const forms: [RegExp, number, number][] = [
    [/^0b([-+]?)([01]+)$/, 2, 1],
    [/^0o([-+]?)([0-7]+)$/, 8, 1],
    [/^-0b([01]+)$/, 2, -1],
    [/^-0o([0-7]+)$/, 8, -1],
  ];
  for (const [re, base, outer] of forms) {
    const m = re.exec(plain);
    if (!m) continue;
    const digits = m[m.length - 1];
    const inner = m.length > 2 && m[1] === '-' ? -1 : 1;
    const value = BigInt(base === 2 ? `0b${digits}` : `0o${digits}`) * BigInt(inner * outer);
    if (value < -(BigInt(2) ** BigInt(63)) || value >= BigInt(2) ** BigInt(64)) return undefined;
    return Number(value);
  }
  return undefined;
}

function finiteOrText(n: number): GoValue {
  return Number.isFinite(n) ? { kind: 'num', value: n } : STR;
}

/** goResolve is how yaml.v3 reads an untagged plain scalar with the text s. */
function goResolve(s: string): GoValue {
  const word = GO_WORDS.get(s);
  if (word) return word;
  // A decimal that starts with a dot is read with its underscores removed (.9_1 is 0.91).
  if (s.startsWith('.')) {
    const dotted = s.replace(/_/g, '');
    return /^\.[0-9]+([eE][-+]?[0-9]+)?$/.test(dotted) ? finiteOrText(Number(dotted)) : STR;
  }
  if (!/^[-+0-9]/.test(s)) return STR;
  if (isGoTimestamp(s)) return { kind: 'timestamp' };
  const plain = s.replace(/_/g, '');
  const int = goInt(plain) ?? goPrefixedInt(plain);
  if (int !== undefined) return { kind: 'num', value: int };
  if (/^[-+]?(\.[0-9]+|[0-9]+(\.[0-9]*)?)([eE][-+]?[0-9]+)?$/.test(plain)) return finiteOrText(Number(plain));
  return STR;
}

