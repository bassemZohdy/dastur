// Import and export (TASK-031): the Import page of policies, the Export
// button of a policy, the card that moves the rules of a rule set in and
// out of the editor, and the one that does the same for the rows of a
// decision table as CSV (FEAT-013.4).
import { useEffect, useState } from 'preact/hooks';
import { ApiError, api, can, canIn } from './api';
import type { Doc, ImportFinding, ImportOrigin, ImportReport, Namespace, OnExisting } from './api';
import { downloadText, readTextFile } from './files';
import { IssueList, SelectField, TextField, when } from './fields';
import { languageOf } from './importsource';
import type { Language } from './importsource';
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
  conflict: 'Already exists', invalid: 'Cannot be imported', refused: 'Refused: outside the subset, not imported',
};
const doneText: Record<string, string> = { created: 'Created as a draft', replaced: 'Draft replaced' };
const chipOf = (action: string) => (action === 'conflict' || action === 'invalid' || action === 'forbidden' || action === 'refused' ? 'chip invalid' : action === 'skipped' || action === 'exists' ? 'chip muted' : 'chip good');
const languageName: Record<Language, string> = { json: 'JSON', dmn: 'DMN', cedar: 'Cedar', rego: 'Rego' };
// The words the page uses for the units of each language (one, several) and for the file's kind.
const unitWords: Record<string, { one: string; many: string; kind: string }> = {
  dmn: { one: 'decision', many: 'decisions', kind: 'decision tables' },
  cedar: { one: 'policy set', many: 'policy sets', kind: 'policies' },
  rego: { one: 'rule', many: 'rules', kind: 'modules' },
};

// Warnings and refusals of one translated policy: the code, the message, and
// where in the file it is (when that is not the policy's own id).
function FindingList(props: { label: string; list: ImportFinding[]; id: string; refused?: boolean }) {
  if (props.list.length === 0) return null;
  return (
    <ul class={props.refused ? 'plain field-error' : 'plain hint'} aria-label={props.label}>
      {props.list.map((f, j) => (
        <li key={j}><code>{f.code}</code> {f.message}{f.at && f.at !== props.id ? ` (${f.at})` : ''}</li>
      ))}
    </ul>
  );
}

// The policy id of a Cedar import is a policy id (the same rule as a new policy).
const policyIdPattern = /^[a-z][a-z0-9]*(-[a-z0-9]+)*$/;
const policyIdHint = 'Lower-case letters, digits and single hyphens, starting with a letter, at most 63 characters.';
const validPolicyId = (id: string) => id.length <= 63 && policyIdPattern.test(id);

// ImportPolicies reads an export file (or a policy document, or an array of
// them), or a DMN decision table file, a Cedar policy set or a Rego module, shows what an
// import would do, and then imports it. An import creates drafts and
// publishes nothing.
export function ImportPolicies(props: { go: (to: string) => void; imported: () => void }) {
  const [text, setText] = useState('');
  const [fileName, setFileName] = useState('');
  const [choice, setChoice] = useState<'auto' | Language>('auto');
  const [onExisting, setOnExisting] = useState<OnExisting>('fail');
  const [includeProfiles, setIncludeProfiles] = useState(false);
  const [namespace, setNamespace] = useState('');
  const [namespaces, setNamespaces] = useState<Namespace[]>([]);
  const [policyId, setPolicyId] = useState('');
  const [mappingText, setMappingText] = useState('');
  const [report, setReport] = useState<ImportReport | null>(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState('');
  const language: Language = choice === 'auto' ? languageOf(fileName, text) : choice;
  const dmn = language === 'dmn';
  const cedar = language === 'cedar';
  const rego = language === 'rego';
  useEffect(() => {
    api.listNamespaces().then(list => setNamespaces(list.filter(n => canIn('write', n.id)))).catch(() => setNamespaces([]));
  }, []);
  const reset = () => { setReport(null); setError(''); };
  const body = (): unknown | undefined => {
    try { return JSON.parse(text); } catch {
      setError('This is not JSON. Choose an export file, or paste its content.');
      return undefined;
    }
  };
  // The mapping of a Cedar import: a JSON object, or nothing for the default.
  const mappingOf = (): Record<string, unknown> | undefined => {
    if (!mappingText.trim()) return {};
    try {
      const m = JSON.parse(mappingText);
      if (m && typeof m === 'object' && !Array.isArray(m)) return m as Record<string, unknown>;
    } catch { /* reported below */ }
    setError('The mapping is not a JSON object. Leave it empty for the default mapping.');
    return undefined;
  };
  const choose = async (e: Event) => {
    const file = (e.target as HTMLInputElement).files?.[0];
    reset();
    setFileName(file?.name ?? '');
    if (!file) { setText(''); return; }
    try { setText(await readTextFile(file)); } catch (err) { setError(message(err)); }
  };
  const run = async (dryRun: boolean) => {
    reset();
    let parsed: unknown = undefined;
    let mapping: Record<string, unknown> = {};
    if (cedar) {
      const m = mappingOf();
      if (m === undefined) return;
      mapping = { ...m, policyId };
    } else if (!dmn && !rego) {
      parsed = body();
      if (parsed === undefined) return;
    }
    setBusy(dryRun ? 'check' : 'import');
    try {
      const r = cedar
        ? await api.importCedar(text, mapping, { namespace, onExisting, dryRun })
        : dmn
          ? await api.importDMN(text, { namespace, onExisting, dryRun })
          : rego
            ? await api.importRego(text, { namespace, onExisting, dryRun })
            : await api.importPolicies(parsed, onExisting, dryRun, includeProfiles);
      setReport(r);
      if (r.applied) props.imported();
    } catch (err) {
      setError(err instanceof ApiError && err.code === 'REQUEST_TOO_LARGE' ? 'The file is larger than this Studio takes in one request. Import it in parts.' : message(err));
    } finally { setBusy(''); }
  };
  // A refused decision does not stop the import: the others can still be imported.
  const failed = !!report && (report.policies.some(p => p.action === 'conflict' || p.action === 'invalid') || report.outcomeTypes.some(t => t.action === 'forbidden' || t.action === 'invalid') || (report.profiles ?? []).some(t => t.action === 'forbidden' || t.action === 'invalid'));
  const ready = !!report && report.dryRun && !failed;
  const needsId = cedar && !validPolicyId(policyId);
  const drafts = report ? report.policies.filter(p => p.action === 'created' || p.action === 'replaced').length : 0;
  const refused = report ? report.policies.filter(p => p.action === 'refused').length : 0;
  const words = unitWords[report?.source?.language ?? 'dmn'] ?? unitWords.dmn;
  return (
    <main class="content">
      <h1>Import policies</h1>
      <p class="section-note">Brings policies, with their saved test cases and the shared outcome types they name, from an export file of this or another Studio, or makes drafts from a DMN decision table file or a Cedar policy set. Every policy becomes a draft that is validated as usual; nothing is published, and publishing, review and the namespace rules apply to the drafts afterwards.</p>
      <section class="card">
        <h2>1. The file</h2>
        <div class="field">
          <label for="import-file">Export file</label>
          <input id="import-file" type="file" accept=".json,application/json,.dmn,.xml,application/xml,text/xml,.cedar,.rego,text/plain" onChange={choose} />
          <p class="hint">An export file (dastur.export/v1), a single policy document, a JSON array of policy documents, a DMN decision table file (.dmn or .xml), a Cedar policy set (.cedar), or a Rego module (.rego).</p>
        </div>
        <div class="field wide">
          <label for="import-text">Or paste the JSON, the DMN, the Cedar or the Rego text</label>
          <textarea id="import-text" class="code" rows={8} value={text} spellcheck={false} onInput={e => { setText((e.target as HTMLTextAreaElement).value); setFileName(''); reset(); }} />
        </div>
        <SelectField label="Language of the file" value={choice} onChange={v => { setChoice(v as 'auto' | Language); reset(); }}
          hint="Detected from the name and the text. Change it if the detection is wrong."
          options={[{ value: 'auto', label: `Detected: ${languageName[languageOf(fileName, text)]}` }, { value: 'json', label: 'JSON' }, { value: 'dmn', label: 'DMN' }, { value: 'cedar', label: 'Cedar' }, { value: 'rego', label: 'Rego' }]} />
        {rego && <p class="notice">Rego modules, subset rego/1. Each rule becomes a draft, named by its package and rule. A rule outside the subset is refused and not imported. The subset is described in spec/import-rego.md.</p>}
        {dmn && <p class="notice">DMN decision tables, subset dmn/1. Each decision becomes a draft. A decision that uses something outside the subset is refused and not imported. The subset is described in spec/import-dmn.md.</p>}
        {cedar && (
          <>
            <p class="notice">Cedar policies, subset cedar/1. The policy set becomes one draft, with the policy id you give. A policy set outside the subset is refused and not imported. The subset is described in spec/import-cedar.md.</p>
            <TextField label="Policy id" value={policyId} onChange={v => { setPolicyId(v); reset(); }} hint={policyIdHint} placeholder="docs-access" code />
            {policyId && !validPolicyId(policyId) && <p class="field-error" role="alert">The policy id is not valid. {policyIdHint}</p>}
            <TextField label="Mapping (JSON, optional)" value={mappingText} onChange={v => { setMappingText(v); reset(); }} multiline code
              hint="The paths of the request in the decision input, for advanced use. Leave it empty for the AuthZEN default (spec/import-cedar.md, Mapping)." />
          </>
        )}
        {language !== 'json' && namespaces.length > 0 && (
          <SelectField label="Namespace of the drafts" value={namespace} onChange={v => { setNamespace(v); reset(); }} hint="The file names no namespace. The drafts get this one, which you may write in."
            options={[{ value: '', label: 'No namespace' }, ...namespaces.map(n => ({ value: n.id, label: n.id }))]} />
        )}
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
      {language === 'json' && (
        <section class="card">
          <h2>3. Custom profiles</h2>
          <label class="choice">
            <input type="checkbox" checked={includeProfiles} onChange={e => { setIncludeProfiles((e.target as HTMLInputElement).checked); reset(); }} />
            <span> Include profiles</span> <span class="hint">Creates or replaces the custom profiles of the file, which needs the permission to configure. Namespaces and environments in the file are never imported; the report warns when they differ from this Studio's.</span>
          </label>
        </section>
      )}
      <div class="row">
        <button type="button" onClick={() => run(true)} disabled={!text.trim() || !!busy || needsId}>{busy === 'check' ? 'Checking…' : 'Check the import'}</button>
        <button type="button" class="primary" onClick={() => run(false)} disabled={!ready || !!busy}
          title={ready ? '' : 'Check the import first: it shows what would happen, and nothing is stored by the check'}>{busy === 'import' ? 'Importing…' : 'Import'}</button>
        <button type="button" class="quiet" onClick={() => props.go('/')}>Close</button>
      </div>
      <div aria-live="polite">
        {error && <p class="field-error" role="alert">{error}</p>}
        {report && (
          <section class="card" aria-label="Import report">
            <h2>{report.applied ? 'Imported' : report.dryRun ? (failed ? 'The import would not go through' : 'This is what the import would do') : 'Nothing was imported'}</h2>
            {report.source && (
              <p class="notice" role="status">{drafts} {drafts === 1 ? 'draft' : 'drafts'} {report.applied || !report.dryRun ? 'made' : 'to be made'}, {refused} {refused === 1 ? words.one : words.many} refused. {languageName[report.source.language as Language] ?? report.source.language} {words.kind}, subset {report.source.subset}. The drafts are in shadow mode: each is evaluated beside its source and enforces nothing. Nothing is published.</p>
            )}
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
                {p.message && (p.action === 'conflict' || p.action === 'skipped' || p.action === 'refused') && <span class="hint"> · {p.message}</span>}
                {p.issues && p.issues.length > 0 && p.action !== 'conflict' && <IssueList issues={p.issues} />}
                <FindingList label={`Warnings of ${p.id}`} list={p.warnings ?? []} id={p.id} />
                <FindingList label={`Refusals of ${p.id}`} list={p.refusals ?? []} id={p.id} refused />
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

// ImportOriginCard shows where a policy came from when another language made
// its draft, with the warnings of that import (FEAT-018.6). It sits next to the
// reviews and the diff, and it never blocks a publish. Without an import from
// another language it shows nothing.
export function ImportOriginCard(props: { id: string; draftRevision?: number; refresh: number }) {
  const { id, draftRevision, refresh } = props;
  const [origin, setOrigin] = useState<ImportOrigin | null>(null);
  const [error, setError] = useState('');
  useEffect(() => {
    let live = true;
    setError('');
    api.getPolicyImport(id)
      .then(o => { if (live) setOrigin(o ?? null); })
      .catch(e => { if (live) { setOrigin(null); setError(message(e)); } });
    return () => { live = false; };
  }, [id, refresh]);
  if (error) return <p class="field-error" role="alert">{error}</p>;
  if (!origin) return null;
  const edited = draftRevision !== undefined && draftRevision !== origin.revision;
  return (
    <section class="card" aria-label="Where the policy came from">
      <h3>Imported from {languageName[origin.language as Language] ?? origin.language} (subset {origin.subset}) on {when(origin.time)} by {origin.actor}</h3>
      <p class="hint">{origin.decision ? (origin.language === 'rego' ? `The rule ${origin.decision} of the module` : `The decision ${origin.decision} of the file`) : 'The policy set of the file'} became this draft. It is in shadow mode: it is evaluated beside its source and enforces nothing.</p>
      {edited
        ? <p class="notice" role="status">The draft was edited after the import: the import made revision {origin.revision}, the draft is at revision {draftRevision}.</p>
        : <p class="hint">The draft may have changed since the import.</p>}
      {origin.warnings.length > 0 && (
        <>
          <h4>Warnings of the import</h4>
          <FindingList label="Warnings of the import" list={origin.warnings} id={id} />
        </>
      )}
      <p class="hint">The warnings do not block a publish: the saved tests, the validation and the review still gate it.</p>
    </section>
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
