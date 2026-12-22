/** Counts the made-up sessions for Home, as the server does it with the real ones. */

import type {
  CodingClaim,
  CodingClaimList,
  CodingCost,
  CodingFilter,
  CodingFinding,
  CodingOverview,
  CodingSession,
  CodingTokens,
  CodingTotals,
} from '../../../api/coding';
import { allTokens, isOpen, plural, problemOf, PROBLEM_FACTS } from '../words';
import type { FoundCase } from './findings';
import { LISTED_EXTENSIONS } from './plans';
import { stepRef, type BuiltSession } from './sessionBuilder';

const WEEKS = 4;
const WEEK_MS = 7 * 24 * 3_600_000;
const CLAIMS_SHOWN = 5;
/** A server that no session used is worth a word after so many sessions. */
const UNUSED_SESSIONS = 10;

const sum = (values: readonly number[]) => values.reduce((total, value) => total + value, 0);

function addCosts(costs: ReadonlyArray<CodingCost | undefined>): CodingCost | undefined {
  const known = costs.flatMap((cost) => cost ?? []);
  if (known.length === 0) return undefined;
  return {
    usd: sum(known.map(({ usd }) => usd)),
    partial: known.length < costs.length || known.some(({ partial }) => partial),
    prices_from: known[0].prices_from,
  };
}

const addTokens = (all: readonly CodingTokens[]): CodingTokens => ({
  input: sum(all.map(({ input }) => input)),
  cache_write: sum(all.map(({ cache_write }) => cache_write)),
  cache_read: sum(all.map(({ cache_read }) => cache_read)),
  output: sum(all.map(({ output }) => output)),
});
const withProblems = (sessions: readonly CodingSession[]) =>
  sessions.filter((session) => problemOf(session) !== undefined).length;

function totalsOf(sessions: readonly CodingSession[]): CodingTotals {
  return {
    sessions: sessions.length,
    with_problems: withProblems(sessions),
    active_ms: sum(sessions.map(({ length_ms }) => length_ms)),
    tokens: addTokens(sessions.map(({ tokens }) => tokens)),
    estimated_cost: addCosts(sessions.map(({ estimated_cost }) => estimated_cost)),
  };
}

/** The sessions of each value, the value with the most sessions first. */
function groupBy(sessions: readonly CodingSession[], key: (session: CodingSession) => string) {
  const groups = new Map<string, CodingSession[]>();
  for (const session of sessions) {
    groups.set(key(session), [...(groups.get(key(session)) ?? []), session]);
  }
  return [...groups].sort(([, a], [, b]) => b.length - a.length);
}

function dayOf(time: string): string {
  const date = new Date(time);
  const two = (value: number) => String(value).padStart(2, '0');
  return `${date.getFullYear()}-${two(date.getMonth() + 1)}-${two(date.getDate())}`;
}

export function writeOverview({
  claims,
  matches,
  now,
  query,
  sessions,
}: {
  claims: CodingClaimList;
  matches: (session: CodingSession, query: CodingFilter) => boolean;
  now: number;
  query: CodingFilter;
  sessions: readonly CodingSession[];
}): CodingOverview {
  const { from, to, ...who } = query;
  const known = sessions.filter((session) => matches(session, who));
  const inTime = (start: string | undefined, end: string | undefined) =>
    known.filter((session) => matches(session, { from: start, to: end }));
  const chosen = inTime(from, to);
  const length = from ? now - Date.parse(from) : 0;
  const before = from
    ? known.filter(
        ({ last_activity_at }) =>
          last_activity_at < from && Date.parse(last_activity_at) >= Date.parse(from) - length
      )
    : [];

  return {
    done: {
      total: totalsOf(chosen),
      by_agent: groupBy(chosen, ({ agent }) => agent).map(([, group]) => ({
        agent: group[0].agent,
        totals: totalsOf(group),
      })),
      by_project: groupBy(chosen, ({ repository }) => repository.id).map(([, group]) => ({
        repository: group[0].repository,
        totals: totalsOf(group),
      })),
      by_model: groupBy(chosen, ({ models }) => models[0]).map(([model, group]) => {
        const uses = known.filter(({ models }) => models.includes(model));
        return {
          model,
          first_seen_at: uses.map(({ started_at }) => started_at).sort()[0],
          totals: { ...totalsOf(group), active_ms: 0 },
        };
      }),
      by_day: groupBy(chosen, ({ last_activity_at }) => dayOf(last_activity_at))
        .map(([day, group]) => ({ day, totals: totalsOf(group) }))
        .sort((a, b) => a.day.localeCompare(b.day)),
    },
    wrong: {
      sessions: withProblems(chosen),
      kinds: PROBLEM_FACTS.map((kind) => {
        const facts = chosen.flatMap((session) =>
          session.facts.filter((fact) => fact.kind === kind)
        );
        return {
          kind,
          sessions: facts.length,
          times: sum(facts.map(({ count = 1 }) => count)),
        };
      }).filter((group) => group.sessions > 0),
    },
    spent: {
      tokens: addTokens(chosen.map(({ tokens }) => tokens)),
      sessions_without_tokens: chosen.filter(({ tokens }) => allTokens(tokens) === 0).length,
    },
    ...(before.length > 0 ? { previous: totalsOf(before) } : {}),
    weeks: Array.from({ length: WEEKS }, (_, index) => {
      const start = new Date(now - WEEK_MS * (WEEKS - index)).toISOString();
      const end = new Date(now - WEEK_MS * (WEEKS - index - 1)).toISOString();
      const week = known.filter(
        ({ last_activity_at }) => last_activity_at >= start && last_activity_at < end
      );
      return {
        from: start,
        to: end,
        sessions: week.length,
        with_problems: withProblems(week),
      };
    }),
    claims: claims.claims.slice(0, CLAIMS_SHOWN),
    claim_total: claims.total,
    not_covered: [
      'Sessions in the cloud and on other computers.',
      'Sessions that the agents deleted before Continua read them.',
    ],
    read_up_to: new Date(now).toISOString(),
  };
}

/** The numbers of a finding as the server says them, with the commands in backticks. */
function saysOf(finding: CodingFinding): string {
  const { repeated, unmarked_failures, worked_instead } = finding;
  if (worked_instead) {
    const { failed_command, failed_sessions, worked_command, worked_sessions } = worked_instead;
    return `\`${failed_command}\` failed in ${plural(failed_sessions, 'session')}. In ${worked_sessions} of them, \`${worked_command}\` worked soon after it.`;
  }
  if (unmarked_failures) {
    const { check, failed, unmarked } = unmarked_failures;
    return `\`${check}\` failed ${plural(failed, 'time')}, and the shell reported no error for ${unmarked} of them.`;
  }
  const commands = (repeated?.commands ?? []).map((command) => `\`${command}\``);
  return `The same ${commands.length} commands ran in a row ${plural(repeated?.times ?? 0, 'time')}, in ${plural(finding.session_count, 'session')}: ${commands.join(', ')}.`;
}

function claimOfFinding(
  finding: CodingFinding,
  cases: readonly FoundCase[],
  sessions: readonly BuiltSession[]
): CodingClaim {
  const { agent, change, first_seen_at, id, kind, last_seen_at, repository } = finding;
  return {
    id: `claim-${id}`,
    kind,
    says: saysOf(finding),
    agent,
    scope: 'project',
    repository,
    times: cases.length,
    sessions: finding.session_count,
    of_sessions: sessions.filter(
      ({ session }) => session.agent === agent && session.repository.id === repository.id
    ).length,
    first_seen_at,
    last_seen_at,
    still_true: 'unknown',
    proof: cases
      .slice(-3)
      .reverse()
      .map(({ step }) => ({
        session_id: step.session_id,
        step: stepRef(step),
        at: step.started_at,
      })),
    next: change?.text ?? 'Offer the user to make a skill or a script from it.',
    ...(change ? { change: change.text, where: change.put_in } : {}),
    finding_id: id,
  };
}

/** The MCP servers that an agent had in many sessions and never used. */
function unusedServers(sessions: readonly BuiltSession[]): CodingClaim[] {
  return groupBy(
    sessions.map(({ session }) => session),
    ({ agent }) => agent
  ).flatMap(([, group]) => {
    const { agent } = group[0];
    const names = LISTED_EXTENSIONS[agent].flatMap((key) => {
      const [kind, name] = key.split(':');
      return kind === 'Skill' ? [] : name;
    });
    const steps = sessions.flatMap((built) => (built.session.agent === agent ? built.steps : []));
    const times = group.map(({ started_at }) => started_at).sort();
    const newest = group.reduce((a, b) => (a.started_at > b.started_at ? a : b));
    if (group.length < UNUSED_SESSIONS) return [];
    return names
      .filter((name) => !steps.some((step) => step.name.startsWith(`mcp__${name}__`)))
      .map(
        (name): CodingClaim => ({
          id: `claim-unused-${agent}-${name}`,
          kind: 'unused_extension',
          says: `The MCP server \`${name}\` was there in ${plural(group.length, 'session')}, and no session used it.`,
          agent,
          scope: 'setup',
          times: group.length,
          sessions: group.length,
          of_sessions: group.length,
          first_seen_at: times[0],
          last_seen_at: times.at(-1)!,
          still_true: 'yes',
          proof: [{ session_id: newest.id, at: newest.started_at }],
          next: 'Ask the user whether they still need it.',
          change: `Switch off the MCP server \`${name}\`, unless you still need it.`,
        })
      );
  });
}

export function listClaims(
  sessions: readonly BuiltSession[],
  findings: readonly CodingFinding[],
  cases: ReadonlyMap<string, readonly FoundCase[]>
): CodingClaimList {
  const claims = [
    ...findings
      .filter((finding) => finding.kind !== 'not_seen_again' && isOpen(finding))
      .map((finding) => claimOfFinding(finding, cases.get(finding.id) ?? [], sessions)),
    ...unusedServers(sessions),
  ];
  return { claims, total: claims.length };
}
