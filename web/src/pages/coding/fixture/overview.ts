/** Counts the made-up sessions for Home, as the server does it with the real ones. */

import type {
  CodingClaim,
  CodingClaimList,
  CodingCost,
  CodingExtension,
  CodingFilter,
  CodingFinding,
  CodingOverview,
  CodingSession,
  CodingTotals,
} from '../../../api/coding';
import { findingTitle, isOpen, plural, problemOf, PROBLEM_FACTS } from '../words';
import type { FoundCase } from './findings';
import { stepRef } from './sessionBuilder';

const WEEKS = 4;
const CLAIMS_SHOWN = 5;
/** A server that no session used is worth a word after so many sessions. */
const UNUSED_SESSIONS = 10;

const sum = (values: readonly number[]) => values.reduce((total, value) => total + value, 0);

function addCosts(costs: ReadonlyArray<CodingCost | null | undefined>): CodingCost | null {
  const known = costs.flatMap((cost) => cost ?? []);
  if (known.length === 0) return null;
  return {
    usd: sum(known.map(({ usd }) => usd)),
    partial: known.length < costs.length || known.some(({ partial }) => partial),
    prices_from: known[0].prices_from,
  };
}

const tokensOf = ({ tokens }: CodingSession) =>
  tokens.input + tokens.cache_write + tokens.cache_read + tokens.output;
const withProblems = (sessions: readonly CodingSession[]) =>
  sessions.filter((session) => problemOf(session) !== undefined).length;

function totalsOf(sessions: readonly CodingSession[]): CodingTotals {
  return {
    sessions: sessions.length,
    with_problems: withProblems(sessions),
    active_ms: sum(sessions.map(({ length_ms }) => length_ms)),
    tokens: sum(sessions.map(tokensOf)),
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

const addDays = (date: Date, days: number) =>
  new Date(date.getFullYear(), date.getMonth(), date.getDate() + days);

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
  const tomorrow = addDays(new Date(now), 1);
  const length = from ? tomorrow.getTime() - Date.parse(from) : 0;
  const before = from
    ? known.filter(
        ({ last_activity_at }) =>
          last_activity_at < from && Date.parse(last_activity_at) >= Date.parse(from) - length
      )
    : [];

  return {
    done: {
      sessions: chosen.length,
      active_ms: totalsOf(chosen).active_ms,
      by_agent: groupBy(chosen, ({ agent }) => agent).map(([, group]) => ({
        agent: group[0].agent,
        ...totalsOf(group),
      })),
      by_project: groupBy(chosen, ({ repository }) => repository.id).map(([id, group]) => ({
        id,
        name: group[0].repository.name,
        ...totalsOf(group),
      })),
      by_model: groupBy(chosen, ({ models }) => models[0]).map(([model, group]) => {
        const { estimated_cost, sessions: count, tokens } = totalsOf(group);
        const uses = sessions.filter(({ models }) => models.includes(model));
        const first_seen_at = uses.map(({ started_at }) => started_at).sort()[0];
        return {
          model,
          sessions: count,
          tokens,
          estimated_cost,
          first_seen_at,
        };
      }),
      by_day: groupBy(chosen, ({ last_activity_at }) => dayOf(last_activity_at))
        .map(([day, group]) => ({ day, ...totalsOf(group) }))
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
      })
        .filter((group) => group.sessions > 0)
        .sort((a, b) => b.sessions - a.sessions),
    },
    spent: {
      tokens: sum(chosen.map(tokensOf)),
      estimated_cost: addCosts(chosen.map(({ estimated_cost }) => estimated_cost)),
      sessions_without_tokens: chosen.filter((session) => tokensOf(session) === 0).length,
    },
    ...(before.length > 0 ? { previous: totalsOf(before) } : {}),
    weeks: Array.from({ length: WEEKS }, (_, index) => {
      const start = addDays(tomorrow, -7 * (WEEKS - index)).toISOString();
      const end = addDays(tomorrow, -7 * (WEEKS - index - 1)).toISOString();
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

export function listClaims(
  findings: readonly CodingFinding[],
  extensions: readonly CodingExtension[],
  cases: ReadonlyMap<string, readonly FoundCase[]>
): CodingClaimList {
  const claims: CodingClaim[] = [
    ...findings
      .filter((finding) => finding.kind !== 'not_seen_again' && isOpen(finding))
      .map(
        (finding): CodingClaim => ({
          id: `claim-${finding.id}`,
          kind: finding.kind,
          says: `${findingTitle(finding)}.`,
          scope: 'project',
          repository: finding.repository,
          seen: {
            times: cases.get(finding.id)?.length ?? finding.session_count,
            sessions: finding.session_count,
          },
          last_seen_at: finding.last_seen_at,
          still_true: 'unknown',
          proof: (cases.get(finding.id) ?? [])
            .slice(-3)
            .reverse()
            .map(({ step }) => stepRef(step)),
          ...(finding.change ? { change: finding.change.text, where: finding.change.put_in } : {}),
          finding_id: finding.id,
        })
      ),
    ...extensions
      .filter(
        ({ kind, listed_sessions, uses }) =>
          kind === 'mcp_server' && uses === 0 && listed_sessions >= UNUSED_SESSIONS
      )
      .map(
        ({ listed_sessions, name }): CodingClaim => ({
          id: `claim-unused-${name}`,
          kind: 'unused_server',
          says: `The MCP server ${name} was loaded in ${plural(listed_sessions, 'session')} and used in none.`,
          scope: 'setup',
          seen: {
            times: listed_sessions,
            sessions: listed_sessions,
            of_sessions: listed_sessions,
          },
          still_true: 'yes',
          proof: [],
          change: `Take the server \`${name}\` out of your setup, or load it only in the projects that need it.`,
          where: 'the MCP settings of your agent',
        })
      ),
  ];
  return { claims, total: claims.length };
}
