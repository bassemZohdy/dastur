import { useEffect, useRef, useState } from 'preact/hooks';
import { SelectField, TextField } from './fields';
import { ApiError, api, canEverywhere } from './api';
import type { Environment, Issue, ModelDeclaration, ModelHealth, ModelQuestion, ModelState, ModelWarning } from './api';

// The Models page (FEAT-022.6, 022.7): read, and with the permissions edit,
// approve and check. Everything that comes from the
// API is a text child: a name or a note holding markup is shown as typed.

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

// A caller who may not read models is told why, not shown a raw error.
const refused = (e: unknown) => e instanceof ApiError && (e.status === 403 || e.status === 401);

const stateInfo: Record<ModelState, { label: string; chip: string; means: string }> = {
  healthy: { label: 'Healthy', chip: 'chip good', means: 'every node that reports it can reach it' },
  degraded: { label: 'Degraded', chip: 'chip draft', means: 'some calls fail or are slow' },
  unreachable: { label: 'Unreachable', chip: 'chip invalid', means: 'a node cannot reach it' },
  unbound: { label: 'Not bound', chip: 'chip invalid', means: 'a node has no binding for it in its evaluators file' },
  unknown: { label: 'Unknown', chip: 'chip muted', means: 'no recent report; this never blocks anything' },
  drifted: { label: 'Drifted', chip: 'chip invalid', means: 'a node sees a model other than the pinned one' },
};

const order: ModelState[] = ['unbound', 'drifted', 'unreachable', 'degraded', 'unknown', 'healthy'];

function Nodes(props: { nodes: Record<string, number> }) {
  const parts = order.filter(s => props.nodes[s]).map(s => `${props.nodes[s]} ${s}`);
  return <span class="sub">{parts.join(', ')}</span>;
}

function approval(m: ModelDeclaration): string {
  if (m.locality !== 'external') return 'not needed';
  return m.externalApproval ? `approved by ${m.externalApproval.approvedBy}, requested by ${m.externalApproval.requestedBy}` : 'not approved';
}

// The warnings of a publish or promotion: models the policy uses that are
// not known to be healthy where it goes. The change went through.
export function ModelWarnings(props: { list: ModelWarning[] }) {
  if (props.list.length === 0) return null;
  return (
    <div class="notice" role="status" data-testid="model-warnings">
      <p>The change went through, but {props.list.length === 1 ? 'a model it uses is' : 'models it uses are'} not known to be healthy there.</p>
      <ul>
        {props.list.map(w => (
          <li key={w.model}>
            <strong>{w.model}</strong>: {stateInfo[w.state as ModelState]?.label ?? w.state}{nodesText(w.nodes) ? ` (${nodesText(w.nodes)})` : ''}
          </li>
        ))}
      </ul>
    </div>
  );
}

function nodesText(nodes?: Record<string, number>): string {
  return nodes ? order.filter(s => nodes[s]).map(s => `${nodes[s]} ${s}`).join(', ') : '';
}

function Explain(props: { error: unknown }) {
  if (refused(props.error)) {
    return (
      <section class="card" role="status">
        <p>Your account may not read models.</p>
        <p class="section-note">Models are read with the read permission. Ask whoever manages access for a role that has it, then sign out and in again.</p>
      </section>
    );
  }
  return <p class="field-error" role="alert">{message(props.error)}</p>;
}

export function Models(props: { path: string; go: (to: string) => void }) {
  const name = /^\/models\/([a-z0-9-]+)$/.exec(props.path)?.[1];
  return name ? <ModelDetail name={name} go={props.go} /> : <ModelList go={props.go} />;
}

function ModelList(props: { go: (to: string) => void }) {
  const [models, setModels] = useState<ModelDeclaration[] | null>(null);
  const [health, setHealth] = useState<ModelHealth[]>([]);
  const [environments, setEnvironments] = useState<string[]>([]);
  const [error, setError] = useState<unknown>(null);
  const [creating, setCreating] = useState(false);
  useEffect(() => {
    let live = true;
    const load = async () => {
      try {
        const [m, envs] = await Promise.all([api.listModels(), api.listEnvironments().catch((): Environment[] => [])]);
        const h = (await Promise.all(envs.map(e => api.listEnvironmentModels(e.name).catch((): ModelHealth[] => [])))).flat();
        if (live) { setModels(m); setEnvironments(envs.map(e => e.name)); setHealth(h); setError(null); }
      } catch (e) { if (live) setError(e); }
    };
    load();
    const t = setInterval(load, 5000);
    return () => { live = false; clearInterval(t); };
  }, []);
  // The environments that report at least one model, plus every configured one.
  const envs = [...new Set([...environments, ...health.map(h => h.environment)])];
  const cell = (model: string, env: string) => health.find(h => h.name === model && h.environment === env);
  return (
    <main class="content wide">
      <h1>Models</h1>
      {canEverywhere('write') && !creating && <p><button type="button" onClick={() => setCreating(true)}>New model</button></p>}
      {creating && <ModelForm onSaved={m => { setCreating(false); props.go(`/models/${m.name}`); }} onCancel={() => setCreating(false)} />}
      <p class="section-note">The models this Studio knows by name, at their latest version. A declaration says what a model is; where it is and how to call it is in the evaluators file of each node. Health is what the nodes report on their bundle poll. It is observed only and never changes a decision.</p>
      {error !== null && <Explain error={error} />}
      {!models && error === null && <p role="status">Loading…</p>}
      {models && models.length === 0 && (
        <section class="card">
          <p>No model is declared yet.</p>
          <p class="section-note">A policy can still name an evaluator that has no declaration. A declaration is stored with <code>PUT /v1/models/&lt;name&gt;</code>; it travels in the bundle of the policies that use it.</p>
        </section>
      )}
      {models && models.length > 0 && (
        <section class="card">
          <div class="scroll-x">
            <table class="fleet" data-testid="models">
              <thead><tr>
                <th scope="col">Model</th><th scope="col">Kind</th><th scope="col">Locality</th><th scope="col">Pinned model</th><th scope="col">Version</th><th scope="col">Approval</th>
                {envs.map(e => <th scope="col" key={e}>State in {e}</th>)}
              </tr></thead>
              <tbody>
                {models.map(m => (
                  <tr key={m.name}>
                    <th scope="row">
                      <a href={`/models/${m.name}`} onClick={e => { e.preventDefault(); props.go(`/models/${m.name}`); }}>{m.name}</a>
                      {m.disabled && <span class="sub">disabled</span>}
                    </th>
                    <td>{m.kind}</td>
                    <td>{m.locality}</td>
                    <td><code>{m.pinnedModel}</code></td>
                    <td>{m.version}</td>
                    <td>{approval(m)}</td>
                    {envs.map(e => {
                      const h = cell(m.name, e);
                      return (
                        <td key={e}>
                          {h ? <><span class={stateInfo[h.state]?.chip ?? 'chip'} title={`${stateInfo[h.state]?.means ?? ''}`}>{stateInfo[h.state]?.label ?? h.state}</span><Nodes nodes={h.nodes} /></> : <span class="sub">no node reports it</span>}
                        </td>
                      );
                    })}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {envs.length === 0 && <p class="section-note">No environment is configured, so no state is shown.</p>}
        </section>
      )}
    </main>
  );
}


// ---- the form -----------------------------------------------------------

interface QDraft { id: string; type: ModelQuestion['type']; instructions: string; options: string; levels: string }
interface FormState {
  name: string; kind: string; locality: string; pinned: string; notes: string; disabled: boolean;
  timeout: string; failures: string; cooldown: string; onUnavailable: string; questions: QDraft[];
}

const lines = (t: string) => t.split('\n').map(x => x.trim()).filter(x => x !== '');

function toState(m?: ModelDeclaration): FormState {
  return {
    name: m?.name ?? '', kind: m?.kind ?? 'system-one', locality: m?.locality ?? 'internal', pinned: m?.pinnedModel ?? '',
    notes: m?.notes ?? '', disabled: !!m?.disabled,
    timeout: m?.defaults?.timeout ?? '', failures: m?.defaults?.breaker ? String(m.defaults.breaker.failures) : '', cooldown: m?.defaults?.breaker?.cooldown ?? '',
    onUnavailable: typeof m?.defaults?.onUnavailable === 'string' ? m.defaults.onUnavailable : '',
    questions: (m?.questions ?? []).map(q => ({ id: q.id, type: q.type, instructions: q.instructions ?? '', options: (q.options ?? []).join('\n'), levels: (q.levels ?? []).join('\n') })),
  };
}

// What is sent: never the version or the approval, Studio owns both.
function toBody(f: FormState): Record<string, unknown> {
  const body: Record<string, unknown> = { kind: f.kind, locality: f.locality, pinnedModel: f.pinned.trim() };
  body.questions = f.questions.map(q => {
    const o: Record<string, unknown> = { id: q.id.trim(), type: q.type };
    if (q.instructions.trim()) o.instructions = q.instructions;
    if (q.type === 'choice') o.options = lines(q.options);
    if (q.type === 'scale') o.levels = lines(q.levels);
    return o;
  });
  if (f.questions.length === 0) delete body.questions;
  const defaults: Record<string, unknown> = {};
  if (f.timeout.trim()) defaults.timeout = f.timeout.trim();
  if (f.failures.trim() || f.cooldown.trim()) {
    const breaker: Record<string, unknown> = { failures: f.failures.trim() === '' ? 0 : Number(f.failures) };
    if (f.cooldown.trim()) breaker.cooldown = f.cooldown.trim();
    defaults.breaker = breaker;
  }
  if (f.onUnavailable) defaults.onUnavailable = f.onUnavailable;
  if (Object.keys(defaults).length > 0) body.defaults = defaults;
  if (f.disabled) body.disabled = true;
  if (f.notes.trim()) body.notes = f.notes;
  return body;
}

// A path of the API ("/questions/0/id" or "questions[0].id") as segments
// joined by a slash; the index of an options or levels item is dropped.
const norm = (p: string) => p.split(/[/.[\]]+/).filter(Boolean).join('/').replace(/\/(options|levels)\/\d+$/, '/$1');
const owned = (p: string) => ['name', 'kind', 'locality', 'pinnedModel', 'notes', 'disabled', 'questions', 'defaults/timeout', 'defaults/breaker/failures', 'defaults/breaker/cooldown', 'defaults/onUnavailable'].includes(p) || /^questions\/\d+(\/(id|type|instructions|options|levels))?$/.test(p);

function ModelForm(props: { initial?: ModelDeclaration; onSaved: (m: ModelDeclaration) => void; onCancel: () => void }) {
  const editing = !!props.initial;
  const [f, setF] = useState<FormState>(() => toState(props.initial));
  const [issues, setIssues] = useState<Issue[]>([]);
  const [general, setGeneral] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (change: Partial<FormState>) => setF(old => ({ ...old, ...change }));
  const setQ = (i: number, change: Partial<QDraft>) => setF(old => ({ ...old, questions: old.questions.map((q, j) => (j === i ? { ...q, ...change } : q)) }));
  const at = (path: string) => issues.filter(i => norm(i.path) === path);
  const err = (path: string) => at(path).map((i, k) => <p key={k} class="field-error" role="alert" data-path={path}>{i.message}</p>);
  const elsewhere = issues.filter(i => !owned(norm(i.path)));
  const save = async () => {
    setBusy(true); setGeneral(''); setIssues([]);
    try {
      props.onSaved(await api.putModel(f.name.trim(), toBody(f)));
    } catch (e) {
      if (e instanceof ApiError && e.details?.issues && e.details.issues.length > 0) { setIssues(e.details.issues); setGeneral('Not saved: the declaration has problems. Nothing changed.'); }
      else setGeneral(`Not saved: ${message(e)}`);
    } finally { setBusy(false); }
  };
  return (
    <form class="card" aria-label={editing ? `Edit ${props.initial?.name}` : 'New model'} onSubmit={e => { e.preventDefault(); void save(); }}>
      <h2>{editing ? 'Edit the declaration' : 'New model'}</h2>
      <p class="section-note">Saving stores a new version{editing ? ` (after version ${props.initial?.version})` : ''}. Studio checks the declaration against the policies that use it before it stores anything. It holds no address and no credential: those are in the evaluators file of each node.{f.locality === 'external' ? ' A changed external model has to be approved again.' : ''}</p>
      {general && <p class="field-error" role="alert">{general}</p>}
      {elsewhere.length > 0 && <ul class="field-error" role="alert">{elsewhere.map((i, k) => <li key={k}>{i.path ? `${i.path}: ` : ''}{i.message}</li>)}</ul>}
      <TextField label="Name" value={f.name} readOnly={editing} onChange={v => set({ name: v })} hint="The evaluator name a leaf uses: lower-case letters, digits and single hyphens." />
      {err('name')}
      <SelectField label="Kind" value={f.kind} options={[{ value: 'system-one', label: 'system-one (typed questions, for example Jev)' }, { value: 'llm', label: 'llm (used by an agent leaf)' }]} onChange={v => set({ kind: v })} />
      {err('kind')}
      <SelectField label="Locality" value={f.locality} options={[{ value: 'internal', label: 'internal' }, { value: 'external', label: 'external: the input leaves your network' }]} onChange={v => set({ locality: v })} />
      {err('locality')}
      <TextField label="Pinned model" value={f.pinned} onChange={v => set({ pinned: v })} code hint="A versioned id such as jev-1.14.0, never an alias such as jev-latest." />
      {err('pinnedModel')}
      <h3>Questions</h3>
      {err('questions')}
      {f.questions.map((q, i) => (
        <fieldset key={i} class="card">
          <legend>Question {i + 1}</legend>
          <TextField label="Question id" value={q.id} onChange={v => setQ(i, { id: v })} code />
          {err(`questions/${i}/id`)}
          <SelectField label="Question type" value={q.type} options={[{ value: 'yes-no', label: 'yes-no' }, { value: 'choice', label: 'choice' }, { value: 'scale', label: 'scale' }]} onChange={v => setQ(i, { type: v as ModelQuestion['type'] })} />
          {err(`questions/${i}/type`)}
          <TextField label="Instructions" value={q.instructions} multiline onChange={v => setQ(i, { instructions: v })} hint="What the question asks, in the words the model is given." />
          {err(`questions/${i}/instructions`)}
          {q.type === 'choice' && <><TextField label="Options" value={q.options} multiline onChange={v => setQ(i, { options: v })} hint="One option on each line, at least two." />{err(`questions/${i}/options`)}</>}
          {q.type === 'scale' && <><TextField label="Levels" value={q.levels} multiline onChange={v => setQ(i, { levels: v })} hint="One level on each line, in order, at least two." />{err(`questions/${i}/levels`)}</>}
          {err(`questions/${i}`)}
          <button type="button" class="quiet danger" onClick={() => setF(old => ({ ...old, questions: old.questions.filter((_, j) => j !== i) }))}>Remove question {i + 1}</button>
        </fieldset>
      ))}
      <p><button type="button" onClick={() => setF(old => ({ ...old, questions: [...old.questions, { id: '', type: 'yes-no', instructions: '', options: '', levels: '' }] }))}>Add a question</button></p>
      <h3>Defaults</h3>
      <p class="section-note">Copied into a leaf when it is added. A leaf keeps its own values.</p>
      <TextField label="Default timeout" value={f.timeout} onChange={v => set({ timeout: v })} placeholder="800ms" />
      {err('defaults/timeout')}
      <TextField label="Breaker failures" value={f.failures} onChange={v => set({ failures: v })} placeholder="5" />
      {err('defaults/breaker/failures')}
      <TextField label="Breaker cooldown" value={f.cooldown} onChange={v => set({ cooldown: v })} placeholder="30s" />
      {err('defaults/breaker/cooldown')}
      <SelectField label="When unavailable" value={f.onUnavailable} options={[{ value: '', label: 'not set (the leaf decides)' }, ...['indeterminate', 'skip', 'fixed', 'fallback'].map(v => ({ value: v, label: v }))]} onChange={v => set({ onUnavailable: v })} />
      {err('defaults/onUnavailable')}
      <p><label><input type="checkbox" checked={f.disabled} onChange={e => set({ disabled: (e.target as HTMLInputElement).checked })} /> Disabled: the model is never asked and its leaves are unavailable</label></p>
      {err('disabled')}
      <TextField label="Notes" value={f.notes} multiline onChange={v => set({ notes: v })} hint="For people who read the declaration, for example the data-handling terms of the provider." />
      {err('notes')}
      <div class="row">
        <button type="submit" class="primary" disabled={busy}>{busy ? 'Saving…' : 'Save as a new version'}</button>
        <button type="button" class="quiet" onClick={props.onCancel} disabled={busy}>Cancel</button>
      </div>
    </form>
  );
}

function ModelDetail(props: { name: string; go: (to: string) => void }) {
  const [model, setModel] = useState<ModelDeclaration | null>(null);
  const [health, setHealth] = useState<ModelHealth[] | null>(null);
  const [environments, setEnvironments] = useState<string[]>([]);
  const [error, setError] = useState<unknown>(null);
  const [editing, setEditing] = useState(false);
  const [approving, setApproving] = useState(false);
  const [approveNote, setApproveNote] = useState<{ ok: boolean; text: string } | null>(null);
  // A check asked for in an environment, until a node echoes it or a minute passes.
  const [checks, setChecks] = useState<Record<string, { startedAt: number; status: 'waiting' | 'timeout' | 'limited' | 'error'; text: string }>>({});
  const checksRef = useRef(checks);
  checksRef.current = checks;
  const waiting = Object.values(checks).some(c => c.status === 'waiting');
  const live = useRef(true);
  useEffect(() => () => { live.current = false; }, []);
  const load = async () => {
    try {
      const m = await api.getModel(props.name);
      const h = await api.getModelHealth(props.name);
      if (live.current) { setModel(m); setHealth(h); setError(null); }
      return h;
    } catch (e) { if (live.current) setError(e); return null; }
  };
  useEffect(() => {
    load();
    api.listEnvironments().then(l => { if (live.current) setEnvironments(l.map(e => e.name)); }).catch(() => { /* the health lists the rest */ });
    const t = setInterval(load, 5000);
    return () => clearInterval(t);
  }, [props.name]);
  // While a check waits, read the health every two seconds.
  useEffect(() => {
    if (!waiting) return undefined;
    const t = setInterval(async () => {
      const h = await load();
      if (!h || !live.current) return;
      setChecks(old => {
        const next = { ...old };
        for (const [env, c] of Object.entries(old)) {
          if (c.status !== 'waiting') continue;
          if (h.find(x => x.environment === env)?.checked) delete next[env];
          else if (Date.now() - c.startedAt >= 60000) next[env] = { ...c, status: 'timeout', text: 'No node answered within 60 seconds. They answer at their next poll; the state shown is the last report.' };
        }
        return next;
      });
    }, 2000);
    return () => clearInterval(t);
  }, [waiting, props.name]);
  const check = async (env: string) => {
    setChecks(old => ({ ...old, [env]: { startedAt: Date.now(), status: 'waiting', text: 'asked, waiting for the nodes' } }));
    try {
      await api.checkModels(env);
    } catch (e) {
      const limited = e instanceof ApiError && e.status === 429;
      setChecks(old => ({ ...old, [env]: { startedAt: Date.now(), status: limited ? 'limited' : 'error', text: limited ? 'Wait a few seconds, then ask again.' : message(e) } }));
    }
  };
  const approve = async (m: ModelDeclaration) => {
    setApproving(true); setApproveNote(null);
    try {
      const done = await api.approveModel(m.name, m.version);
      setModel(done); setApproveNote({ ok: true, text: `Approved version ${done.version}.` });
    } catch (e) {
      let text = message(e);
      if (e instanceof ApiError && e.code === 'SELF_APPROVAL') text = 'You stored this version, so you cannot approve it. Another person with the review permission has to.';
      else if (e instanceof ApiError && e.code === 'CONFLICT') { text = `The model changed after you opened this page, so nothing was approved. Read the new version, then approve it if it is right. (${message(e)})`; await load(); }
      else if (e instanceof ApiError && e.code === 'NOT_EXTERNAL') text = 'This model is not external, so it needs no approval.';
      setApproveNote({ ok: false, text });
    } finally { setApproving(false); }
  };
  const back = <p><a href="/models" onClick={e => { e.preventDefault(); props.go('/models'); }}>All models</a></p>;
  if (error !== null && !model) {
    const missing = error instanceof ApiError && error.status === 404;
    return <main class="content wide">{back}<h1>{props.name}</h1>{missing ? <p role="status">There is no model with this name.</p> : <Explain error={error} />}</main>;
  }
  if (!model) return <main class="content wide">{back}<p role="status">Loading…</p></main>;
  const d = model.defaults;
  const canWrite = canEverywhere('write');
  const canApprove = canEverywhere('review') && model.locality === 'external' && !model.externalApproval;
  const rows = [...new Set([...environments, ...(health ?? []).map(h => h.environment)])];
  return (
    <main class="content wide">
      {back}
      <h1>{model.name}</h1>
      {error !== null && <Explain error={error} />}
      {canWrite && !editing && <p><button type="button" onClick={() => setEditing(true)}>Edit</button></p>}
      {editing && <ModelForm initial={model} onSaved={m => { setEditing(false); setModel(m); load(); }} onCancel={() => setEditing(false)} />}
      <section class="card">
        <h2>Declaration</h2>
        <p class="section-note">This is the latest version. Studio keeps the earlier versions but does not list them through its API yet, so only the number of the latest is shown.</p>
        <dl data-testid="declaration">
          <dt>Version</dt><dd>{model.version}</dd>
          <dt>Kind</dt><dd>{model.kind}</dd>
          <dt>Locality</dt><dd>{model.locality}</dd>
          <dt>Pinned model</dt><dd><code>{model.pinnedModel}</code></dd>
          <dt>Approval</dt><dd data-testid="approval">{approval(model)}</dd>
          <dt>Disabled</dt><dd>{model.disabled ? 'yes, its leaves are unavailable' : 'no'}</dd>
          {model.notes && <><dt>Notes</dt><dd data-testid="notes">{model.notes}</dd></>}
        </dl>
        {canApprove && (
          <p>
            <button type="button" class="primary" disabled={approving} onClick={() => approve(model)}>{approving ? 'Approving…' : `Approve version ${model.version}`}</button>
            <span class="sub"> Records that you reviewed this version. Another person than the one who stored it has to approve.</span>
          </p>
        )}
        {approveNote && <p class={approveNote.ok ? 'notice' : 'field-error'} role={approveNote.ok ? 'status' : 'alert'} data-testid="approve-note">{approveNote.text}</p>}
      </section>
      <section class="card">
        <h2>Defaults</h2>
        {!d || Object.keys(d).length === 0 ? <p class="section-note">None. A leaf gets no value from this model when it is added.</p> : (
          <ul>
            {d.timeout && <li>Timeout: {d.timeout}</li>}
            {d.breaker && <li>Breaker: {d.breaker.failures} failures{d.breaker.cooldown ? `, cooldown ${d.breaker.cooldown}` : ''}</li>}
            {d.onUnavailable !== undefined && <li>When unavailable: {typeof d.onUnavailable === 'string' ? d.onUnavailable : JSON.stringify(d.onUnavailable)}</li>}
          </ul>
        )}
      </section>
      <section class="card">
        <h2>Questions</h2>
        {!model.questions || model.questions.length === 0 ? <p class="section-note">None. An llm model is not asked typed questions.</p> : (
          <table class="fleet" data-testid="questions">
            <thead><tr><th scope="col">Id</th><th scope="col">Type</th><th scope="col">Instructions</th><th scope="col">Options or levels</th></tr></thead>
            <tbody>
              {model.questions.map(q => (
                <tr key={q.id}><th scope="row">{q.id}</th><td>{q.type}</td><td>{q.instructions ?? ''}</td><td>{(q.options ?? q.levels ?? []).join(', ')}</td></tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
      <section class="card">
        <h2>State in each environment</h2>
        {!health ? <p role="status">Loading…</p> : (
          <>
            {health.length === 0 && <p class="section-note" data-testid="health-empty">No node reports this model yet. A node reports it on its next bundle poll; until then its state is unknown, which blocks nothing.</p>}
            {(health.length > 0 || (canWrite && rows.length > 0)) && (
              <table class="fleet" data-testid="health">
                <thead><tr><th scope="col">Environment</th><th scope="col">State</th><th scope="col">Nodes</th><th scope="col">Last report</th><th scope="col">Drifted instances</th>{canWrite && <th scope="col">Check</th>}</tr></thead>
                <tbody>
                  {rows.map(env => {
                    const h = health.find(x => x.environment === env);
                    const c = checks[env];
                    return (
                      <tr key={env}>
                        <th scope="row">{env}</th>
                        <td>{h ? <span class={stateInfo[h.state]?.chip ?? 'chip'} title={stateInfo[h.state]?.means}>{stateInfo[h.state]?.label ?? h.state}</span> : <span class="sub">no node reports it</span>}</td>
                        <td>{h ? <Nodes nodes={h.nodes} /> : ''}{h?.checked && <span class="sub" data-testid="checked"> checked {h.checkedAt ? new Date(h.checkedAt).toLocaleTimeString() : ''} by {h.checkedNodes ?? 0} {h.checkedNodes === 1 ? 'node' : 'nodes'}</span>}</td>
                        <td>{h ? new Date(h.reported).toLocaleString() : ''}</td>
                        <td>{h?.drifted && h.drifted.length > 0 ? h.drifted.map(i => <span class="sub drifted" key={i}><code>{i}</code> sees another model than {model.pinnedModel}</span>) : <span class="sub">none</span>}</td>
                        {canWrite && (
                          <td>
                            <button type="button" onClick={() => check(env)} disabled={c?.status === 'waiting'} aria-label={`Check now in ${env}`}>Check now</button>
                            {c && <span class={c.status === 'waiting' ? 'sub' : 'field-error'} role="status" data-testid={`check-${env}`}> {c.text}</span>}
                          </td>
                        )}
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            )}
          </>
        )}
      </section>
    </main>
  );
}
