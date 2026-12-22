// The text of a policy document in JSON or YAML (FR-2.2). The browser parses
// and prints YAML with the yaml package. What it accepts means what the Go side
// means (spec.Decode): YAML 1.2 core schema, one document, string keys, no
// tags, and only values JSON can hold. Comments and layout are not kept: the
// document is stored as JSON.
import { isScalar, parseDocument, stringify, visit } from 'yaml';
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
  let firstAlias: number | undefined;
  visit(doc, {
    // yaml calls only the most specific of these for a node, so each one checks tags.
    Collection(_, node) {
      tagged(node);
    },
    Pair(_, pair) {
      const key = pair.key as Node | null;
      if (!isScalar(key) || typeof key.value !== 'string') { refuse(key?.range?.[0], 'A key must be text: numbers, true, false and null are not keys'); return; }
      // A plain << is a merge key in Go's reader and text in the core schema; it is refused rather than read differently.
      if (key.value === '<<' && key.range && text.slice(key.range[0], key.range[1]) === '<<') refuse(key.range[0], 'The merge key << is not supported; write the fields out');
    },
    Scalar(_, node) {
      tagged(node);
      const v = node.value;
      if (typeof v === 'bigint' && !exactNumber(v)) refuse(node.range?.[0], `The integer ${text.slice(node.range?.[0], node.range?.[1])} cannot be stored exactly; use text, or a number JSON holds exactly`);
      if (typeof v === 'number' && !Number.isFinite(v)) refuse(node.range?.[0], 'NaN and infinities (.nan, .inf, -.inf) are not supported');
    },
    Alias(_, node) {
      if (firstAlias === undefined) firstAlias = node.range?.[0];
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
  return stringify(json, { lineWidth: 0, aliasDuplicateObjects: false });
}
