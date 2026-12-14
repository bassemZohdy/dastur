import { useEffect, useState } from 'preact/hooks';
import { api, can } from './api';
import type { Doc, OutcomeTypeUse, SharedOutcomeType } from './api';
import { JsonField } from './fields';

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

// Who a change to a shared outcome type reaches (ADR-028): published
// versions keep the definition they carry, drafts and the next publish
// take the new one.
export function UsageList(props: { usage: OutcomeTypeUse[] | null; go: (to: string) => void }) {
  const { usage } = props;
  if (!usage) return <p role="status">Loading the policies that use it…</p>;
  if (usage.length === 0) return <p class="section-note" data-testid="usage-empty">No policy names this type yet.</p>;
  return (
    <ul class="usage" data-testid="usage">
      {usage.map(u => (
        <li key={u.id}>
          <a href={`/policies/${u.id}`} onClick={e => { e.preventDefault(); props.go(`/policies/${u.id}`); }}>{u.id}</a>
          {u.namespace ? <span class="section-note"> ({u.namespace})</span> : null}
          {': '}
          {[u.draft ? 'draft' : '', ...u.versions.map(v => `version ${v}`)].filter(Boolean).join(', ')}
        </li>
      ))}
    </ul>
  );
}

export function OutcomeTypes(props: { go: (to: string) => void }) {
  const [types, setTypes] = useState<SharedOutcomeType[] | null>(null);
  const [name, setName] = useState('');
  const [definition, setDefinition] = useState<Doc | undefined>(undefined);
  const [usage, setUsage] = useState<OutcomeTypeUse[] | null>(null);
  const [confirming, setConfirming] = useState(false);
  const [error, setError] = useState('');
  const [saved, setSaved] = useState('');
  const writable = can('configure');

  const load = () => api.listOutcomeTypes().then(setTypes).catch(e => setError(message(e)));
  useEffect(() => { load(); }, []);

  const choose = (t: SharedOutcomeType) => {
    const { name: n, ...rest } = t;
    setName(n); setDefinition(rest); setConfirming(false); setSaved(''); setError(''); setUsage(null);
    api.outcomeTypeUsage(n).then(setUsage).catch(e => setError(message(e)));
  };
  // Saving is two steps: the first shows the policies the change reaches.
  const save = async () => {
    if (!definition) return;
    setError('');
    try {
      await api.putOutcomeType(name, definition);
      setSaved(`Saved ${name}.`); setConfirming(false);
      await load();
      setUsage(await api.outcomeTypeUsage(name));
    } catch (e) { setError(message(e)); }
  };

  return (
    <main class="content wide">
      <h1>Outcome types</h1>
      <p class="section-note">Shared outcome types, named by policies with <code>outcomeType.ref</code>. Published versions keep the definition they were published with; drafts and the next publish of each policy take a changed one.</p>
      {error && <p class="field-error" role="alert">{error}</p>}
      {!types && !error && <p role="status">Loading…</p>}
      {types && types.length === 0 && <section class="card"><p>No outcome type is registered yet.</p></section>}
      <div class="row">
        {(types ?? []).map(t => (
          <button key={t.name} type="button" class={t.name === name ? 'primary' : ''} aria-pressed={t.name === name} onClick={() => choose(t)}>{t.name}</button>
        ))}
      </div>
      {name && (
        <section class="card" aria-label={`Outcome type ${name}`}>
          <h3>{name}</h3>
          <h4>Policies that use it</h4>
          <UsageList usage={usage} go={props.go} />
          {writable && (
            <>
              <JsonField label="Definition" value={definition} wide rows={10} onChange={v => { setDefinition(v as Doc); setConfirming(false); setSaved(''); }} />
              {!confirming
                ? <button type="button" class="primary" disabled={!usage} onClick={() => setConfirming(true)}>Review change</button>
                : (
                  <div role="group" aria-label="Confirm the change">
                    <p>{usage && usage.length > 0
                      ? `This change reaches ${usage.length} ${usage.length === 1 ? 'policy' : 'policies'}, listed above. Their published versions keep what they have; their drafts and next publish take the new definition.`
                      : 'No policy uses this type, so the change reaches none.'}</p>
                    <button type="button" class="primary" onClick={save}>Save change</button>{' '}
                    <button type="button" class="quiet" onClick={() => setConfirming(false)}>Cancel</button>
                  </div>
                )}
            </>
          )}
          {saved && <p role="status">{saved}</p>}
        </section>
      )}
    </main>
  );
}
