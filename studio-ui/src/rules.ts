// Import and export of the rules of a policy's top level rule set
// (TASK-031). Pure functions: parse and check a rules file, build one from
// a document, and merge one into a document with unique rule ids. The
// command line does the same in studioclient/rules.go; keep the two in step.
//
// File format `policy-manager.rules/v1`:
//   { "format": "policy-manager.rules/v1", "combinator": optional, "rules": [ rule objects ] }

export const RULES_FORMAT = 'policy-manager.rules/v1';
const MAX_NODE_ID = 63;
const COMBINATORS = ['deny-overrides', 'first-match', 'permit-overrides', 'priority', 'sum', 'max'];

type Doc = Record<string, any>;
export interface RulesFile { format: string; combinator?: string; rules: Doc[] }
export interface Rename { from: string; to: string }
export type MergeMode = 'append' | 'replace';

export class RulesError extends Error {}

const isObject = (v: unknown): v is Doc => typeof v === 'object' && v !== null && !Array.isArray(v);

// parseRulesFile reads the text of a file. The rules themselves are
// checked by Studio's validation once they are in the document.
export function parseRulesFile(text: string): RulesFile {
  let v: unknown;
  try { v = JSON.parse(text); } catch { throw new RulesError('The file is not JSON.'); }
  if (!isObject(v)) throw new RulesError('A rules file is a JSON object.');
  if (v.format !== RULES_FORMAT) throw new RulesError(`Unsupported format ${JSON.stringify(v.format ?? null)}: a rules file says "${RULES_FORMAT}".`);
  for (const k of Object.keys(v)) {
    if (k !== 'format' && k !== 'combinator' && k !== 'rules') throw new RulesError(`Unknown field "${k}" in the rules file.`);
  }
  if (!Array.isArray(v.rules) || v.rules.length === 0) throw new RulesError('The rules file has no rules.');
  if (v.combinator !== undefined && (typeof v.combinator !== 'string' || !COMBINATORS.includes(v.combinator))) {
    throw new RulesError(`Unknown combinator ${JSON.stringify(v.combinator)}.`);
  }
  v.rules.forEach((r: unknown, i: number) => {
    if (!isObject(r)) throw new RulesError(`Rule ${i + 1} is not an object.`);
    if (typeof r.id !== 'string' || r.id === '') throw new RulesError(`Rule ${i + 1} has no id.`);
  });
  const file: RulesFile = { format: RULES_FORMAT, rules: v.rules as Doc[] };
  if (v.combinator !== undefined) file.combinator = v.combinator as string;
  return file;
}

// rulesOf is the rules file of the document's top level rule set.
export function rulesOf(doc: Doc): RulesFile {
  const body = doc.body;
  if (!isObject(body) || body.kind !== 'ruleSet') throw new RulesError('The policy body is not a rule set: only a rule set has rules to export.');
  const file: RulesFile = { format: RULES_FORMAT, rules: Array.isArray(body.rules) ? structuredClone(body.rules) : [] };
  if (typeof body.combinator === 'string') file.combinator = body.combinator;
  return file;
}

// The ids of a node and of the nodes below it: rules of rule sets and
// rows of tables.
function collectIds(node: unknown, used: Set<string>) {
  if (!isObject(node)) return;
  if (typeof node.id === 'string') used.add(node.id);
  for (const key of ['rules', 'rows']) {
    if (Array.isArray(node[key])) node[key].forEach((n: unknown) => collectIds(n, used));
  }
}

export function uniqueId(id: string, used: Set<string>): string {
  for (let n = 2; ; n++) {
    const suffix = `-${n}`;
    const base = id.length + suffix.length > MAX_NODE_ID ? id.slice(0, MAX_NODE_ID - suffix.length) : id;
    if (!used.has(base + suffix)) return base + suffix;
  }
}

function renameClashes(node: Doc, used: Set<string>, renamed: Rename[]) {
  if (typeof node.id === 'string') {
    if (used.has(node.id)) {
      const to = uniqueId(node.id, used);
      renamed.push({ from: node.id, to });
      node.id = to;
    }
    used.add(node.id);
  }
  for (const key of ['rules', 'rows']) {
    if (Array.isArray(node[key])) node[key].forEach((n: unknown) => { if (isObject(n)) renameClashes(n, used, renamed); });
  }
}

// mergeRules returns a copy of the document with the rules of the file at
// the end of its top level rule set, or, in mode replace, in place of its
// rules (and the file's combinator, if it has one, becomes the set's). A
// rule id that the document already has, or that an earlier rule of the
// file has, gets a numeric suffix; the changes are listed in renamed. The
// document is not changed.
export function mergeRules(doc: Doc, file: RulesFile, mode: MergeMode): { doc: Doc; renamed: Rename[] } {
  const body = doc.body;
  if (!isObject(body) || body.kind !== 'ruleSet') throw new RulesError('The policy body is not a rule set: rules can be imported into a rule set only.');
  const used = new Set<string>();
  if (typeof body.id === 'string') used.add(body.id);
  const existing: unknown[] = Array.isArray(body.rules) ? body.rules : [];
  if (mode === 'append') existing.forEach(r => collectIds(r, used));
  const renamed: Rename[] = [];
  const added = structuredClone(file.rules);
  added.forEach(r => renameClashes(r, used, renamed));
  const next: Doc = { ...body, rules: mode === 'replace' ? added : [...structuredClone(existing), ...added] };
  if (mode === 'replace' && file.combinator) next.combinator = file.combinator;
  return { doc: { ...doc, body: next }, renamed };
}

// The text of a rules file, as it is downloaded.
export function rulesFileText(file: RulesFile): string {
  return JSON.stringify(file, null, 2) + '\n';
}
