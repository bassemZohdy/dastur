// The rows of a decision table as CSV (FEAT-013.4). Pure functions: write
// the CSV of a table body, and read one back into a table body. The command
// line does the same in core/tablecsv.go; keep the two in step. The format
// is described in docs/import-export.md:
//
//   id,description,priority,when:<column id>...,outcome,outcomeExpr,reason,obligations

type Doc = Record<string, any>;

export class TableCSVError extends Error {}

const WHEN = 'when:';
const FIXED = ['id', 'description', 'priority', 'outcome', 'outcomeExpr', 'reason', 'obligations'];
const MAX_ROWS = 10000;

const isObject = (v: unknown): v is Doc => typeof v === 'object' && v !== null && !Array.isArray(v);

// A spreadsheet runs a cell that starts with one of these as a formula.
function guard(cell: string): string {
  return cell !== '' && '=+-@\t\r\''.includes(cell[0]) ? `'${cell}` : cell;
}
const unguard = (cell: string) => (cell.startsWith('\'') ? cell.slice(1) : cell);

function isJSON(text: string): boolean {
  try { JSON.parse(text); return true; } catch { return false; }
}

// A string as it is, unless it is empty or would read back as another JSON
// value; anything else as JSON.
function valueCell(v: unknown): string {
  if (typeof v === 'string' && v !== '' && !isJSON(v)) return v;
  return JSON.stringify(v);
}

// The quoting of Go's encoding/csv, so that both write the same file.
function quote(field: string): string {
  if (field === '') return field;
  if (field === '\\.' || /[",\r\n]/.test(field) || field[0] === ' ' || field[0] === '\t') {
    return `"${field.replace(/"/g, '""')}"`;
  }
  return field;
}

// tableCSV is the CSV of the rows of a table body.
export function tableCSV(body: unknown): string {
  if (!isObject(body) || body.kind !== 'table') throw new TableCSVError('The policy body is not a decision table: only a table has rows to export as CSV.');
  const columns: string[] = [];
  for (const c of Array.isArray(body.columns) ? body.columns : []) {
    if (!isObject(c) || typeof c.id !== 'string' || c.id === '') throw new TableCSVError('A column of the table has no id.');
    columns.push(c.id);
  }
  const lines = [['id', 'description', 'priority', ...columns.map(c => WHEN + c), 'outcome', 'outcomeExpr', 'reason', 'obligations']];
  const str = (m: unknown, key: string) => (isObject(m) && typeof m[key] === 'string' ? m[key] as string : '');
  (Array.isArray(body.rows) ? body.rows : []).forEach((row: unknown, i: number) => {
    if (!isObject(row)) throw new TableCSVError(`Row ${i + 1} of the table is not an object.`);
    const when = isObject(row.when) ? row.when : {};
    for (const name of Object.keys(when)) {
      if (!columns.includes(name)) throw new TableCSVError(`Row ${i + 1} (${str(row, 'id')}) has a cell for ${name}, which is not a column of the table.`);
    }
    const then = isObject(row.then) ? row.then : {};
    lines.push([
      str(row, 'id'), str(row, 'description'), row.priority === undefined ? '' : String(row.priority),
      ...columns.map(c => str(when, c)),
      'outcome' in then ? valueCell(then.outcome) : '', str(then, 'outcomeExpr'), str(then, 'reason'),
      'obligations' in then ? JSON.stringify(then.obligations) : '',
    ].map(guard));
  });
  return lines.map(l => l.map(quote).join(',')).join('\n') + '\n';
}

// parseCSV reads RFC 4180 CSV: quoted cells may hold commas, quotes ("") and
// line breaks. Empty lines are skipped. Every line has as many cells as the
// first. It returns the records with the line each starts on.
export function parseCSV(text: string): { cells: string[]; line: number }[] {
  if (text.startsWith('\ufeff')) text = text.slice(1);
  const out: { cells: string[]; line: number }[] = [];
  let i = 0, line = 1;
  while (i < text.length) {
    const start = line;
    const cells: string[] = [];
    if (text[i] === '\n' || (text[i] === '\r' && text[i + 1] === '\n')) { // an empty line
      i += text[i] === '\r' ? 2 : 1; line++;
      continue;
    }
    for (;;) {
      let cell = '';
      if (text[i] === '"') {
        i++;
        for (;;) {
          if (i >= text.length) throw new TableCSVError(`Line ${start}: a quoted cell is not closed.`);
          if (text[i] === '"') {
            if (text[i + 1] === '"') { cell += '"'; i += 2; continue; }
            i++;
            break;
          }
          if (text[i] === '\n') line++;
          if (text[i] === '\r' && text[i + 1] === '\n') { i++; continue; }
          cell += text[i++];
        }
        if (i < text.length && text[i] !== ',' && text[i] !== '\n' && text[i] !== '\r') {
          throw new TableCSVError(`Line ${line}: text after the closing quote of a cell.`);
        }
      } else {
        while (i < text.length && text[i] !== ',' && text[i] !== '\n' && !(text[i] === '\r' && text[i + 1] === '\n')) {
          if (text[i] === '"') throw new TableCSVError(`Line ${line}: a quote inside a cell that is not quoted; quote the cell and write the quote twice.`);
          cell += text[i++];
        }
      }
      cells.push(cell);
      if (text[i] === ',') { i++; continue; }
      if (text[i] === '\r') i++;
      if (text[i] === '\n') { i++; line++; }
      break;
    }
    if (out.length > 0 && cells.length !== out[0].cells.length) {
      throw new TableCSVError(`Line ${start}: ${cells.length} cells, the header has ${out[0].cells.length}.`);
    }
    out.push({ cells, line: start });
  }
  return out;
}

// tableFromCSV puts the rows of the CSV in place of the rows of a table
// body, and returns the new body (the one given is not changed). The
// columns of the table become the when: columns of the header, in its
// order; a column the table has keeps its label. The expressions and
// outcomes are checked by the validation of the policy.
export function tableFromCSV(text: string, body: unknown): { body: Doc; rows: number } {
  if (!isObject(body) || body.kind !== 'table') throw new TableCSVError('The policy body is not a decision table: CSV rows can be imported into a table only.');
  const records = parseCSV(text);
  if (records.length === 0) throw new TableCSVError('The file is empty: the first line names the columns.');
  const at = new Map<string, number>();
  const columns: string[] = [];
  records[0].cells.forEach((raw, i) => {
    const h = raw.trim();
    if (at.has(h)) throw new TableCSVError(`The header names ${h} twice.`);
    at.set(h, i);
    if (h.startsWith(WHEN)) {
      if (h === WHEN) throw new TableCSVError('The header has a when: column without a column id.');
      columns.push(h.slice(WHEN.length));
    } else if (!FIXED.includes(h)) {
      throw new TableCSVError(`Unknown column "${h}" in the header: the columns are ${FIXED.join(', ')} and when:<column id>.`);
    }
  });
  if (!at.has('id')) throw new TableCSVError('The header has no id column.');
  if (columns.length === 0) throw new TableCSVError('The header has no when:<column id> column: a table needs at least one.');
  if (records.length - 1 > MAX_ROWS) throw new TableCSVError(`The file has more than ${MAX_ROWS} rows.`);
  const rows = records.slice(1).map(({ cells, line }) => {
    const fail = (m: string) => new TableCSVError(`Line ${line}: ${m}`);
    const cell = (name: string) => (at.has(name) ? unguard(cells[at.get(name)!]) : '');
    const row: Doc = { id: cell('id').trim() };
    if (row.id === '') throw fail('the row has no id.');
    if (cell('description') !== '') row.description = cell('description');
    const p = cell('priority').trim();
    if (p !== '') {
      if (!/^[+-]?\d+$/.test(p)) throw fail(`priority "${p}" is not a whole number.`);
      row.priority = Number(p);
    }
    const when: Doc = {};
    for (const c of columns) {
      const src = cell(WHEN + c);
      if (src.trim() !== '') when[c] = src;
    }
    row.when = when;
    const then: Doc = {};
    const outcome = cell('outcome'), expr = cell('outcomeExpr');
    if (outcome !== '' && expr !== '') throw fail('the row has both outcome and outcomeExpr: fill in one.');
    if (outcome === '' && expr === '') throw fail('the row has neither outcome nor outcomeExpr (an empty text outcome is written "").');
    if (expr !== '') then.outcomeExpr = expr;
    else then.outcome = isJSON(outcome) ? JSON.parse(outcome) : outcome;
    if (cell('reason') !== '') then.reason = cell('reason');
    const o = cell('obligations').trim();
    if (o !== '') {
      let list: unknown;
      try { list = JSON.parse(o); } catch { list = undefined; }
      if (!Array.isArray(list)) throw fail('obligations must be a JSON array.');
      then.obligations = list;
    }
    row.then = then;
    return row;
  });
  if (rows.length === 0) throw new TableCSVError('The file has a header and no rows.');
  const labels = new Map<string, unknown>();
  for (const c of Array.isArray(body.columns) ? body.columns : []) {
    if (isObject(c) && typeof c.id === 'string' && 'label' in c) labels.set(c.id, c.label);
  }
  const next = structuredClone(body);
  next.columns = columns.map(c => (labels.has(c) ? { id: c, label: labels.get(c) } : { id: c }));
  next.rows = rows;
  return { body: next, rows: rows.length };
}
