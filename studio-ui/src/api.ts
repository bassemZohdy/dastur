// Client of the Studio API (spec/studio-api.openapi.yaml).

export interface Issue { severity: 'error' | 'warning'; code: string; path: string; message: string; line?: number; column?: number }
export interface Validation { valid: boolean; issues: Issue[] }
export type Doc = Record<string, any>;

// A policy that refers to another one, active in an environment (ADR-028).
// direct is false when it refers to the policy only through another policy.
export interface Referrer { policy: string; environment: string; version: number; direct: boolean }
export interface ReferrerList { id: string; referrers: Referrer[] }
export interface Draft { id: string; revision: number; basedOnVersion?: number; document: Doc; updatedAt?: string; validation: Validation }
export interface PolicySummary { id: string; namespace?: string; description?: string; owner?: string; scopeKind?: string; latestVersion?: number; hasDraft: boolean; retired?: boolean; draftValid?: boolean; updatedAt?: string; deployed?: { environment: string; version: number; mode: string; answering?: number }[] }
export interface ModelWarning { model: string; state: string; nodes?: Record<string, number> }
export interface VersionSummary { id: string; version: number; publishedAt: string; bundle: string; mode: string; modelWarnings?: ModelWarning[] }
export interface Version extends VersionSummary { document: Doc }
export interface Profile { id: string; name: string; description: string; builtIn: boolean; template: Doc; authorMustSet?: { field: string; hint: string; example: unknown }[] }
// A node that refers to another policy also carries that policy's own trace.
export interface TraceNode {
  rule: string; status: string; skipped?: boolean; error?: string;
  policy?: string; version?: number; defaultApplied?: boolean; onIndeterminateApplied?: boolean; evaluated?: TraceNode[];
  evaluator?: string; evaluatorType?: string; evaluatorVersion?: string; scores?: Record<string, number>;
}
export interface OutcomeTypeUse { id: string; namespace?: string; draft?: boolean; versions: number[] }
export interface SharedOutcomeType { name: string; description?: string; kind: 'enum' | 'value'; values?: string[]; closed?: string; open?: string; schema?: Doc }
export interface Output {
  status: 'FIRED' | 'NOT_APPLICABLE' | 'INDETERMINATE' | 'ESCALATE';
  outcome?: unknown;
  reason?: string;
  obligations: Record<string, unknown>[];
  trace: {
    policy: string; version: number; bundle: string; mode: string; defaultApplied: boolean; onIndeterminateApplied: boolean;
    evaluated: TraceNode[]; indeterminate?: { cause: string; rule?: string; message?: string };
  };
}

export type StandIns = Record<string, Record<string, unknown>>;
export interface TestCase { name: string; input: Record<string, unknown>; expect: Record<string, unknown>; standIns?: StandIns }
export interface Coverage { rules: number; covered: number; uncovered: string[] }
export interface TestReport { passed: boolean; total: number; failed: number; results: { name: string; passed: boolean; failures?: string[]; output: Output }[]; coverage: Coverage }
export interface Change { path: string; op: 'added' | 'removed' | 'changed' | 'moved'; from?: unknown; to?: unknown }

export interface AuditEntry { seq: number; time: string; actor: string; action: string; policy: string; details?: Record<string, unknown> }

export interface SignIn { authorizationEndpoint: string; clientId: string; scopes: string }
export interface AuthInfo { mode: 'token' | 'oidc' | 'none'; signIn?: SignIn }
export interface Session { token?: string; expiresAt?: string; refreshToken?: string; actor: string; roles: string[]; permissions: string[]; namespacePermissions?: Record<string, string[]> }
export interface Namespace { id: string; description?: string; constraints?: { defaultOutcome?: unknown[]; indeterminateOutcome?: unknown[]; modes?: string[] }; adapters?: Record<string, Record<string, string>> }
export type Permission = 'read' | 'write' | 'publish' | 'release' | 'audit' | 'review' | 'configure';
export interface Review {
  id: number; kind: 'publish' | 'promote' | 'retire'; policy: string; namespace?: string; revision?: number; version?: number; environment?: string;
  status: 'pending' | 'approved' | 'rejected' | 'withdrawn' | 'outdated'; requestedBy: string; requestedAt: string; comment?: string;
  authors?: string[]; decidedBy?: string; decidedAt?: string; reason?: string; agentEnforcement?: boolean;
}
// A publish, a promotion or a retirement answers with the change, or with the review it now waits for.
export function isReview(v: unknown): v is Review { return typeof v === 'object' && v !== null && 'requestedBy' in v; }
export interface Runtime {
  id: string; environment: string; status: 'healthy' | 'behind' | 'failing' | 'silent';
  bundle?: string; expectedBundle?: string; lastSeen: string; startedAt?: string; pollSeconds?: number;
  push?: 'connected' | 'disconnected'; lastError?: string; rollout?: 'new' | 'stable';
  adapters?: Record<string, { onShadowOnly?: string; onIndeterminate?: string; onEscalate?: string; resultShape?: string; resultShapes?: Record<string, string> }>;
}
export interface DecisionSummary {
  id: string; time: string; environment: string; runtime?: string; policy: string; version: number; status: string; outcome?: string;
  mode?: string; shadow: boolean; differs: boolean; interface?: string; caller?: string; latencyMicros: number;
}
export interface DecisionRecord {
  input?: Record<string, unknown>; output: Output; bundle?: string; decidedBy?: string[];
  answered?: { version: number; status: string; outcome?: unknown; differs: boolean };
}
export interface Override {
  decision: string; policy: string; version: number; environment: string; decisionTime: string; recorded: ReplayAnswer; decidedBy: string[];
  outcome?: unknown; reason: string; person?: string; actor: string; time: string;
}
export interface StoredDecision extends DecisionSummary { receivedAt: string; record: DecisionRecord; override?: Override }
export interface RuleStats { rule: string; inVersion: boolean; evaluated: number; fired: number; decided: number; overruled: number; indeterminate: number; overridden: number }
export interface VersionCount { version: number; decisions: number; differs?: number }
export interface Analytics {
  policy: string; rulesOf: number; decisions: number; truncated: boolean; oldest?: string; newest?: string;
  statuses: Record<string, number>; versions: VersionCount[];
  byRules: number; byDefault: number; byOnIndeterminate: number; unanswered: number; unattributed: number;
  rules: RuleStats[]; neverDecided: string[];
  shadow: { decisions: number; differs: number; versions: VersionCount[]; transitions: { from: string; to: string; count: number }[] };
  overrides: { count: number; recent: Override[] };
}
export interface DecisionFilter { policy?: string; status?: string; outcome?: string; shadow?: boolean; differs?: boolean; from?: string; to?: string; before?: string; limit?: number }
export interface ReplayAnswer { version?: number; status: string; outcome?: unknown; reason?: string }
export interface ReplayReport {
  target: { kind: 'version' | 'draft' | 'document'; version?: number; revision?: number };
  replayed: number; changed: number; unchanged: number; skippedNoInput: number; skippedRedacted: number; truncated: boolean;
  oldest?: string; newest?: string; transitions: { from: string; to: string; count: number }[];
  changes: { decision: string; time: string; environment: string; input: Record<string, unknown>; recorded: ReplayAnswer; replayed: ReplayAnswer }[];
}
// A warning or a refusal of a translated import (FEAT-018.6). at names the element of the source file.
export interface ImportFinding { code: string; message: string; at: string }
export interface ImportResult { id: string; action: 'created' | 'replaced' | 'skipped' | 'conflict' | 'invalid' | 'refused'; message?: string; issues?: Issue[]; tests: number; warnings?: ImportFinding[]; refusals?: ImportFinding[] }
// The import a policy came from, when it came from another language (GET /v1/policies/{id}/import).
export interface ImportOrigin { language: string; subset: string; decision?: string; time: string; actor: string; revision: number; warnings: ImportFinding[] }
export interface ImportTypeResult { name: string; action: 'created' | 'exists' | 'differs' | 'forbidden' | 'invalid'; message?: string }
export interface ImportProfileResult { name: string; action: 'created' | 'replaced' | 'unchanged' | 'forbidden' | 'invalid'; message?: string }
export interface ImportReport { dryRun: boolean; applied: boolean; policies: ImportResult[]; outcomeTypes: ImportTypeResult[]; profiles: ImportProfileResult[]; warnings: string[]; source?: { language: string; subset: string } }
export type OnExisting = 'fail' | 'skip' | 'replace';
export interface Rollout {
  share: number; bundle: string; stableBundle: string; startedAt: string; startedBy: string; runtimesInShare: number; runtimesOutside: number;
}
export interface Environment { name: string; policies: number; bundle?: string; updatedAt?: string; initialShare?: number; rollout?: Rollout; protected?: boolean }

export interface ModelQuestion { id: string; type: 'yes-no' | 'choice' | 'scale'; instructions?: string; options?: string[]; levels?: string[] }
export interface ModelDeclaration {
  name: string; version: number; kind: 'llm' | 'system-one'; locality: 'internal' | 'external'; pinnedModel: string;
  questions?: ModelQuestion[];
  defaults?: { timeout?: string; breaker?: { failures: number; cooldown?: string }; onUnavailable?: unknown };
  disabled?: boolean; externalApproval?: { requestedBy: string; approvedBy: string; review?: string }; notes?: string;
}
export type ModelState = 'healthy' | 'degraded' | 'unreachable' | 'unbound' | 'unknown' | 'drifted';
export interface ModelHealth { name: string; environment: string; state: ModelState; nodes: Record<string, number>; drifted?: string[]; reported: string; checked?: boolean; checkedAt?: string; checkedNodes?: number }

export class ApiError extends Error {
  constructor(public status: number, public code: string, message: string, public details?: { issues?: Issue[] }) {
    super(message);
  }
}

const TOKEN_KEY = 'dastur.studio.token';
const EXPIRY_KEY = 'dastur.studio.expiresAt';
const REFRESH_KEY = 'dastur.studio.refresh';
let onUnauthenticated: () => void = () => {};
let renewTimer: ReturnType<typeof setTimeout> | undefined;
// The least time between two stored sessions (ADR-019, amendment 1): a browser
// clock ahead of the server makes every new session look expired, and without
// a floor the renewals would follow each other at once.
const MIN_RENEWAL_SPACING_MS = 30_000;
// setTimeout fires at once for a delay above 2^31 - 1 ms; a longer wait is armed again.
const MAX_TIMER_MS = 2_147_483_647;
let renewalFloor: { at: number; spacing: number } | undefined;

export function setUnauthenticatedHandler(fn: () => void) { onUnauthenticated = fn; }
export function setToken(token: string) { sessionStorage.setItem(TOKEN_KEY, token); }
export function hasToken() { return sessionStorage.getItem(TOKEN_KEY) !== null; }
export function clearToken() {
  sessionStorage.removeItem(TOKEN_KEY);
  sessionStorage.removeItem(EXPIRY_KEY);
  sessionStorage.removeItem(REFRESH_KEY);
  cancelRenewal();
}

// renewalDelay says how long after now (both in ms) a session that expires
// at expiresAt is renewed: 60 s before expiry, or at half of the time left
// when less than two minutes remain.
export function renewalDelay(expiresAt: number, now: number): number {
  const remaining = expiresAt - now;
  if (remaining <= 0) return 0;
  return remaining >= 120_000 ? remaining - 60_000 : remaining / 2;
}

// storeSession keeps what a sign-in or a renewal answered and schedules
// the next renewal. A session without a refresh token is not renewed.
export function storeSession(s: Session): void {
  setToken(s.token ?? '');
  if (s.expiresAt) sessionStorage.setItem(EXPIRY_KEY, s.expiresAt); else sessionStorage.removeItem(EXPIRY_KEY);
  if (s.refreshToken) sessionStorage.setItem(REFRESH_KEY, s.refreshToken); else sessionStorage.removeItem(REFRESH_KEY);
  const expiresAt = Date.parse(s.expiresAt ?? '');
  const now = Date.now();
  renewalFloor = Number.isNaN(expiresAt) ? undefined : { at: now, spacing: renewalSpacing(expiresAt, now) };
  scheduleRenewal();
}

// renewalSpacing is the least time after a stored session before the next
// renewal: 30 s, or half the life of a token shorter than that. A session that
// has expired by the browser's clock keeps the 30 s.
function renewalSpacing(expiresAt: number, now: number): number {
  const remaining = expiresAt - now;
  return remaining > 0 ? Math.min(MIN_RENEWAL_SPACING_MS, remaining / 2) : MIN_RENEWAL_SPACING_MS;
}

// scheduleRenewal arms one renewal for the stored session, if it has a
// refresh token and an expiry. It is called after a page load that finds a
// stored session, since the timer does not survive the page.
export function scheduleRenewal(): void {
  cancelRenewal();
  const expiry = Date.parse(sessionStorage.getItem(EXPIRY_KEY) ?? '');
  if (!sessionStorage.getItem(REFRESH_KEY) || Number.isNaN(expiry)) return;
  const now = Date.now();
  let wait = renewalDelay(expiry, now);
  if (renewalFloor) wait = Math.max(wait, renewalFloor.at + renewalFloor.spacing - now);
  const due = now + wait;
  renewTimer = setTimeout(() => {
    renewTimer = undefined;
    // A timer fires at most after MAX_TIMER_MS: before the due time, it only arms the rest.
    if (Date.now() < due) { scheduleRenewal(); return; }
    void renewSession();
  }, Math.min(wait, MAX_TIMER_MS));
}

function cancelRenewal() {
  if (renewTimer !== undefined) clearTimeout(renewTimer);
  renewTimer = undefined;
}

// renewSession trades the stored refresh token for a new session. A failure
// changes nothing: the token in use keeps working until it expires, and the
// API's 401 then shows the sign-in screen.
async function renewSession(): Promise<void> {
  const sent = sessionStorage.getItem(REFRESH_KEY);
  if (!sent) return;
  let s: Session;
  try {
    s = await api.renew(sent);
  } catch {
    return;
  }
  // Signed out while the renewal was on its way: nothing to keep.
  if (sessionStorage.getItem(REFRESH_KEY) !== sent) return;
  storeSession(s);
}

// What the signed-in user may do (spec/roles.yaml). The API enforces it;
// the UI uses it to leave out what would be refused.
let permissions: string[] = [];
let inNamespace: Record<string, string[]> = {};
// The namespace of the policy on screen: undefined while none is open.
let current: string | undefined;
export function setPermissions(p: string[], byNamespace: Record<string, string[]> = {}) { permissions = p; inNamespace = byNamespace; }
export function setCurrentNamespace(ns: string | undefined) { current = ns; }
// can says whether the user holds a permission for the policy on screen,
// or, while none is open, anywhere at all. A role may be limited to one
// namespace (role@namespace).
export function can(p: Permission): boolean { return current === undefined ? canAnywhere(p) : canIn(p, current); }
// canIn: for the policies of one namespace ('' for those that have none).
export function canIn(p: Permission, namespace: string): boolean {
  return permissions.includes(p) || (inNamespace[namespace] ?? []).includes(p);
}
// canAnywhere: everywhere or in at least one namespace.
export function canAnywhere(p: Permission): boolean {
  return permissions.includes(p) || Object.values(inNamespace).some(l => l.includes(p));
}
// canEverywhere: held without a namespace limit.
export function canEverywhere(p: Permission): boolean { return permissions.includes(p); }

// importText sends a file of another language, as its raw text, to the import
// route with from set to the language. The file is not JSON, so its type is given.
function importText(from: 'dmn' | 'rego', text: string, type: string, opts: { namespace: string; onExisting: OnExisting; dryRun: boolean }): Promise<ImportReport> {
  const q = new URLSearchParams({ from, onExisting: opts.onExisting });
  if (opts.namespace) q.set('namespace', opts.namespace);
  if (opts.dryRun) q.set('dryRun', 'true');
  return call<ImportReport>('POST', `/v1/import?${q}`, undefined, false, false, { text, type });
}

// call sends the bearer token, unless signing in. A 401 signs the user out,
// unless signing in or renewing: a refused renewal must not end the session
// before its token expires.
// raw, when given, is sent as the body instead of the JSON body (a DMN file).
async function call<T>(method: string, path: string, body?: unknown, signingIn = false, renewing = false, raw?: { text: string; type: string }): Promise<T> {
  const headers: Record<string, string> = {};
  const token = sessionStorage.getItem(TOKEN_KEY);
  if (token && !signingIn) headers['Authorization'] = `Bearer ${token}`;
  if (raw) headers['Content-Type'] = raw.type;
  else if (body !== undefined) headers['Content-Type'] = 'application/json';
  let resp: Response;
  try {
    resp = await fetch(path, { method, headers, body: raw ? raw.text : body === undefined ? undefined : JSON.stringify(body) });
  } catch {
    throw new ApiError(0, 'NETWORK', 'Studio could not be reached. Check that it is running, then try again.');
  }
  if (resp.status === 204) return undefined as T;
  let data: any = null;
  try { data = await resp.json(); } catch { /* handled below */ }
  if (!resp.ok) {
    const e = data?.error;
    if (resp.status === 401 && !signingIn && !renewing) onUnauthenticated();
    throw new ApiError(resp.status, e?.code ?? 'INTERNAL', e?.message ?? `Studio answered ${resp.status}`, e?.details);
  }
  return data as T;
}

// download fetches a file of the API (an export) with the user's token.
async function download(path: string): Promise<{ text: string; filename: string }> {
  const headers: Record<string, string> = {};
  const token = sessionStorage.getItem(TOKEN_KEY);
  if (token) headers['Authorization'] = `Bearer ${token}`;
  let resp: Response;
  try { resp = await fetch(path, { headers }); } catch {
    throw new ApiError(0, 'NETWORK', 'Studio could not be reached. Check that it is running, then try again.');
  }
  const text = await resp.text();
  if (!resp.ok) {
    let e: any;
    try { e = JSON.parse(text)?.error; } catch { /* not an error body */ }
    if (resp.status === 401) onUnauthenticated();
    throw new ApiError(resp.status, e?.code ?? 'INTERNAL', e?.message ?? `Studio answered ${resp.status}`, e?.details);
  }
  const name = /filename="?([^";]+)"?/.exec(resp.headers.get('Content-Disposition') ?? '')?.[1];
  return { text, filename: name ?? 'export.json' };
}

export const api = {
  getAuth: () => call<AuthInfo>('GET', '/v1/auth', undefined, true),
  redeem: (code: string, codeVerifier: string, redirectUri: string, nonce: string) => call<Session>('POST', '/v1/auth/token', { code, codeVerifier, redirectUri, nonce }, true),
  // Renews the session; the bearer token in use goes along so that Studio
  // can check that the renewed session is the same user's.
  renew: (refreshToken: string) => call<Session>('POST', '/v1/auth/refresh', { refreshToken }, false, true),
  getSession: () => call<Session>('GET', '/v1/session'),
  listPolicies: (q: string, namespace?: string) => {
    const params = new URLSearchParams();
    if (q) params.set('q', q);
    if (namespace !== undefined) params.set('namespace', namespace);
    const query = params.toString();
    return call<{ policies: PolicySummary[] }>('GET', `/v1/policies${query ? `?${query}` : ''}`).then(r => r.policies);
  },
  listOutcomeTypes: () => call<{ outcomeTypes: SharedOutcomeType[] }>('GET', '/v1/outcome-types').then(r => r.outcomeTypes),
  putOutcomeType: (name: string, definition: Doc) => call<SharedOutcomeType>('PUT', `/v1/outcome-types/${name}`, definition),
  outcomeTypeUsage: (name: string) => call<{ outcomeType: string; policies: OutcomeTypeUse[] }>('GET', `/v1/outcome-types/${name}/usage`).then(r => r.policies),
  listNamespaces: () => call<{ namespaces: Namespace[] }>('GET', '/v1/namespaces').then(r => r.namespaces),
  // The export file of one policy: its draft, or else its latest version, with its test cases.
  exportPolicy: (id: string) => download(`/v1/policies/${id}/export`),
  // body is an export file, a policy document or an array of documents.
  importPolicies: (body: unknown, onExisting: OnExisting, dryRun: boolean, includeProfiles = false) =>
    call<ImportReport>('POST', `/v1/import?onExisting=${onExisting}${dryRun ? '&dryRun=true' : ''}${includeProfiles ? '&includeProfiles=true' : ''}`, body),
  // text is a DMN decision table file (XML). namespace is the namespace of the drafts; empty means none.
  importDMN: (text: string, opts: { namespace: string; onExisting: OnExisting; dryRun: boolean }) =>
    importText('dmn', text, 'application/xml', opts),
  // text is a Rego module (FEAT-026.2): each rule becomes a draft, or is refused.
  importRego: (text: string, opts: { namespace: string; onExisting: OnExisting; dryRun: boolean }) =>
    importText('rego', text, 'text/plain', opts),
  // The Cedar import (FEAT-018.5): source is the policy set as text; mapping holds the policy id and the paths of the request.
  importCedar: (source: string, mapping: Record<string, unknown>, opts: { namespace: string; onExisting: OnExisting; dryRun: boolean }) => {
    const q = new URLSearchParams({ from: 'cedar', onExisting: opts.onExisting });
    if (opts.namespace) q.set('namespace', opts.namespace);
    if (opts.dryRun) q.set('dryRun', 'true');
    return call<ImportReport>('POST', `/v1/import?${q}`, { source, mapping });
  },
  // The import a policy came from, when another language made it; undefined (204) when none did.
  getPolicyImport: (id: string) => call<ImportOrigin | undefined>('GET', `/v1/policies/${id}/import`),
  getPolicy: (id: string) => call<PolicySummary>('GET', `/v1/policies/${id}`),
  // The policies whose decisions depend on this one, per environment (ADR-028).
  referrers: (id: string) => call<ReferrerList>('GET', `/v1/policies/${id}/referrers`),
  createPolicy: (document: Doc) => call<Draft>('POST', '/v1/policies', { document }),
  getDraft: (id: string) => call<Draft>('GET', `/v1/policies/${id}/draft`),
  saveDraft: (id: string, document: Doc, revision: number) => call<Draft>('PUT', `/v1/policies/${id}/draft`, { document, revision }),
  deleteDraft: (id: string) => call<void>('DELETE', `/v1/policies/${id}/draft`),
  publish: (id: string, revision: number, comment?: string) => call<VersionSummary | Review>('POST', `/v1/policies/${id}/publish`, { revision, ...(comment ? { comment } : {}) }),
  listVersions: (id: string) => call<{ versions: VersionSummary[] }>('GET', `/v1/policies/${id}/versions`).then(r => r.versions),
  getVersion: (id: string, version: number) => call<Version>('GET', `/v1/policies/${id}/versions/${version}`),
  validate: (document: Doc) => call<Validation>('POST', '/v1/validate', { document }),
  testRun: (document: Doc, input: Record<string, unknown>, standIns?: StandIns) => call<{ output: Output }>('POST', '/v1/test-run', { document, input, ...(standIns ? { standIns } : {}) }).then(r => r.output),
  getTests: (id: string) => call<{ tests: TestCase[] }>('GET', `/v1/policies/${id}/tests`).then(r => r.tests),
  putTests: (id: string, tests: TestCase[]) => call<{ tests: TestCase[] }>('PUT', `/v1/policies/${id}/tests`, { tests }).then(r => r.tests),
  // Test cases belong to a version (ADR-041): they are saved in the draft.
  // Where the policy has none, one starts from the latest version, as
  // editing does. It answers the revision of the draft it started, or 0
  // when there already was one.
  ensureDraft: async (id: string): Promise<number> => {
    const policy = await call<PolicySummary>('GET', `/v1/policies/${id}`);
    if (policy.hasDraft || !policy.latestVersion) return 0;
    const latest = await call<Version>('GET', `/v1/policies/${id}/versions/${policy.latestVersion}`);
    return (await call<Draft>('PUT', `/v1/policies/${id}/draft`, { document: latest.document, revision: 0 })).revision;
  },
  runTests: (id: string) => call<TestReport>('POST', `/v1/policies/${id}/tests/run`),
  diff: (id: string, from: string, to: string) => call<{ changes: Change[] }>('GET', `/v1/policies/${id}/diff?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`).then(r => r.changes),
  rollback: (id: string, version: number, revision?: number) => call<Draft>('POST', `/v1/policies/${id}/rollback`, revision === undefined ? { version } : { version, revision }),
  listAudit: (id: string) => call<{ entries: AuditEntry[] }>('GET', `/v1/audit?policy=${encodeURIComponent(id)}&limit=50`).then(r => r.entries),
  listEnvironments: () => call<{ environments: Environment[] }>('GET', '/v1/environments').then(r => r.environments),
  raiseRollout: (environment: string, share: number) => call<Environment>('POST', `/v1/environments/${environment}/rollout`, { share }),
  retire: (id: string) => call<PolicySummary | Review>('POST', `/v1/policies/${id}/retire`),
  unretire: (id: string) => call<PolicySummary>('POST', `/v1/policies/${id}/unretire`),
  rollBackEnvironment: (environment: string) => call<Environment>('POST', `/v1/environments/${environment}/rollback`),
  promote: (id: string, version: number, environment: string) => call<{ bundle: string; modelWarnings?: ModelWarning[] } | Review>('POST', `/v1/policies/${id}/promote`, { version, environment }),
  listReviews: (policy?: string, status?: string) => {
    const params = new URLSearchParams();
    if (policy) params.set('policy', policy);
    if (status) params.set('status', status);
    const query = params.toString();
    return call<{ reviews: Review[]; required: boolean }>('GET', `/v1/reviews${query ? `?${query}` : ''}`);
  },
  approveReview: (id: number, reason?: string) => call<{ review: Review }>('POST', `/v1/reviews/${id}/approve`, reason ? { reason } : {}),
  rejectReview: (id: number, reason: string) => call<Review>('POST', `/v1/reviews/${id}/reject`, { reason }),
  withdrawReview: (id: number) => call<Review>('POST', `/v1/reviews/${id}/withdraw`),
  listDecisions: (f: DecisionFilter) => {
    const params = new URLSearchParams();
    for (const [k, v] of Object.entries(f)) if (v !== undefined && v !== '') params.set(k, String(v));
    return call<{ decisions: DecisionSummary[]; enabled: boolean; retentionSeconds: number }>('GET', `/v1/decisions?${params}`);
  },
  getDecision: (id: string) => call<StoredDecision>('GET', `/v1/decisions/${encodeURIComponent(id)}`),
  putOverride: (decision: string, body: { reason: string; outcome?: unknown }) => call<Override>('PUT', `/v1/decisions/${encodeURIComponent(decision)}/override`, body),
  deleteOverride: (decision: string) => call<void>('DELETE', `/v1/decisions/${encodeURIComponent(decision)}/override`),
  analytics: (id: string, f: { version?: number; from?: string }) => {
    const params = new URLSearchParams();
    if (f.version) params.set('version', String(f.version));
    if (f.from) params.set('from', f.from);
    return call<Analytics>('GET', `/v1/policies/${id}/analytics?${params}`);
  },
  replay: (id: string, target: { version: number } | { document: Doc }, standIns?: StandIns) => call<ReplayReport>('POST', `/v1/policies/${id}/replay`, standIns ? { ...target, standIns } : target),
  listRuntimes: () => call<{ runtimes: Runtime[] }>('GET', '/v1/runtimes').then(r => r.runtimes),
  listModels: () => call<{ models: ModelDeclaration[] }>('GET', '/v1/models').then(r => r.models),
  getModel: (name: string) => call<ModelDeclaration>('GET', `/v1/models/${encodeURIComponent(name)}`),
  getModelHealth: (name: string) => call<{ model: string; environments: ModelHealth[] }>('GET', `/v1/models/${encodeURIComponent(name)}/health`).then(r => r.environments),
  listEnvironmentModels: (environment: string) => call<{ environment: string; models: ModelHealth[] }>('GET', `/v1/environments/${encodeURIComponent(environment)}/models`).then(r => r.models),
  putModel: (name: string, body: unknown) => call<ModelDeclaration>('PUT', `/v1/models/${encodeURIComponent(name)}`, body),
  approveModel: (name: string, version: number) => call<ModelDeclaration>('POST', `/v1/models/${encodeURIComponent(name)}/approve-external`, { version }),
  checkModels: (environment: string) => call<{ environment: string; token: string; at: string }>('POST', `/v1/environments/${encodeURIComponent(environment)}/models/check`),
  listProfiles: () => call<{ profiles: Profile[] }>('GET', '/v1/profiles').then(r => r.profiles),
};
