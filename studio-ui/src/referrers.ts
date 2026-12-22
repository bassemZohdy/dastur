// The policies that refer to a policy (ADR-028), in plain words for the
// History tab and the confirmations of a publish and a promotion.
import type { Referrer } from './api';

/** The referrers active in one environment. */
export function referrersIn(list: Referrer[], environment: string): Referrer[] {
  return list.filter(r => r.environment === environment);
}

/**
 * One sentence that names the referrers, the policy they refer to, and says
 * that their decisions can change too. A referrer that depends on the policy
 * only through another policy is marked so. Empty when there are no referrers.
 */
export function referrerSentence(refs: Referrer[], target: string): string {
  if (refs.length === 0) return '';
  const names = refs.map(r => (r.direct ? r.policy : `${r.policy} (through another policy)`));
  const one = refs.length === 1;
  return `${andList(names)} ${one ? 'refers' : 'refer'} to ${target}, so ${one ? 'its decision' : 'their decisions'} can change too.`;
}

// andList joins names as "a", "a and b", or "a, b and c".
function andList(items: string[]): string {
  return items.length <= 1 ? items.join('') : `${items.slice(0, -1).join(', ')} and ${items[items.length - 1]}`;
}
