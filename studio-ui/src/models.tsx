import { useEffect, useState } from 'preact/hooks';
import { ApiError, api } from './api';
import type { Environment, ModelDeclaration, ModelHealth, ModelState } from './api';

// The Models page (FEAT-022.6), read-only. Everything that comes from the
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
  return m.externalApproval ? `approved by ${m.externalApproval.approvedBy}` : 'waiting for approval';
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

function ModelDetail(props: { name: string; go: (to: string) => void }) {
  const [model, setModel] = useState<ModelDeclaration | null>(null);
  const [health, setHealth] = useState<ModelHealth[] | null>(null);
  const [error, setError] = useState<unknown>(null);
  useEffect(() => {
    let live = true;
    const load = async () => {
      try {
        const m = await api.getModel(props.name);
        const h = await api.getModelHealth(props.name);
        if (live) { setModel(m); setHealth(h); setError(null); }
      } catch (e) { if (live) setError(e); }
    };
    load();
    const t = setInterval(load, 5000);
    return () => { live = false; clearInterval(t); };
  }, [props.name]);
  const back = <p><a href="/models" onClick={e => { e.preventDefault(); props.go('/models'); }}>All models</a></p>;
  if (error !== null && !model) {
    const missing = error instanceof ApiError && error.status === 404;
    return <main class="content wide">{back}<h1>{props.name}</h1>{missing ? <p role="status">There is no model with this name.</p> : <Explain error={error} />}</main>;
  }
  if (!model) return <main class="content wide">{back}<p role="status">Loading…</p></main>;
  const d = model.defaults;
  return (
    <main class="content wide">
      {back}
      <h1>{model.name}</h1>
      {error !== null && <Explain error={error} />}
      <section class="card">
        <h2>Declaration</h2>
        <p class="section-note">This is the latest version. Studio keeps the earlier versions but does not list them through its API yet, so only the number of the latest is shown.</p>
        <dl data-testid="declaration">
          <dt>Version</dt><dd>{model.version}</dd>
          <dt>Kind</dt><dd>{model.kind}</dd>
          <dt>Locality</dt><dd>{model.locality}</dd>
          <dt>Pinned model</dt><dd><code>{model.pinnedModel}</code></dd>
          <dt>Approval</dt><dd>{approval(model)}{model.externalApproval ? ` (requested by ${model.externalApproval.requestedBy})` : ''}</dd>
          <dt>Disabled</dt><dd>{model.disabled ? 'yes, its leaves are unavailable' : 'no'}</dd>
          {model.notes && <><dt>Notes</dt><dd data-testid="notes">{model.notes}</dd></>}
        </dl>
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
        {!health ? <p role="status">Loading…</p> : health.length === 0 ? (
          <p class="section-note" data-testid="health-empty">No node reports this model yet. A node reports it on its next bundle poll; until then its state is unknown, which blocks nothing.</p>
        ) : (
          <table class="fleet" data-testid="health">
            <thead><tr><th scope="col">Environment</th><th scope="col">State</th><th scope="col">Nodes</th><th scope="col">Last report</th><th scope="col">Drifted instances</th></tr></thead>
            <tbody>
              {health.map(h => (
                <tr key={h.environment}>
                  <th scope="row">{h.environment}</th>
                  <td><span class={stateInfo[h.state]?.chip ?? 'chip'} title={stateInfo[h.state]?.means}>{stateInfo[h.state]?.label ?? h.state}</span></td>
                  <td><Nodes nodes={h.nodes} /></td>
                  <td>{new Date(h.reported).toLocaleString()}</td>
                  <td>{h.drifted && h.drifted.length > 0 ? h.drifted.map(i => <span class="sub drifted" key={i}><code>{i}</code> sees another model than {model.pinnedModel}</span>) : <span class="sub">none</span>}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
    </main>
  );
}
