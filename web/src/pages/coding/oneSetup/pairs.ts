/** Which of two sides says more, and what stays that contradicts a pick. */

import type {
  CodingRulePair,
  CodingSharedChoices,
  CodingSharedPlan,
  CodingSharedRule,
  CodingSharedSetup,
} from '../../../api/coding';
import { plural } from '../words';

export type Side = 'claude' | 'shared';

/** So much longer is a rule that it can ask for something more. */
const MORE_WORDS = 4;
const MORE_SHARE = 1.25;

/** Agents don’t follow a comment. */
const withoutComments = (text: string) => text.replace(/<!--[\s\S]*?-->/g, ' ');

const wordsIn = (rules: readonly CodingSharedRule[]) =>
  rules.reduce(
    (sum, { text }) => sum + (withoutComments(text).match(/[\p{L}\p{N}][^\s]*/gu)?.length ?? 0),
    0
  );

/** The rules of a side, in the order of the file. */
export const rulesOf = (
  pair: CodingRulePair,
  side: Side,
  rules: readonly CodingSharedRule[]
): CodingSharedRule[] => rules.filter(({ id }) => pair[side].includes(id));

/**
 * The side that says more, when the other one would lose something. An agent can miss it, so a much longer rule counts
 * too. Of two sides that contradict each other, one has to go anyway.
 */
export function sayingMore(
  pair: CodingRulePair,
  rules: readonly CodingSharedRule[]
): { side: Side | 'both'; isSure: boolean } | undefined {
  if (pair.found === 'against') return undefined;
  if (pair.more) return { side: pair.more, isSure: true };
  const claude = wordsIn(rulesOf(pair, 'claude', rules));
  const shared = wordsIn(rulesOf(pair, 'shared', rules));
  const least = Math.min(claude, shared);
  if (Math.abs(claude - shared) < MORE_WORDS || Math.max(claude, shared) < least * MORE_SHARE) {
    return undefined;
  }
  return { side: claude > shared ? 'claude' : 'shared', isSure: false };
}

/** So many of a long list a warning names. */
const NAMED = 3;

const LONGEST = 140;
const quoted = (text = '') => {
  const plain = withoutComments(text)
    .replace(/^\s*(?:[-*+]|\d+[.)])\s+/, '')
    .replace(/\s+/g, ' ');
  return `“${plain.length > LONGEST ? `${plain.slice(0, LONGEST).trimEnd()}…` : plain}”`;
};

/** Whether a rule goes that says something else than the one that the person picked. */
export const hasDecided = (
  { picks }: CodingSharedChoices,
  { pairs = [] }: CodingSharedSetup
): boolean =>
  pairs.some(({ found, id }) => found !== 'same' && picks?.[id] && picks[id] !== 'both');

/** What the person should know about their picks before they save. */
export function warningsOf(
  { picks }: CodingSharedChoices,
  { against, alike, repeated }: CodingSharedPlan,
  { claude_file, pairs = [], rules = [] }: CodingSharedSetup
): string[] {
  const ruleOf = (id: string) => rules.find((rule) => rule.id === id);
  const warnings = against.map(({ other, picked }) => {
    const rule = ruleOf(other);
    return `${rule?.in_claude ? claude_file : 'AGENTS.md'} has one more rule that does not fit the one you picked: ${quoted(rule?.text)} It stays, beside ${quoted(ruleOf(picked)?.text)} Take one of them out of the file first, or your agents get both.`;
  });
  for (const { compared, other } of alike) {
    const rule = ruleOf(other);
    warnings.push(
      `${rule?.in_claude ? claude_file : 'AGENTS.md'} has a rule that stays: ${quoted(rule?.text)} It has nearly the same words as ${quoted(ruleOf(compared)?.text)} Look if it still fits what you picked.`
    );
  }
  if (repeated.length > 0) {
    const isOne = repeated.length === 1;
    const named = repeated.slice(0, NAMED).map((id) => quoted(ruleOf(id)?.text));
    const rest = repeated.length > NAMED ? `, and ${repeated.length - NAMED} more` : '';
    warnings.push(
      `${plural(repeated.length, 'more rule')} ${isOne ? 'stays and says' : 'stay and say'} the same as one that you picked: ${named.join(', ')}${rest}. Nothing is lost, but your agents read it twice.`
    );
  }
  const less = pairs.filter((pair) => {
    const more = sayingMore(pair, rules);
    const pick = picks?.[pair.id];
    return more && (pick === 'claude' || pick === 'shared') && pick !== more.side;
  }).length;
  if (less > 0) {
    warnings.push(
      `${less === 1 ? 'One rule that you picked leaves' : `${less} rules that you picked leave`} out something that the other one says, or ${less === 1 ? 'is' : 'are'} much shorter. What only the other one says is gone after it. ${less === 1 ? 'It is' : 'They are'} marked in the list.`
    );
  }
  return warnings;
}
