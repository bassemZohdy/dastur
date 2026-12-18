// Import and export (TASK-031): the Import page of policies, the Export
// button of a policy, the card that moves the rules of a rule set in and
// out of the editor, and the one that does the same for the rows of a
// decision table as CSV (FEAT-013.4).
import { useState } from 'preact/hooks';
import { ApiError, api, can } from './api';
import type { Doc, ImportReport, OnExisting } from './api';
import { downloadText, readTextFile } from './files';
import { IssueList } from './fields';
import { RulesError, mergeRules, parseRulesFile, rulesFileText, rulesOf } from './rules';
import type { MergeMode, RulesFile } from './rules';
import { TableCSVError, tableCSV, tableFromCSV } from './tablecsv';

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

// ExportButton downloads the policy as <id>.policy.json: its draft, or
// the latest version when it has no draft.
export function ExportButton({ id, disabled }: { id: string; disabled?: boolean }) {
  const [error, setError] = useState('');
  const run = async () => {
    setError('');
    try {
      const { text, filename } = await api.exportPolicy(id);
      downloadText(filename, JSON.stringify(JSON.parse(text), null, 2) + '\n');
    } catch (e) { setError(message(e)); }
  };
  return (
    <>
      <button type="button" onClick={run} disabled={disabled}
        title="Download the policy with its test cases and shared outcome types as a file: the draft if there is one, else the latest version. Changes not yet saved are not in it.">Export</button>
      {error && <span class="field-error" role="alert">{error}</span>}
    </>
  );
}

const actionText: Record<string, string> = {
  created: 'Will be created as a draft', replaced: 'Its draft will be replaced', skipped: 'Left as it is',
  conflict: 'Already exists', invalid: 'Cannot be imported',
};
const doneText: Record<string, string> = { created: 'Created as a draft', replaced: 'Draft replaced' };
const chipOf = (action: string) => (action === 'conflict' || action === 'invalid' || action === 'forbidden' ? 'chip invalid' : action === 'skipped' || action === 'exists' ? 'chip muted' : 'chip good');

// ImportPolicies reads an export file (or a policy document, or an
// array of them), shows what an import would do, and then imports it.
// An import creates drafts and publishes nothing.
export function ImportPolicies(props: { go: (to: string) => void; imported: () => void }) {
  const [text, setText] = useState('');
  const [onExisting, setOnExisting] = useState<OnExisting>('fail');
  const [includeProfiles, setIncludeProfiles] = useState(false);
  const [report, setReport] = useState<ImportReport | null>(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState('');
  const reset = () => { setReport(null); setError(''); };
  const body = (): unknown | undefined => {
    try { return JSON.parse(text); } catch {
      setError('This is not JSON. Choose an export file, or paste its content.');
      return undefined;
    }
  };
  const choose = async (e: Event) => {
    const file = (e.target as HTMLInputElement).files?.[0];
    reset();
    if (!file) return;
    try { setText(await readTextFile(file)); } catch (err) { setError(message(err)); }
  };
  const run = async (dryRun: boolean) => {
    reset();
    const b = body();
    if (b === undefined) return;
    setBusy(dryRun ? 'check' : 'import');
    try {
      const r = await api.importPolicies(b, onExisting, dryRun, includeProfiles);
      setReport(r);
      if (r.applied) props.imported();
    } catch (err) {
      setError(err instanceof ApiError && err.code === 'REQUEST_TOO_LARGE' ? 'The file is larger than this Studio takes in one request. Import it in parts.' : message(err));
    } finally { setBusy(''); }
  };
  const failed = !!report && (report.policies.some(p => p.action === 'conflict' || p.action === 'invalid') || report.outcomeTypes.some(t => t.action === 'forbidden' || t.action === 'invalid') || (report.profiles ?? []).some(t => t.action === 'forbidden' || t.action === 'invalid'));
  const ready = !!report && report.dryRun && !failed;
  return (
    <main class="content">
      <h1>Import policies</h1>
      <p class="section-note">Brings policies, with their saved test cases and the shared outcome types they name, from an export file of this or another Studio. Every policy becomes a draft that is validated as usual; nothing is published, and publishing, review and the namespace rules apply to the drafts afterwards.</p>
      <section class="card">
        <h2>1. The file</h2>
        <div class="field">
          <label for="import-file">Export file</label>
          <input id="import-file" type="file" accept=".json,application/json" onChange={choose} />
          <p class="hint">An export file (dastur.export/v1), a single policy document, or a JSON array of policy documents.</p>
        </div>
        <div class="field wide">
          <label for="import-text">Or paste the JSON</label>
          <textarea id="import-text" class="code" rows={8} value={text} spellcheck={false} onInput={e => { setText((e.target as HTMLTextAreaElement).value); reset(); }} />
        </div>
      </section>
      <section class="card">
        <h2>2. If a policy already exists</h2>
        <div role="radiogroup" aria-label="If a policy already exists">
          {([['fail', 'Stop and report a conflict', 'Nothing is imported until no policy of the file exists here.'], ['skip', 'Skip it', 'The policy here stays as it is.'], ['replace', 'Replace its draft', 'The draft, or a new draft started from its latest version, takes the file\'s document and test cases. Published versions do not change.']] as [OnExisting, string, string][]).map(([v, label, hint]) => (
            <label key={v} class="choice">
              <input type="radio" name="on-existing" value={v} checked={onExisting === v} onChange={() => { setOnExisting(v); reset(); }} />
              <span> {label}</span> <span class="hint">{hint}</span>
            </label>
          ))}
        </div>
      </section>
      <section class="card">
        <h2>3. Custom profiles</h2>
        <label class="choice">
          <input type="checkbox" checked={includeProfiles} onChange={e => { setIncludeProfiles((e.target as HTMLInputElement).checked); reset(); }} />
          <span> Include profiles</span> <span class="hint">Creates or replaces the custom profiles of the file, which needs the permission to configure. Namespaces and environments in the file are never imported; the report warns when they differ from this Studio's.</span>
        </label>
      </section>
      <div class="row">
        <button type="button" onClick={() => run(true)} disabled={!text.trim() || !!busy}>{busy === 'check' ? 'Checking…' : 'Check the import'}</button>
        <button type="button" class="primary" onClick={() => run(false)} disabled={!ready || !!busy}
          title={ready ? '' : 'Check the import first: it shows what would happen, and nothing is stored by the check'}>{busy === 'import' ? 'Importing…' : 'Import'}</button>
        <button type="button" class="quiet" onClick={() => props.go('/')}>Close</button>
      </div>
      <div aria-live="polite">
        {error && <p class="field-error" role="alert">{error}</p>}
        {report && (
          <section class="card" aria-label="Import report">
            <h2>{report.applied ? 'Imported' : report.dryRun ? (failed ? 'The import would not go through' : 'This is what the import would do') : 'Nothing was imported'}</h2>
            {report.applied && <p class="notice">Drafts were created for the policies below. Review each, then publish it from its page.</p>}
            {!report.applied && !report.dryRun && <p class="field-error" role="alert">Nothing was stored. Fix what is reported, or choose another way to treat existing policies.</p>}
            {report.outcomeTypes.length > 0 && (
              <>
                <h3>Shared outcome types</h3>
                <ul class="plain">{report.outcomeTypes.map(t => (
                  <li key={t.name}><code>{t.name}</code> <span class={chipOf(t.action)}>{t.action === 'created' ? (report.applied ? 'registered' : 'will be registered') : t.action}</span>{t.message ? ` ${t.message}` : ''}</li>
                ))}</ul>
              </>
            )}
            {(report.profiles ?? []).length > 0 && (
              <>
                <h3>Custom profiles</h3>
                <ul class="plain">{report.profiles.map(t => (
                  <li key={t.name}><code>{t.name}</code> <span class={chipOf(t.action === 'replaced' ? 'created' : t.action === 'unchanged' ? 'exists' : t.action)}>{t.action === 'created' || t.action === 'replaced' ? (report.applied ? t.action : `will be ${t.action}`) : t.action}</span>{t.message ? ` ${t.message}` : ''}</li>
                ))}</ul>
              </>
            )}
            <h3>Policies</h3>
            <ul class="plain">{report.policies.map((p, i) => (
              <li key={`${p.id}:${i}`}>
                <code>{p.id}</code> <span class={chipOf(p.action)}>{report.applied ? (doneText[p.action] ?? actionText[p.action]) : actionText[p.action]}</span>
                {p.tests > 0 && <span class="hint"> · {p.tests} test {p.tests === 1 ? 'case' : 'cases'}</span>}
                {report.applied && (p.action === 'created' || p.action === 'replaced') && <> · <a href={`/policies/${p.id}`} onClick={e => { e.preventDefault(); props.go(`/policies/${p.id}`); }}>open</a></>}
                {p.message && (p.action === 'conflict' || p.action === 'skipped') && <span class="hint"> · {p.message}</span>}
                {p.issues && p.issues.length > 0 && p.action !== 'conflict' && <IssueList issues={p.issues} />}
              </li>
            ))}</ul>
            {(report.warnings ?? []).length > 0 && (
              <>
                <h3>Warnings</h3>
                <ul class="plain" aria-label="Warnings">{report.warnings.map((w, i) => <li key={i} class="notice">{w}</li>)}</ul>
              </>
            )}
          </section>
        )}
      </div>
    </main>
  );
}

// RulesTransfer exports the rules of the policy's top level rule set to a
// file, and imports a rules file into the editor document, at the end or in
// place of the rules. What is imported shows in the form and is checked by
// the live validation like any change; it is saved with the draft.
export function RulesTransfer(props: { id: string; doc: Doc; apply: (next: Doc, note: string) => void }) {
  const { id, doc } = props;
  const [file, setFile] = useState<RulesFile | null>(null);
  const [fileName, setFileName] = useState('');
  const [mode, setMode] = useState<MergeMode>('append');
  const [error, setError] = useState('');
  if (doc.body?.kind !== 'ruleSet') return null;
  const exportRules = () => {
    setError('');
    try { downloadText(`${id}.rules.json`, rulesFileText(rulesOf(doc))); } catch (e) { setError(message(e)); }
  };
  const choose = async (e: Event) => {
    const input = e.target as HTMLInputElement;
    const f = input.files?.[0];
    setError(''); setFile(null); setFileName('');
    if (!f) return;
    try {
      setFile(parseRulesFile(await readTextFile(f)));
      setFileName(f.name);
    } catch (err) { setError(err instanceof RulesError ? `${f.name}: ${err.message}` : message(err)); }
  };
  const importRules = () => {
    if (!file) return;
    setError('');
    try {
      const { doc: next, renamed } = mergeRules(doc, file, mode);
      const n = file.rules.length;
      const what = `${n} ${n === 1 ? 'rule' : 'rules'} ${mode === 'replace' ? 'replace the rules' : 'added at the end'}`;
      const note = renamed.length
        ? `${what}. ${renamed.length === 1 ? 'One rule has' : `${renamed.length} rules have`} an id the policy already used and got a new one: ${renamed.map(r => `${r.from} → ${r.to}`).join(', ')}. Save the draft to keep the change.`
        : `${what}. Save the draft to keep the change.`;
      props.apply(next, note);
      setFile(null); setFileName('');
      const input = document.getElementById('rules-file') as HTMLInputElement | null;
      if (input) input.value = '';
    } catch (err) { setError(message(err)); }
  };
  return (
    <section class="card" aria-label="Import and export of rules">
      <h3>Export and import rules</h3>
      <p class="section-note">The rules of the top level rule set as a file (dastur.rules/v1), to reuse them in another policy. An import changes the document you are editing; the live validation checks it, and nothing is stored until you save.</p>
      <div class="row end">
        <button type="button" onClick={exportRules}>Export rules</button>
        {can('write') && (
          <>
            <div class="field">
              <label for="rules-file">Rules file to import</label>
              <input id="rules-file" type="file" accept=".json,application/json" onChange={choose} />
            </div>
            <div role="radiogroup" aria-label="Where the imported rules go">
              <label class="choice"><input type="radio" name="rules-mode" checked={mode === 'append'} onChange={() => setMode('append')} /> Add to the end</label>
              <label class="choice"><input type="radio" name="rules-mode" checked={mode === 'replace'} onChange={() => setMode('replace')} /> Replace the rules</label>
            </div>
            <button type="button" class="primary" onClick={importRules} disabled={!file}>Import rules</button>
          </>
        )}
      </div>
      {file && <p class="hint">{fileName} has {file.rules.length} {file.rules.length === 1 ? 'rule' : 'rules'}{mode === 'replace' && file.combinator ? ` and the combinator ${file.combinator}` : ''}.</p>}
      {error && <p class="field-error" role="alert">{error}</p>}
    </section>
  );
}

// TableTransfer exports the rows of the policy's decision table as CSV,
// and imports a CSV file in place of the rows of the editor document (the
// format of docs/import-export.md, the same as `dastur table`). What is
// imported shows in the form and is checked by the live validation; it is
// saved with the draft.
export function TableTransfer(props: { id: string; doc: Doc; apply: (next: Doc, note: string) => void }) {
  const { id, doc } = props;
  const [text, setText] = useState<string | null>(null);
  const [fileName, setFileName] = useState('');
  const [error, setError] = useState('');
  if (doc.body?.kind !== 'table') return null;
  const exportCSV = () => {
    setError('');
    try { downloadText(`${id}.table.csv`, tableCSV(doc.body), 'text/csv'); } catch (e) { setError(message(e)); }
  };
  const choose = async (e: Event) => {
    const f = (e.target as HTMLInputElement).files?.[0];
    setError(''); setText(null); setFileName('');
    if (!f) return;
    try {
      const t = await readTextFile(f);
      tableFromCSV(t, doc.body); // reports a mistake of the file now, before the import
      setText(t); setFileName(f.name);
    } catch (err) { setError(err instanceof TableCSVError ? `${f.name}: ${err.message}` : message(err)); }
  };
  const importCSV = () => {
    if (text === null) return;
    setError('');
    try {
      const { body, rows } = tableFromCSV(text, doc.body);
      props.apply({ ...doc, body }, `${rows} ${rows === 1 ? 'row replaces' : 'rows replace'} the rows of the table. Save the draft to keep the change.`);
      setText(null); setFileName('');
      const input = document.getElementById('table-file') as HTMLInputElement | null;
      if (input) input.value = '';
    } catch (err) { setError(err instanceof TableCSVError ? `${fileName}: ${err.message}` : message(err)); }
  };
  const rowCount = text === null ? 0 : (() => { try { return tableFromCSV(text, doc.body).rows; } catch { return 0; } })();
  return (
    <section class="card" aria-label="Import and export of the table as CSV">
      <h3>Export and import the table as CSV</h3>
      <p class="section-note">The rows of the table as a CSV file, to edit them in a spreadsheet. The hit policy and the column labels stay here. An import replaces the rows and the columns of the document you are editing; the live validation checks it, and nothing is stored until you save.</p>
      <div class="row end">
        <button type="button" onClick={exportCSV}>Export CSV</button>
        {can('write') && (
          <>
            <div class="field">
              <label for="table-file">CSV file to import</label>
              <input id="table-file" type="file" accept=".csv,text/csv" onChange={choose} />
            </div>
            <button type="button" class="primary" onClick={importCSV} disabled={text === null}>Replace the rows</button>
          </>
        )}
      </div>
      {text !== null && <p class="hint">{fileName} has {rowCount} {rowCount === 1 ? 'row' : 'rows'}.</p>}
      {error && <p class="field-error" role="alert">{error}</p>}
    </section>
  );
}
