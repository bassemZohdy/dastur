import { useEffect, useState } from 'preact/hooks';
import { api, canAnywhere } from './api';
import type { DecisionSummary, PolicySummary, Runtime } from './api';

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));
const DAY = 24 * 3600 * 1000;
// How many decisions the overview reads. A busy system has more, and the
// figures then say "at least".
const SAMPLE = 200;

function ago(iso: string, now: number): string {
  const s = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
  if (s < 5) return 'just now';
  if (s < 90) return `${s} s ago`;
  if (s < 5400) return `${Math.round(s / 60)} min ago`;
  if (s < 2 * 86400) return `${Math.round(s / 3600)} h ago`;
  return `${Math.round(s / 86400)} days ago`;
}

// The word of an answer, and the colour it is drawn in: what grants is
// green, what refuses is red, what could not be decided is amber, and any
// other answer (a number, a label) is neutral.
function tone(d: Pick<DecisionSummary, 'status' | 'outcome'>): 'good' | 'bad' | 'warn' | 'plain' {
  if (d.status !== 'FIRED') return d.status === 'NOT_APPLICABLE' ? 'plain' : 'warn';
  const o = String(d.outcome ?? '').toUpperCase();
  if (['ALLOW', 'PERMIT', 'APPROVE', 'APPROVED', 'PASS', 'TRUE'].includes(o)) return 'good';
  if (['DENY', 'BLOCK', 'REJECT', 'REJECTED', 'FORBID', 'FALSE'].includes(o)) return 'bad';
  return 'plain';
}
const label = (d: Pick<DecisionSummary, 'status' | 'outcome'>) => (d.status === 'FIRED' ? String(d.outcome ?? 'FIRED') : d.status.replace('_', ' '));

function Stat(props: { title: string; value: string; note?: string; tone?: 'good' | 'bad' | 'warn'; to?: string; go: (to: string) => void }) {
  const body = (
    <>
      <span class="stat-title">{props.title}</span>
      <span class={`stat-value ${props.tone ?? ''}`}>{props.value}</span>
      {props.note && <span class="stat-note">{props.note}</span>}
    </>
  );
  return props.to
    ? <a class="stat" href={props.to} onClick={e => { e.preventDefault(); props.go(props.to!); }}>{body}</a>
    : <div class="stat">{body}</div>;
}

// What the system is doing now: the first page after sign-in.
export function Overview({ go }: { go: (to: string) => void }) {
  const [policies, setPolicies] = useState<PolicySummary[] | null>(null);
  const [runtimes, setRuntimes] = useState<Runtime[] | null>(null);
  const [decisions, setDecisions] = useState<DecisionSummary[] | null>(null);
  const [decisionsOn, setDecisionsOn] = useState(true);
  const [pending, setPending] = useState<number | null>(null);
  const [error, setError] = useState('');
  const [now, setNow] = useState(() => Date.now());
  const audit = canAnywhere('audit');

  useEffect(() => {
    let live = true;
    const load = () => {
      setNow(Date.now());
      api.listPolicies('').then(l => { if (live) { setPolicies(l); setError(''); } }).catch(e => { if (live) setError(message(e)); });
      api.listRuntimes().then(l => { if (live) setRuntimes(l); }).catch(() => { if (live) setRuntimes([]); });
      if (audit) {
        api.listDecisions({ from: new Date(Date.now() - DAY).toISOString(), shadow: false, limit: SAMPLE })
          .then(r => { if (live) { setDecisions(r.decisions); setDecisionsOn(r.enabled); } })
          .catch(() => { if (live) setDecisions([]); });
      }
      api.listReviews(undefined, 'pending').then(r => { if (live) setPending(r.required ? r.reviews.length : null); }).catch(() => { /* no review card */ });
    };
    load();
    const t = setInterval(load, 5000);
    return () => { live = false; clearInterval(t); };
  }, [audit]);

  const published = policies?.filter(p => p.latestVersion).length ?? 0;
  const drafts = policies?.filter(p => p.hasDraft).length ?? 0;
  const healthy = runtimes?.filter(r => r.status === 'healthy').length ?? 0;
  const sample = decisions ?? [];
  const capped = sample.length >= SAMPLE;

  // Per policy: how its answers split, as a bar.
  const byPolicy = new Map<string, { total: number; parts: Map<string, { n: number; tone: string }> }>();
  for (const d of sample) {
    const e = byPolicy.get(d.policy) ?? { total: 0, parts: new Map() };
    const l = label(d);
    const p = e.parts.get(l) ?? { n: 0, tone: tone(d) };
    p.n++; e.parts.set(l, p); e.total++;
    byPolicy.set(d.policy, e);
  }
  const rows = [...byPolicy.entries()].sort((a, b) => b[1].total - a[1].total);

  return (
    <main class="content overview">
      <h1>Overview</h1>
      <p class="section-note">What your policies are doing right now. This page refreshes every few seconds.</p>
      {error && <p class="field-error" role="alert">{error}</p>}

      <div class="stats">
        <Stat go={go} title="Policies" value={policies ? String(published) : '…'} note={policies ? (drafts ? `published, ${drafts} with a draft` : 'published') : undefined} />
        <Stat go={go} to="/fleet" title="Runtimes" value={runtimes ? (runtimes.length ? `${healthy} of ${runtimes.length}` : 'none') : '…'}
          tone={runtimes && runtimes.length ? (healthy === runtimes.length ? 'good' : 'warn') : undefined}
          note={runtimes ? (runtimes.length ? (healthy === runtimes.length ? 'up to date' : 'need attention') : 'have asked for a bundle yet') : undefined} />
        {audit && decisionsOn && <Stat go={go} to="/decisions" title="Decisions, last 24 h" value={decisions ? `${sample.length}${capped ? '+' : ''}` : '…'}
          note={decisions && sample.length ? `latest ${ago(sample[0].time, now)}` : 'none yet'} />}
        {pending !== null && <Stat go={go} to="/reviews" title="Waiting for review" value={String(pending)} tone={pending ? 'warn' : undefined} note={pending ? 'need a second person' : 'nothing waiting'} />}
      </div>

      {audit && decisionsOn && (
        <div class="overview-grid">
          <section class="card">
            <h3>Answers by policy</h3>
            {decisions === null ? <p role="status">Loading…</p> : rows.length === 0
              ? <p class="section-note">No decisions in the last 24 hours. Ask Verdict for one and it appears here within seconds.</p>
              : (
                <ul class="bars">
                  {rows.map(([policy, e]) => (
                    <li key={policy}>
                      <a href={`/policies/${policy}`} class="bar-name" onClick={ev => { ev.preventDefault(); go(`/policies/${policy}`); }}>{policy}</a>
                      <div class="bar" role="img" aria-label={[...e.parts.entries()].map(([l, p]) => `${p.n} ${l}`).join(', ')}>
                        {[...e.parts.entries()].map(([l, p]) => <span key={l} class={`seg ${p.tone}`} style={{ flexGrow: p.n }} title={`${l}: ${p.n}`} />)}
                      </div>
                      <div class="bar-legend">
                        {[...e.parts.entries()].sort((a, b) => b[1].n - a[1].n).map(([l, p]) => <span key={l} class={`key ${p.tone}`}>{l} <b>{p.n}</b></span>)}
                      </div>
                    </li>
                  ))}
                </ul>
              )}
          </section>
          <section class="card">
            <h3>Latest decisions</h3>
            {decisions === null ? <p role="status">Loading…</p> : sample.length === 0
              ? <p class="section-note">Nothing yet.</p>
              : (
                <ul class="latest">
                  {sample.slice(0, 8).map(d => (
                    <li key={d.id}>
                      <span class={`pill ${tone(d)}`}>{label(d)}</span>
                      <a href={`/policies/${d.policy}`} onClick={e => { e.preventDefault(); go(`/policies/${d.policy}`); }}>{d.policy}</a>
                      <span class="sub">v{d.version}</span>
                      <span class="when">{ago(d.time, now)}</span>
                    </li>
                  ))}
                </ul>
              )}
            <p class="section-note"><a href="/decisions" onClick={e => { e.preventDefault(); go('/decisions'); }}>All decisions, with their traces</a></p>
          </section>
        </div>
      )}

      <section class="card next">
        <h3>Try it</h3>
        <ol>
          <li>Open a policy on the left and choose <b>Test</b>. Run an input and see the answer and the rules that decided it.</li>
          <li>Change a rule, then <b>Save and publish</b>. The decision runtimes pick the new version up on their next poll.</li>
          <li>Ask a runtime for a decision again, then find it under <a href="/decisions" onClick={e => { e.preventDefault(); go('/decisions'); }}>Decisions</a>, with the version that answered.</li>
        </ol>
      </section>
    </main>
  );
}
