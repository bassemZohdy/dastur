// The form view of a policy document. It edits the same JSON the raw view
// shows; nothing is kept outside the document.
import { useEffect, useId, useRef, useState } from 'preact/hooks';
import { api } from './api';
import type { Doc, Issue, ModelDeclaration, SharedOutcomeType } from './api';
import { Field, IssueList, JsonField, OutcomeField, SelectField, TextField, issuesUnder } from './fields';
import { ConditionBuilder, TableEditor, firstOutcome, newTable } from './builder';
import { parseSend, sendText } from './send';

type Update = (change: (doc: Doc) => void) => void;

const FIELD_TYPES = ['string', 'number', 'integer', 'boolean', 'array', 'object'];

function isObject(v: unknown): v is Doc {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function Section(props: { title: string; description?: string; issues?: Issue[]; children: preact.ComponentChildren }) {
  return (
    <section class="card">
      <h3>{props.title}</h3>
      {props.description && <p class="section-note">{props.description}</p>}
      {props.children}
      {props.issues && <IssueList issues={props.issues} />}
    </section>
  );
}

// What each mode means for callers, in the author's words.
export const modeHint: Record<string, string> = {
  enforce: 'Callers act on the answer of this policy.',
  shadow: 'This version is evaluated on every request and its result goes to the decision log only. Callers keep getting the answer of the last version that was not in shadow mode, or no verdict when there is none. Publish it again as Enforce to make it decide.',
  advisory: 'Callers get the full answer, marked as advisory: they are expected to show or record it, and not to block on it.',
};

function Basics({ doc, update }: { doc: Doc; update: Update }) {
  return (
    <Section title="About">
      <div class="grid">
        <TextField label="Policy id" value={doc.id ?? ''} onChange={() => {}} readOnly code hint="Callers ask for the policy by this id. It cannot change." />
        {doc.namespace && <TextField label="Namespace" value={doc.namespace} onChange={() => {}} readOnly code hint="Set when the policy was created. It decides who may change the policy and what it must satisfy to be published." />}
        <TextField label="Owner" value={doc.owner ?? ''} placeholder="team or person"
          onChange={v => update(d => { if (v) d.owner = v; else delete d.owner; })} />
        <TextField label="Description" wide value={doc.description ?? ''} onChange={v => update(d => { if (v) d.description = v; else delete d.description; })} />
        <TextField label="Applies to (scope kind)" value={doc.scope?.kind ?? ''} placeholder="agent-action" code
          hint="What the policy applies to, so callers know when to ask it."
          onChange={v => update(d => { d.scope = { ...(isObject(d.scope) ? d.scope : {}), kind: v }; })} />
        <SelectField label="Mode" value={doc.mode ?? 'enforce'} onChange={v => update(d => { d.mode = v; })}
          hint={modeHint[doc.mode ?? 'enforce']}
          options={[
            { value: 'enforce', label: 'Enforce' },
            { value: 'shadow', label: 'Shadow: evaluate and log only' },
            { value: 'advisory', label: 'Advisory: answer, not binding' },
          ]} />
        <TextField label="Keep out of the decision log" wide code multiline value={(Array.isArray(doc.log?.redact) ? doc.log.redact : []).join('\n')}
          placeholder="/input/card/number"
          hint="One path per line, starting with /input/, /output/outcome, /output/reason or /output/obligations. Use * for every element of a list. The decision and what the caller receives do not change."
          onChange={v => update(d => {
            const paths = [...new Set(v.split('\n').map(s => s.trim()).filter(Boolean))];
            if (paths.length) d.log = { ...(isObject(d.log) ? d.log : {}), redact: paths }; else delete d.log;
          })} />
      </div>
    </Section>
  );
}

function InputSchema({ doc, update, issues }: { doc: Doc; update: Update; issues: Issue[] }) {
  const [raw, setRaw] = useState(false);
  const schema: Doc = isObject(doc.inputSchema) ? doc.inputSchema : { type: 'object' };
  const props: Doc = isObject(schema.properties) ? schema.properties : {};
  const required: string[] = Array.isArray(schema.required) ? schema.required : [];
  const names = Object.keys(props);
  const edit = (change: (s: Doc) => void) => update(d => {
    if (!isObject(d.inputSchema)) d.inputSchema = { type: 'object' };
    change(d.inputSchema);
  });
  const rename = (from: string, to: string) => edit(s => {
    const next: Doc = {};
    for (const k of Object.keys(s.properties ?? {})) next[k === from ? to : k] = s.properties[k];
    s.properties = next;
    if (Array.isArray(s.required)) s.required = s.required.map((r: string) => (r === from ? to : r));
  });
  const addField = () => edit(s => {
    s.properties = isObject(s.properties) ? s.properties : {};
    let n = 1;
    while (`field${n}` in s.properties) n++;
    s.properties[`field${n}`] = { type: 'string' };
  });
  return (
    <Section title="Input" description="The facts a caller sends. An input that does not match is never evaluated: the result is INDETERMINATE and the failure setting below applies." issues={issues}>
      {raw
        ? <JsonField label="Input schema (JSON Schema)" wide value={schema} onChange={v => update(d => { if (isObject(v)) d.inputSchema = v; })} rows={12} />
        : (
          <>
            {names.length === 0
              ? <p class="empty">No fields yet. Add the fields your rules read.</p>
              : (
                <table class="fields-table">
                  <thead><tr><th scope="col">Field</th><th scope="col">Type</th><th scope="col">Required</th><th scope="col"><span class="visually-hidden">Remove</span></th></tr></thead>
                  <tbody>
                    {names.map((name, i) => (
                      <tr key={i}>
                        <td><input type="text" class="code" aria-label={`Name of field ${i + 1}`} value={name} spellcheck={false}
                          onChange={e => { const to = (e.target as HTMLInputElement).value.trim(); if (to && to !== name && !(to in props)) rename(name, to); else (e.target as HTMLInputElement).value = name; }} /></td>
                        <td>
                          <select aria-label={`Type of ${name}`} value={typeof props[name]?.type === 'string' ? props[name].type : ''}
                            onChange={e => edit(s => { s.properties[name] = { ...(isObject(s.properties[name]) ? s.properties[name] : {}), type: (e.target as HTMLSelectElement).value }; })}>
                            {typeof props[name]?.type !== 'string' && <option value="">(custom)</option>}
                            {FIELD_TYPES.map(t => <option key={t} value={t}>{t}</option>)}
                          </select>
                        </td>
                        <td><input type="checkbox" aria-label={`${name} is required`} checked={required.includes(name)}
                          onChange={e => edit(s => {
                            const set = new Set<string>(Array.isArray(s.required) ? s.required : []);
                            if ((e.target as HTMLInputElement).checked) set.add(name); else set.delete(name);
                            if (set.size) s.required = [...set]; else delete s.required;
                          })} /></td>
                        <td><button type="button" class="quiet" aria-label={`Remove field ${name}`} onClick={() => edit(s => {
                          delete s.properties[name];
                          if (Array.isArray(s.required)) { s.required = s.required.filter((r: string) => r !== name); if (!s.required.length) delete s.required; }
                        })}>Remove</button></td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            <p class="hint">Use <code>number</code> for amounts with decimals and <code>integer</code> for counts: an expression cannot mix the two.</p>
          </>
        )}
      <div class="row">
        {!raw && <button type="button" onClick={addField}>Add field</button>}
        <button type="button" class="quiet" onClick={() => setRaw(!raw)}>{raw ? 'Edit as a field list' : 'Edit as JSON Schema'}</button>
      </div>
    </Section>
  );
}

function OutcomeType({ doc, update, issues, shared }: { doc: Doc; update: Update; issues: Issue[]; shared: SharedOutcomeType[] }) {
  const t: Doc = isObject(doc.outcomeType) ? doc.outcomeType : {};
  const ref: string = typeof t.ref === 'string' ? t.ref : '';
  const names = shared.map(s => s.name);
  const useShared = (name: string) => update(d => {
    const s = shared.find(x => x.name === name);
    if (!s) { if (isObject(d.outcomeType)) delete d.outcomeType.ref; return; }
    const { name: _name, description: _description, ...definition } = s;
    d.outcomeType = { ref: name, ...definition };
  });
  const values: string[] = Array.isArray(t.values) ? t.values : [];
  const pick = (label: string, key: 'closed' | 'open', hint: string) => (
    <SelectField label={label} hint={hint} value={t[key] ?? ''}
      options={[{ value: '', label: 'Not set' }, ...values.map(v => ({ value: v, label: v }))]}
      onChange={v => update(d => { if (v) d.outcomeType[key] = v; else delete d.outcomeType[key]; })} />
  );
  return (
    <Section title="Outcome" description="What the policy answers with." issues={issues}>
      {(shared.length > 0 || ref) && (
        <div class="grid">
          <SelectField label="Defined" value={ref}
            hint="A shared type is defined once and used by several policies. A published version keeps the definition it was published with."
            options={[{ value: '', label: 'In this policy' }, ...names.map(n => ({ value: n, label: `Shared type: ${n}` })), ...(ref && !names.includes(ref) ? [{ value: ref, label: `Shared type: ${ref} (not found)` }] : [])]}
            onChange={useShared} />
        </div>
      )}
      {ref ? (
        <p class="section-note">
          {t.kind === 'value' ? <>A computed value: <code>{JSON.stringify(t.schema ?? {})}</code>.</>
            : t.kind === 'enum' ? <>One of <code>{values.join(', ')}</code>{t.closed ? <>, closed decision <code>{t.closed}</code></> : null}{t.open ? <>, open decision <code>{t.open}</code></> : null}.</>
              : 'The definition is taken from the shared type when the draft is checked.'}
          {' '}To change it, change the shared type or define the outcome in this policy.
        </p>
      ) : (
      <div class="grid">
        <SelectField label="Outcome type" value={t.kind === 'value' ? 'value' : 'enum'}
          options={[{ value: 'enum', label: 'One of a fixed set of decisions' }, { value: 'value', label: 'A computed value' }]}
          onChange={v => update(d => { d.outcomeType = v === 'value' ? { kind: 'value', schema: { type: 'number' } } : { kind: 'enum', values: ['ALLOW', 'DENY'], closed: 'DENY', open: 'ALLOW' }; })} />
        {t.kind === 'value'
          ? <JsonField label="Value schema (JSON Schema)" value={t.schema} hint='For example { "type": "number", "minimum": 0 }.' onChange={v => update(d => { if (isObject(v)) d.outcomeType.schema = v; })} />
          : (
            <>
              <TextField label="Decisions" code value={values.join(', ')} hint="Upper-case names separated by commas, for example ALLOW, DENY, MODIFY."
                onChange={v => update(d => { d.outcomeType = { ...(isObject(d.outcomeType) ? d.outcomeType : {}), kind: 'enum', values: v.split(',').map(s => s.trim()).filter(Boolean) }; })} />
              {pick('Closed decision', 'closed', 'The decision that wins under deny-overrides and that "fail closed" returns. Usually DENY.')}
              {pick('Open decision', 'open', 'The decision that "fail open" returns. Usually ALLOW.')}
            </>
          )}
      </div>
      )}
    </Section>
  );
}

function Rule(props: { rule: Doc; index: number; count: number; outcomeType: Doc | undefined; inputSchema: unknown; issues: Issue[]; prioritized?: boolean; change: (fn: (r: Doc) => void) => void; move: (by: number) => void; remove: () => void }) {
  const { rule, index, count } = props;
  const then: Doc = isObject(rule.then) ? rule.then : {};
  const computed = 'outcomeExpr' in then;
  const editThen = (fn: (t: Doc) => void) => props.change(r => { if (!isObject(r.then)) r.then = {}; fn(r.then); });
  const title = `Rule ${index + 1}${rule.id ? `: ${rule.id}` : ''}`;
  return (
    <fieldset class={props.issues.some(i => i.severity === 'error') ? 'rule has-error' : props.issues.length ? 'rule has-warning' : 'rule'}>
      <legend>{title}</legend>
      <div class="grid">
        <TextField label="Rule id" code value={rule.id ?? ''} hint="Shown in the trace of every decision." onChange={v => props.change(r => { r.id = v; })} />
        <SelectField label="Then return" value={computed ? 'expr' : 'literal'}
          options={[{ value: 'literal', label: 'A fixed outcome' }, { value: 'expr', label: 'An outcome computed from the input' }]}
          onChange={v => editThen(t => { if (v === 'expr') { delete t.outcome; t.outcomeExpr = t.outcomeExpr ?? ''; } else { delete t.outcomeExpr; } })} />
        {props.prioritized && (
          <TextField label="Priority" code value={rule.priority === undefined ? '' : String(rule.priority)} placeholder="0"
            hint="A whole number. Higher is tried first; rules with the same priority keep their order."
            onChange={v => props.change(r => { const n = Number(v); if (v.trim() !== '' && Number.isInteger(n)) r.priority = n; else delete r.priority; })} />
        )}
        <ConditionBuilder label="When (condition)" value={rule.when ?? ''} schema={props.inputSchema} onChange={v => props.change(r => { r.when = v; })} />
        {computed
          ? <TextField label="Outcome expression" wide code multiline value={then.outcomeExpr ?? ''} placeholder="input.amount * 0.001" onChange={v => editThen(t => { t.outcomeExpr = v; })} />
          : <OutcomeField label="Outcome" outcomeType={props.outcomeType} value={then.outcome} onChange={v => editThen(t => { t.outcome = v; })} />}
        <TextField label="Reason" value={then.reason ?? ''} hint="Returned with the decision. Write it for the person who is told no."
          onChange={v => editThen(t => { if (v) t.reason = v; else delete t.reason; })} />
        <JsonField label="Obligations (optional)" wide allowEmpty value={then.obligations} rows={1}
          hint='Actions the caller must take with the decision, for example [{ "type": "log" }].'
          onChange={v => editThen(t => { if (Array.isArray(v) && v.length) t.obligations = v; else delete t.obligations; })} />
      </div>
      <IssueList issues={props.issues} />
      <div class="row">
        <button type="button" class="quiet" disabled={index === 0} aria-label={`Move ${title} up`} onClick={() => props.move(-1)}>Move up</button>
        <button type="button" class="quiet" disabled={index === count - 1} aria-label={`Move ${title} down`} onClick={() => props.move(1)}>Move down</button>
        <button type="button" class="quiet danger" disabled={count === 1} aria-label={`Remove ${title}`} onClick={props.remove}>Remove rule</button>
      </div>
    </fieldset>
  );
}


// ---- declared models ---------------------------------------------------------

// The declarations Studio knows, for the evaluator leaf to pick from. Read
// once in a few seconds however many leaves are on screen; a caller who may
// not read models gets none, and every leaf then works by name as before.
let modelsRead: { at: number; models: Promise<ModelDeclaration[]> } | undefined;
function readModels(): Promise<ModelDeclaration[]> {
  if (!modelsRead || Date.now() - modelsRead.at > 3000) modelsRead = { at: Date.now(), models: api.listModels().catch((): ModelDeclaration[] => []) };
  return modelsRead.models;
}
function useModels(): ModelDeclaration[] {
  const [models, setModels] = useState<ModelDeclaration[]>([]);
  useEffect(() => { let live = true; readModels().then(m => { if (live) setModels(m); }); return () => { live = false; }; }, []);
  return models;
}

// The labels a system-one model answers (the rules of core/models.go): a
// question by its id, and for a choice or a scale question:option or
// question:level.
export function modelLabels(m: ModelDeclaration): string[] {
  const out: string[] = [];
  for (const q of m.questions ?? []) {
    if (q.type === 'choice') for (const o of q.options ?? []) out.push(`${q.id}:${o}`);
    else if (q.type === 'scale') for (const l of q.levels ?? []) out.push(`${q.id}:${l}`);
    else out.push(q.id);
  }
  return out;
}

const MODES: { value: string; label: string }[] = [
  { value: 'indeterminate', label: 'Indeterminate: the decision cannot be made (recommended)' },
  { value: 'skip', label: 'Skip: this rule does not apply' },
  { value: 'fixed', label: 'Fixed: this rule answers with a stated outcome' },
  { value: 'fallback', label: 'Fallback: ask another evaluator of the same type' },
];

// stateText is the field list of params.state as the text of its input.
function StateField(props: { value: unknown; onChange: (names: string[]) => void }) {
  const shown = Array.isArray(props.value) ? props.value.filter(x => typeof x === 'string').join(', ') : '';
  const [text, setText] = useState(shown);
  const last = useRef(shown);
  useEffect(() => { if (shown !== last.current) { last.current = shown; setText(shown); } }, [shown]);
  return (
    <TextField label="Input fields to send" code value={text} placeholder="amount, channel"
      hint="Names of the input fields the model gets as its state, separated by commas. Nothing else of the input is sent."
      onChange={v => { setText(v); const names = v.split(',').map(x => x.trim()).filter(Boolean); last.current = names.join(', '); props.onChange(names); }} />
  );
}

// SendField is the input fields an evaluator leaf is sent (FEAT-027). A leaf
// that uses a declared llm must have them; a leaf without them gets the whole
// input when its evaluator is not declared.
function SendField(props: { value: unknown; llm: boolean; onChange: (names: string[]) => void }) {
  const shown = sendText(props.value);
  const [text, setText] = useState(shown);
  const last = useRef(shown);
  useEffect(() => { if (shown !== last.current) { last.current = shown; setText(shown); } }, [shown]);
  return (
    <TextField label="Input fields sent" code value={text} placeholder="message.text, risk.score"
      hint={props.llm
        ? 'Required for a declared llm: names of the input fields the model is sent, separated by commas, for example message.text. Nothing else of the input is sent to it.'
        : 'Names of the input fields the evaluator is sent, separated by commas, for example message.text. Empty: the whole input is sent.'}
      onChange={v => { setText(v); const names = parseSend(v); last.current = names.join(', '); props.onChange(names); }} />
  );
}

// A place in the rules where an evaluator outside the policy is asked: an
// external engine, a classifier or an agent.
function Evaluator(props: { node: Doc; index: number; count: number; outcomeType: Doc | undefined; issues: Issue[]; prioritized?: boolean; change: (fn: (r: Doc) => void) => void; move: (by: number) => void; remove: () => void }) {
  const { node, index, count } = props;
  const title = `Rule ${index + 1}${node.id ? `: ${node.id}` : ''}`;
  const type: string = typeof node.type === 'string' ? node.type : '';
  const classify: Doc | undefined = isObject(node.classify) ? node.classify : undefined;
  const labels: Doc[] = classify && Array.isArray(classify.labels) ? classify.labels.filter(isObject) : [];
  const models = useModels();
  const listId = useId();
  const name = typeof node.evaluator === 'string' ? node.evaluator : '';
  const decl = models.find(m => m.name === name);
  const labelOptions = decl?.kind === 'system-one' ? modelLabels(decl) : [];
  const params: Doc | undefined = isObject(node.params) ? node.params : undefined;
  const hasState = decl?.kind === 'system-one' || (params !== undefined && 'state' in params);
  const otherParams = params ? Object.keys(params).filter(k => k !== 'state') : [];
  const extra = otherParams.length ? ['parameters'] : [];
  const breaker: Doc = isObject(node.breaker) ? node.breaker : {};
  const unavailable: Doc = isObject(node.onUnavailable) ? node.onUnavailable : {};
  const mode = typeof unavailable.mode === 'string' ? unavailable.mode : 'indeterminate';
  const setBreaker = (patch: (b: Doc) => void) => props.change(r => { const b: Doc = isObject(r.breaker) ? r.breaker : {}; patch(b); if (Object.keys(b).length) r.breaker = b; else delete r.breaker; });
  // Picking a declared model copies its defaults into the leaf. Nothing
  // links the leaf to the declaration afterwards: the document holds values.
  const pick = (modelName: string) => {
    const m = models.find(x => x.name === modelName);
    if (!m) return;
    props.change(r => {
      r.evaluator = m.name;
      r.type = m.kind === 'llm' ? 'agent' : 'classifier';
      const d = m.defaults ?? {};
      if (d.timeout) r.timeout = d.timeout;
      if (d.breaker) r.breaker = JSON.parse(JSON.stringify(d.breaker)); else delete r.breaker;
      if (d.onUnavailable !== undefined && d.onUnavailable !== null) {
        const o: Doc = typeof d.onUnavailable === 'string' ? { mode: d.onUnavailable } : JSON.parse(JSON.stringify(d.onUnavailable));
        if (o.mode === 'fixed' && o.outcome === undefined) o.outcome = props.outcomeType?.closed ?? firstOutcome({ outcomeType: props.outcomeType });
        if (o.mode === 'fallback' && o.fallback === undefined) o.fallback = '';
        r.onUnavailable = o;
      } else delete r.onUnavailable;
      if (r.type !== 'classifier') delete r.classify;
      else if (!isObject(r.classify)) {
        const first = modelLabels(m)[0] ?? '';
        r.classify = { text: '', labels: [{ label: first, atLeast: 0.8, then: { outcome: props.outcomeType?.closed ?? firstOutcome({ outcomeType: props.outcomeType }) } }] };
      }
    });
  };
  return (
    <fieldset class={props.issues.some(i => i.severity === 'error') ? 'rule has-error' : props.issues.length ? 'rule has-warning' : 'rule'}>
      <legend>{title} <span class="chip">evaluator</span></legend>
      <div class="grid">
        <TextField label="Rule id" code value={node.id ?? ''} hint="Shown in the trace of every decision." onChange={v => props.change(r => { r.id = v; })} />
        {models.length > 0 && (
          <Field label="Declared model" hint="Picking one fills the type, the time to wait, the circuit breaker and what happens when it does not answer from the declaration. The values are copied into this rule; changing them here does not change the declaration.">
            {id => (
              <select id={id} value={decl ? decl.name : ''} onChange={e => pick((e.target as HTMLSelectElement).value)}>
                <option value="">{decl || name === '' ? 'Choose a model, or type a name below' : 'None: this evaluator has no declaration'}</option>
                {models.map(m => <option key={m.name} value={m.name}>{`${m.name} (${m.kind}, version ${m.version})`}</option>)}
              </select>
            )}
          </Field>
        )}
        <TextField label="Evaluator" code value={typeof node.evaluator === 'string' ? node.evaluator : ''}
          hint="The name the runtime knows it by. A runtime that does not have it refuses the policy."
          onChange={v => props.change(r => { r.evaluator = v; })} />
        <SelectField label="Type" value={type}
          hint="An agent is never the only thing that decides: the policy must run in shadow or advisory mode."
          options={[...(['engine', 'classifier', 'agent'].includes(type) ? [] : [{ value: '', label: 'Choose' }]),
            { value: 'engine', label: 'External decision engine' },
            { value: 'classifier', label: 'Classifier' },
            { value: 'agent', label: 'Agent' }]}
          onChange={v => props.change(r => { if (v) r.type = v; else delete r.type; if (v !== 'classifier') delete r.classify; })} />
        <TextField label="Wait at most" code value={typeof node.timeout === 'string' ? node.timeout : ''} placeholder="200ms"
          hint="For example 200ms or 2s, at most 30s. No answer in that time makes this rule indeterminate."
          onChange={v => props.change(r => { r.timeout = v.trim(); })} />
        {props.prioritized && (
          <TextField label="Priority" code value={node.priority === undefined ? '' : String(node.priority)} placeholder="0"
            hint="A whole number. Higher is tried first; rules with the same priority keep their order."
            onChange={v => props.change(r => { const n = Number(v); if (v.trim() !== '' && Number.isInteger(n)) r.priority = n; else delete r.priority; })} />
        )}
      </div>
      <div class="grid">
        <TextField label="Circuit breaker: failures in a row" code value={breaker.failures === undefined ? '' : String(breaker.failures)} placeholder="5"
          hint="After this many failures the evaluator is not asked for the cooldown. Empty: the default."
          onChange={v => setBreaker(b => { const n = Number(v); if (v.trim() !== '' && Number.isInteger(n)) b.failures = n; else delete b.failures; })} />
        <TextField label="Circuit breaker: cooldown" code value={typeof breaker.cooldown === 'string' ? breaker.cooldown : ''} placeholder="10s"
          hint="For example 10s. Empty: the default."
          onChange={v => setBreaker(b => { if (v.trim()) b.cooldown = v.trim(); else delete b.cooldown; })} />
        <SelectField label="When it does not answer" value={mode} options={MODES}
          hint="It fails, times out, gives a bad answer, its circuit is open, or none is bound."
          onChange={v => props.change(r => {
            const o: Doc = { mode: v };
            if (v === 'fixed') o.outcome = props.outcomeType?.closed ?? firstOutcome({ outcomeType: props.outcomeType });
            if (v === 'fallback') o.fallback = '';
            r.onUnavailable = o;
          })} />
        {mode === 'fixed' && (
          <>
            <OutcomeField label="Outcome when it does not answer" outcomeType={props.outcomeType} value={unavailable.outcome}
              onChange={v => props.change(r => { r.onUnavailable.outcome = v; })} />
            <TextField label="Reason when it does not answer" value={typeof unavailable.reason === 'string' ? unavailable.reason : ''}
              onChange={v => props.change(r => { if (v) r.onUnavailable.reason = v; else delete r.onUnavailable.reason; })} />
          </>
        )}
        {mode === 'fallback' && (
          <TextField label="Fallback evaluator" code value={typeof unavailable.fallback === 'string' ? unavailable.fallback : ''} list={`${listId}-fallback`}
            hint={`The name of one other evaluator of the same type${type ? ` (${type})` : ''}, not this one.`}
            onChange={v => props.change(r => { r.onUnavailable.fallback = v.trim(); })} />
        )}
        {hasState && (
          <StateField value={params?.state} onChange={names => props.change(r => { r.params = { ...(isObject(r.params) ? r.params : {}), state: names }; })} />
        )}
        {!classify && (
          <SendField value={node.send} llm={decl?.kind === 'llm'} onChange={names => props.change(r => { if (names.length) r.send = names; else delete r.send; })} />
        )}
      </div>
      <datalist id={`${listId}-fallback`}>
        {models.filter(m => m.name !== name && (m.kind === 'llm' ? 'agent' : 'classifier') === type).map(m => <option key={m.name} value={m.name} />)}
      </datalist>
      <datalist id={`${listId}-labels`}>
        {labelOptions.map(l => <option key={l} value={l} />)}
      </datalist>
      {decl && labelOptions.length > 0 && <p class="section-note">Labels of {decl.name}: {labelOptions.join(', ')}</p>}
      {type === 'classifier' && (classify ? (
        <div class="classify">
          <div class="grid">
            <TextField label="Text to classify" code value={typeof classify.text === 'string' ? classify.text : ''} placeholder="prompt"
              hint="The input field that holds the text, for example prompt or message.content. Only this text is sent to the classifier."
              onChange={v => props.change(r => { r.classify.text = v.trim(); })} />
          </div>
          <p class="section-note">The classifier returns a score from 0 to 1 for each label. The first line whose score is at least its threshold decides; when none does, this rule does not apply.</p>
          {labels.map((l, i) => (
            <div class="grid label-row" key={i}>
              <TextField label={`Label ${i + 1}`} code value={typeof l.label === 'string' ? l.label : ''} placeholder="toxicity" list={`${listId}-labels`}
                onChange={v => props.change(r => { r.classify.labels[i].label = v; })} />
              <TextField label={`Score of label ${i + 1} is at least`} code value={l.atLeast === undefined ? '' : String(l.atLeast)} placeholder="0.8"
                onChange={v => props.change(r => { const n = Number(v); if (v.trim() !== '' && Number.isFinite(n)) r.classify.labels[i].atLeast = n; else delete r.classify.labels[i].atLeast; })} />
              <OutcomeField label={`Outcome of label ${i + 1}`} outcomeType={props.outcomeType} value={isObject(l.then) ? l.then.outcome : undefined}
                onChange={v => props.change(r => { const e = r.classify.labels[i]; e.then = { ...(isObject(e.then) ? e.then : {}), outcome: v }; })} />
              <TextField label={`Reason of label ${i + 1}`} value={isObject(l.then) && typeof l.then.reason === 'string' ? l.then.reason : ''}
                onChange={v => props.change(r => { const e = r.classify.labels[i]; e.then = { ...(isObject(e.then) ? e.then : {}) }; if (v) e.then.reason = v; else delete e.then.reason; })} />
              <button type="button" class="quiet danger" disabled={labels.length === 1} aria-label={`Remove label ${i + 1}`} onClick={() => props.change(r => { r.classify.labels.splice(i, 1); })}>Remove</button>
            </div>
          ))}
          <div class="row">
            <button type="button" class="quiet" onClick={() => props.change(r => { r.classify.labels.push({ label: '', atLeast: 0.8, then: { outcome: props.outcomeType?.closed ?? firstOutcome({ outcomeType: props.outcomeType }) } }); })}>Add label</button>
            <button type="button" class="quiet" onClick={() => props.change(r => { delete r.classify; })}>Let the classifier answer with an outcome itself</button>
          </div>
        </div>
      ) : (
        <div class="row">
          <button type="button" class="quiet" onClick={() => props.change(r => { r.classify = { text: '', labels: [{ label: '', atLeast: 0.8, then: { outcome: props.outcomeType?.closed ?? firstOutcome({ outcomeType: props.outcomeType }) } }] }; })}>Decide by label scores</button>
        </div>
      ))}
      {extra.length > 0 && <p class="section-note">This rule also has {extra.join(' and ')}, which are edited in the raw view.</p>}
      <IssueList issues={props.issues} />
      <div class="row">
        <button type="button" class="quiet" disabled={index === 0} aria-label={`Move ${title} up`} onClick={() => props.move(-1)}>Move up</button>
        <button type="button" class="quiet" disabled={index === count - 1} aria-label={`Move ${title} down`} onClick={() => props.move(1)}>Move down</button>
        <button type="button" class="quiet danger" disabled={count === 1} aria-label={`Remove ${title}`} onClick={props.remove}>Remove rule</button>
      </div>
    </fieldset>
  );
}

// A place in the rules where another policy is asked, with the same input.
function Reference(props: { node: Doc; index: number; count: number; policies: string[]; issues: Issue[]; prioritized?: boolean; change: (fn: (r: Doc) => void) => void; move: (by: number) => void; remove: () => void }) {
  const { node, index, count } = props;
  const title = `Rule ${index + 1}${node.id ? `: ${node.id}` : ''}`;
  const target: string = typeof node.policy === 'string' ? node.policy : '';
  return (
    <fieldset class={props.issues.some(i => i.severity === 'error') ? 'rule has-error' : props.issues.length ? 'rule has-warning' : 'rule'}>
      <legend>{title} <span class="chip">another policy</span></legend>
      <div class="grid">
        <TextField label="Rule id" code value={node.id ?? ''} hint="Shown in the trace of every decision." onChange={v => props.change(r => { r.id = v; })} />
        <SelectField label="Policy to ask" value={target}
          hint="It gets the same input and must have the same outcome type. The version that answers in the environment is used."
          options={[...(target && props.policies.includes(target) ? [] : [{ value: target, label: target ? `${target} (not found)` : 'Choose a policy' }]), ...props.policies.map(p => ({ value: p, label: p }))]}
          onChange={v => props.change(r => { r.policy = v; })} />
        <SelectField label="Take from it" value={node.use === 'answer' ? 'answer' : node.use === 'rules' ? 'rules' : ''}
          hint="With its rules only, this policy goes on to its next rule when none of them applies."
          options={[...(node.use === 'rules' || node.use === 'answer' ? [] : [{ value: '', label: 'Choose' }]),
            { value: 'rules', label: 'What its rules decide, without its default and failure setting' },
            { value: 'answer', label: 'What it would answer a caller, with its default and failure setting' }]}
          onChange={v => props.change(r => { if (v) r.use = v; else delete r.use; })} />
        {props.prioritized && (
          <TextField label="Priority" code value={node.priority === undefined ? '' : String(node.priority)} placeholder="0"
            hint="A whole number. Higher is tried first; rules with the same priority keep their order."
            onChange={v => props.change(r => { const n = Number(v); if (v.trim() !== '' && Number.isInteger(n)) r.priority = n; else delete r.priority; })} />
        )}
      </div>
      <IssueList issues={props.issues} />
      <div class="row">
        <button type="button" class="quiet" disabled={index === 0} aria-label={`Move ${title} up`} onClick={() => props.move(-1)}>Move up</button>
        <button type="button" class="quiet" disabled={index === count - 1} aria-label={`Move ${title} down`} onClick={() => props.move(1)}>Move down</button>
        <button type="button" class="quiet danger" disabled={count === 1} aria-label={`Remove ${title}`} onClick={props.remove}>Remove rule</button>
      </div>
    </fieldset>
  );
}

function Rules({ doc, update, issues, policies }: { doc: Doc; update: Update; issues: Issue[]; policies: string[] }) {
  const body: Doc = isObject(doc.body) ? doc.body : {};
  if (body.kind === 'table') {
    const toRules = () => {
      if (!confirm('Replace the decision table with a list of rules? The rows are removed from the draft.')) return;
      update(d => { d.body = { kind: 'ruleSet', combinator: 'first-match', rules: [{ id: 'rule-1', when: 'false', then: { outcome: firstOutcome(d) } }] }; });
    };
    return <TableEditor doc={doc} update={update} issues={issues} toRules={toRules} />;
  }
  const table = newTable(doc);
  const toTable = () => {
    if (!table || !confirm('Replace the rules with a decision table? The rules are removed from the draft.')) return;
    update(d => { d.body = table; });
  };
  const single = body.kind !== 'ruleSet';
  const rules: Doc[] = single ? (Object.keys(body).length ? [body] : []) : (Array.isArray(body.rules) ? body.rules : []);
  if (!single && rules.some(r => r?.kind === 'ruleSet')) {
    return <Section title="Rules" issues={issues}><p class="empty">This policy nests rule sets. Edit it in the raw view.</p></Section>;
  }
  const path = (i: number) => (single ? '/body' : `/body/rules/${i}`);
  const own = (i: number) => issuesUnder(issues, path(i)).filter(x => single ? true : x.path !== '/body');
  const changeRule = (i: number, fn: (r: Doc) => void) => update(d => {
    if (d.body?.kind === 'ruleSet') fn(d.body.rules[i]); else { if (!isObject(d.body)) d.body = { kind: 'rule' }; fn(d.body); }
  });
  const toSet = (d: Doc) => {
    if (d.body?.kind !== 'ruleSet') {
      const { kind: _kind, ...rule } = isObject(d.body) ? d.body : {};
      d.body = { kind: 'ruleSet', combinator: 'first-match', rules: Object.keys(rule).length ? [rule] : [] };
    }
  };
  const add = () => update(d => {
    toSet(d);
    let n = d.body.rules.length + 1;
    const ids = new Set(d.body.rules.map((r: Doc) => r.id));
    while (ids.has(`rule-${n}`)) n++;
    const first = d.outcomeType?.kind === 'enum' ? d.outcomeType.values?.[0] : 0;
    d.body.rules.push({ id: `rule-${n}`, when: 'false', then: { outcome: first } });
  });
  const others = policies.filter(p => p !== doc.id);
  const addReference = () => update(d => {
    toSet(d);
    let n = d.body.rules.length + 1;
    const ids = new Set(d.body.rules.map((r: Doc) => r.id));
    while (ids.has(`rule-${n}`)) n++;
    d.body.rules.push({ kind: 'policy', id: `rule-${n}`, policy: others[0] ?? '', use: 'rules' });
  });
  const addEvaluator = () => update(d => {
    if (d.body?.kind !== 'ruleSet') {
      const { kind: _kind, ...rule } = isObject(d.body) ? d.body : {};
      d.body = { kind: 'ruleSet', combinator: 'first-match', rules: Object.keys(rule).length ? [rule] : [] };
    }
    const n = d.body.rules.length + 1;
    d.body.rules.push({ kind: 'evaluator', id: `rule-${n}`, evaluator: '', type: 'engine', timeout: '200ms' });
  });
  const isEnum = doc.outcomeType?.kind === 'enum';
  const schemaType = doc.outcomeType?.kind === 'value' ? doc.outcomeType.schema?.type : undefined;
  const isNumber = schemaType === 'number' || schemaType === 'integer';
  const general = single ? [] : issues.filter(i => i.path === '/body' || i.path === '/body/combinator' || i.path === '/body/onChildIndeterminate' || i.path === '/body/rules');
  return (
    <Section title="Rules" issues={general}>
      {!single && (
        <div class="grid">
          <SelectField label="When several rules match" value={body.combinator ?? 'first-match'}
            options={[
              { value: 'first-match', label: 'First match: the first rule that applies decides' },
              { value: 'deny-overrides', label: 'Deny overrides: the closed decision wins over any other', disabled: !isEnum },
              { value: 'permit-overrides', label: 'Permit overrides: the open decision wins over any other', disabled: !isEnum || !doc.outcomeType?.open },
              { value: 'priority', label: 'Priority: the applicable rule with the highest priority decides' },
              { value: 'sum', label: 'Sum: add the outcomes of every rule that applies', disabled: !isNumber },
              { value: 'max', label: 'Max: the greatest outcome of the rules that apply', disabled: !isNumber },
            ]}
            onChange={v => update(d => {
              d.body.combinator = v;
              // priority means something only under the priority combinator, and is an error elsewhere.
              if (v !== 'priority') for (const r of d.body.rules ?? []) if (isObject(r)) delete r.priority;
            })} />
          <Field label="When a rule cannot be evaluated" hint="Skipping hides failures: a deny rule that fails will not deny.">
            {id => (
              <select id={id} value={isObject(body.onChildIndeterminate) ? 'outcome' : body.onChildIndeterminate ?? 'propagate'} onChange={e => update(d => {
                const v = (e.target as HTMLSelectElement).value;
                if (v === 'skip') d.body.onChildIndeterminate = 'skip'; else if (v !== 'outcome') delete d.body.onChildIndeterminate;
              })}>
                <option value="propagate">Stop: the whole decision is indeterminate (recommended)</option>
                <option value="skip">Skip that rule</option>
                {isObject(body.onChildIndeterminate) && <option value="outcome">Count as a stated outcome (set in the raw view)</option>}
              </select>
            )}
          </Field>
        </div>
      )}
      {rules.length === 0 && <p class="empty">No rules yet.</p>}
      {rules.map((r, i) => isObject(r) && r.kind === 'policy' ? (
        <Reference key={i} node={r} index={i} count={rules.length} policies={others} issues={own(i)} prioritized={!single && body.combinator === 'priority'}
          change={fn => changeRule(i, fn)}
          move={by => update(d => { const a = d.body.rules; const [x] = a.splice(i, 1); a.splice(i + by, 0, x); })}
          remove={() => update(d => { d.body.rules.splice(i, 1); })} />
      ) : isObject(r) && r.kind === 'evaluator' ? (
        <Evaluator key={i} node={r} index={i} count={rules.length} outcomeType={doc.outcomeType} issues={own(i)} prioritized={!single && body.combinator === 'priority'}
          change={fn => changeRule(i, fn)}
          move={by => update(d => { const a = d.body.rules; const [x] = a.splice(i, 1); a.splice(i + by, 0, x); })}
          remove={() => update(d => { d.body.rules.splice(i, 1); })} />
      ) : (
        <Rule key={i} rule={isObject(r) ? r : {}} index={i} count={rules.length} outcomeType={doc.outcomeType} inputSchema={doc.inputSchema} issues={own(i)} prioritized={!single && body.combinator === 'priority'}
          change={fn => changeRule(i, fn)}
          move={by => update(d => { const a = d.body.rules; const [x] = a.splice(i, 1); a.splice(i + by, 0, x); })}
          remove={() => update(d => { d.body.rules.splice(i, 1); })} />
      ))}
      <div class="row">
        <button type="button" onClick={add}>Add rule</button>
        <button type="button" class="quiet" disabled={others.length === 0} title={others.length ? '' : 'There is no other policy to ask'} onClick={addReference}>Ask another policy</button>
        <button type="button" class="quiet" onClick={addEvaluator}>Ask an evaluator</button>
        <button type="button" class="quiet" disabled={!table} title={table ? '' : 'Add an input field first: the columns of a table are input fields'} onClick={toTable}>Use a decision table instead</button>
      </div>
    </Section>
  );
}

function Fallbacks({ doc, update, issues }: { doc: Doc; update: Update; issues: Issue[] }) {
  const isEnum = doc.outcomeType?.kind === 'enum';
  const def = doc.default;
  const ind = doc.onIndeterminate;
  const indMode = isObject(ind) ? 'outcome' : (typeof ind === 'string' ? ind : 'error');
  const firstValue = () => (isEnum ? doc.outcomeType.values?.[0] : 0);
  return (
    <Section title="When no rule decides" description="Both answers are part of the policy, so they are always explicit." issues={issues}>
      <div class="grid">
        <SelectField label="If no rule applies" value={isObject(def) ? 'outcome' : 'none'}
          hint="The trace marks a default result, so a rule that denied can be told from a default that denied."
          options={[{ value: 'outcome', label: 'Return a default outcome' }, { value: 'none', label: 'Return NOT_APPLICABLE and let the caller decide' }]}
          onChange={v => update(d => { d.default = v === 'none' ? 'none' : { outcome: firstValue() }; })} />
        {isObject(def) && (
          <>
            <OutcomeField label="Default outcome" outcomeType={doc.outcomeType} value={def.outcome} onChange={v => update(d => { d.default.outcome = v; })} />
            <TextField label="Default reason" value={def.reason ?? ''} onChange={v => update(d => { if (v) d.default.reason = v; else delete d.default.reason; })} />
          </>
        )}
      </div>
      <div class="grid">
        <SelectField label="If the input is invalid or a rule fails" value={indMode}
          hint="A failure is never treated as an allow unless you choose that here."
          options={[
            { value: 'error', label: 'Return INDETERMINATE to the caller' },
            { value: 'escalate', label: 'Escalate: return ESCALATE so the caller hands the decision to a person' },
            { value: 'fail-closed', label: 'Fail closed: return the closed decision', disabled: !isEnum },
            { value: 'fail-open', label: 'Fail open: return the open decision', disabled: !isEnum },
            { value: 'outcome', label: 'Return a specific outcome' },
          ]}
          onChange={v => update(d => { d.onIndeterminate = v === 'outcome' ? { outcome: firstValue() } : v; })} />
        {isObject(ind) && (
          <>
            <OutcomeField label="Outcome on failure" outcomeType={doc.outcomeType} value={ind.outcome} onChange={v => update(d => { d.onIndeterminate.outcome = v; })} />
            <TextField label="Reason on failure" value={ind.reason ?? ''} onChange={v => update(d => { if (v) d.onIndeterminate.reason = v; else delete d.onIndeterminate.reason; })} />
          </>
        )}
      </div>
    </Section>
  );
}

// What each adapter answers its caller where its protocol cannot express the
// decision. Stored in the policy, so it is reviewed and signed with it; the
// platform configuration of a Verdict can still override it.
const ADAPTERS: { name: string; label: string }[] = [
  { name: 'authzen', label: 'AuthZEN' },
  { name: 'guardrail', label: 'Guardrail webhook' },
  { name: 'extAuthz', label: 'Envoy ext_authz' },
  { name: 'admission', label: 'Kubernetes admission' },
  { name: 'opa', label: 'OPA-style endpoint' },
];
const ADAPTER_SETTINGS: { key: string; label: string; values: string[] }[] = [
  { key: 'onShadowOnly', label: 'Only a shadow version', values: ['allow', 'deny', 'error'] },
  { key: 'onIndeterminate', label: 'INDETERMINATE', values: ['error', 'deny', 'allow-with-warning'] },
  { key: 'onEscalate', label: 'ESCALATE', values: ['error', 'deny', 'allow-with-warning'] },
  { key: 'resultShape', label: 'Shape of the answer', values: ['value', 'boolean'] },
];

function Adapters({ doc, update, issues }: { doc: Doc; update: Update; issues: Issue[] }) {
  const set = (adapter: string, key: string, v: string) => update(d => {
    const all: Doc = isObject(d.adapters) ? d.adapters : {};
    const one: Doc = isObject(all[adapter]) ? all[adapter] : {};
    if (v) one[key] = v; else delete one[key];
    if (Object.keys(one).length) all[adapter] = one; else delete all[adapter];
    if (Object.keys(all).length) d.adapters = all; else delete d.adapters;
  });
  return (
    <Section title="Answers to callers" issues={issues}
      description="What each adapter says where its protocol has no answer for the decision. Not set: the namespace default, then the adapter default. They never change what the policy decides, and a Verdict's own configuration overrides them.">
      <div class="grid">
        {ADAPTERS.flatMap(a => ADAPTER_SETTINGS.filter(s => s.key !== 'resultShape' || a.name === 'opa').map(s => (
          <SelectField key={a.name + s.key} label={`${a.label}: ${s.label}`} value={doc.adapters?.[a.name]?.[s.key] ?? ''} onChange={v => set(a.name, s.key, v)}
            options={[{ value: '', label: 'Not set' }, ...s.values.map(v => ({ value: v, label: v }))]} />
        )))}
      </div>
    </Section>
  );
}

export function PolicyForm({ doc, update, issues }: { doc: Doc; update: Update; issues: Issue[] }) {
  const under = (...prefixes: string[]) => issues.filter(i => prefixes.some(p => i.path === p || i.path.startsWith(p + '/')));
  const [shared, setShared] = useState<SharedOutcomeType[]>([]);
  const [policies, setPolicies] = useState<string[]>([]);
  useEffect(() => {
    api.listOutcomeTypes().then(setShared).catch(() => setShared([]));
    api.listPolicies('').then(l => setPolicies(l.map(p => p.id))).catch(() => setPolicies([]));
  }, []);
  return (
    <div class="form">
      <Basics doc={doc} update={update} />
      <InputSchema doc={doc} update={update} issues={under('/inputSchema')} />
      <OutcomeType doc={doc} update={update} issues={under('/outcomeType')} shared={shared} />
      <Rules doc={doc} update={update} issues={under('/body')} policies={policies} />
      <Fallbacks doc={doc} update={update} issues={under('/default', '/onIndeterminate')} />
      <Adapters doc={doc} update={update} issues={under('/adapters')} />
    </div>
  );
}
