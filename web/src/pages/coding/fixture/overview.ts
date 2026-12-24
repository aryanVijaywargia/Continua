/** Counts the made-up sessions for Home, as the server does it with the real ones. */

import type {
  CodingClaim,
  CodingClaimList,
  CodingClaimsQuery,
  CodingCost,
  CodingFilter,
  CodingFinding,
  CodingOverview,
  CodingSession,
  CodingStep,
  CodingTokens,
  CodingTotals,
} from '../../../api/coding';
import { AGENT_NAMES, allTokens, isOpen, plural, problemOf, PROBLEM_FACTS } from '../words';
import type { FoundCase } from './findings';
import { LISTED_EXTENSIONS } from './plans';
import { stepRef, type BuiltSession } from './sessionBuilder';

/** The id of a claim is that of its finding with this before it. */
export const CLAIM_PREFIX = 'claim_';

const WEEKS = 4;
const DAY_MS = 24 * 3_600_000;
const WEEK_MS = 7 * DAY_MS;
/** Something that no session used is worth a word after so many sessions. */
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

/** The same hours, so many whole days earlier that both times do not overlap. */
function daysBefore(from: string, to: string) {
  const days = Math.ceil((Date.parse(to) - Date.parse(from)) / DAY_MS);
  const earlier = (time: string) => {
    const date = new Date(time);
    date.setDate(date.getDate() - days);
    return date.toISOString();
  };
  return { from: earlier(from), to: earlier(to) };
}

type Spent = CodingOverview['spent'];

/** Which part of the tokens and of the cost each purpose has in the sample. */
const PURPOSES: ReadonlyArray<[Spent['by_purpose'][number]['purpose'], number, number]> = [
  ['history', 0.71, 0.38],
  ['setup', 0.15, 0.11],
  ['lost_cache', 0.02, 0.09],
  ['new_text', 0.04, 0.16],
  ['output', 0.01, 0.12],
  ['subagents', 0.07, 0.14],
];

function spentOn(
  sessions: readonly CodingSession[]
): Pick<Spent, 'by_purpose' | 'long_conversations'> {
  const tokens = allTokens(addTokens(sessions.map((session) => session.tokens)));
  const usd = addCosts(sessions.map(({ estimated_cost }) => estimated_cost))?.usd;
  const part = (ofTokens: number, ofCost: number) => ({
    tokens: Math.round(tokens * ofTokens),
    ...(usd === undefined ? {} : { usd: usd * ofCost }),
  });
  return {
    by_purpose: PURPOSES.map(([purpose, ofTokens, ofCost]) => ({
      purpose,
      spent: part(ofTokens, ofCost),
    })),
    long_conversations: part(0.44, 0.31),
  };
}

export function writeOverview({
  matches,
  now,
  query,
  sessions,
}: {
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
  const before = from ? daysBefore(from, to ?? new Date(now).toISOString()) : undefined;
  const past = before ? inTime(before.from, before.to) : [];
  const firstUses = [...new Set(known.flatMap(({ models }) => models))]
    .map((model) => ({
      model,
      first_seen_at: known
        .filter(({ models }) => models.includes(model))
        .map(({ started_at }) => started_at)
        .sort()[0],
    }))
    .sort((a, b) => a.first_seen_at.localeCompare(b.first_seen_at));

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
      by_model: groupBy(chosen, ({ models }) => models[0]).map(([model, group]) => ({
        model,
        first_seen_at: firstUses.find((use) => use.model === model)!.first_seen_at,
        totals: { ...totalsOf(group), active_ms: 0 },
      })),
      by_day: groupBy(chosen, ({ last_activity_at }) => dayOf(last_activity_at))
        .map(([day, group]) => ({
          day,
          totals: totalsOf(group),
          last_sessions: group.length,
          last_with_problems: withProblems(group),
        }))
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
      ...spentOn(chosen),
    },
    ...(before && past.length > 0 ? { previous: { ...before, ...totalsOf(past) } } : {}),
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
        new_models: firstUses.filter(
          ({ first_seen_at }) => first_seen_at >= start && first_seen_at < end
        ),
      };
    }),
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
    id: CLAIM_PREFIX + id,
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
    can_add: change !== undefined,
    ...(kind === 'repeated' ? { can_write: true } : {}),
    finding_id: id,
  };
}

/** The kind and the name of what a session lists, such as `Skill:kit:poster` or `mcp:docs`. */
export function extensionOf(key: string): NonNullable<CodingClaim['extension']> {
  const name = key.slice(key.indexOf(':') + 1);
  return { kind: key.startsWith('Skill:') ? 'skill' : 'mcp_server', name };
}

export const isUseOf = (
  { kind, name }: NonNullable<CodingClaim['extension']>,
  step: CodingStep
): boolean =>
  kind === 'skill'
    ? step.name === 'Skill' && step.title === name
    : step.name.startsWith(`mcp__${name}__`);

/** The skills and MCP servers that an agent had in many sessions and never used. */
function unusedExtensions(sessions: readonly BuiltSession[]): CodingClaim[] {
  return groupBy(
    sessions.map(({ session }) => session),
    ({ agent }) => agent
  ).flatMap(([, group]) => {
    const { agent } = group[0];
    if (group.length < UNUSED_SESSIONS) return [];
    const steps = sessions.flatMap((built) => (built.session.agent === agent ? built.steps : []));
    const times = group.map(({ started_at }) => started_at).sort();
    const newest = group.reduce((a, b) => (a.started_at > b.started_at ? a : b));
    return (
      LISTED_EXTENSIONS[agent]
        .map(extensionOf)
        // Of a plugin only the whole can go, and that is a part of Clean up.
        .filter(({ name }) => !name.includes(':'))
        .filter((extension) => !steps.some((step) => isUseOf(extension, step)))
        .map((extension): CodingClaim => {
          const { kind, name } = extension;
          const what = `${kind === 'skill' ? 'skill' : 'MCP server'} \`${name}\``;
          return {
            id: `${CLAIM_PREFIX}unused-${agent}-${kind}-${name}`,
            kind: 'unused_extension',
            says: `The ${what} was there in ${plural(group.length, 'session')}, and no ${AGENT_NAMES[agent]} session used it.`,
            agent,
            scope: 'setup',
            extension,
            times: group.length,
            sessions: group.length,
            of_sessions: group.length,
            first_seen_at: times[0],
            last_seen_at: times.at(-1)!,
            still_true: 'yes',
            proof: [{ session_id: newest.id, at: newest.started_at }],
            next: 'Ask the user whether they still need it.',
            change: `Switch off the ${what}, unless you still need it.`,
            can_add: false,
          };
        })
    );
  });
}

/** An agent that said more than one time that the tests pass, and no test run showed it. */
function saidPassed(sessions: readonly BuiltSession[]): CodingClaim[] {
  return groupBy(
    sessions.map(({ session }) => session),
    ({ agent, repository }) => `${agent} ${repository.id}`
  ).flatMap(([, group]) => {
    const cases = group
      .flatMap(({ facts, last_activity_at }) =>
        facts.flatMap(({ kind, shown, step }) =>
          kind === 'said_passed' && step ? [{ at: last_activity_at, shown, step }] : []
        )
      )
      .sort((a, b) => b.at.localeCompare(a.at));
    if (cases.length < 2) return [];
    const [{ agent, repository }] = group;
    const showed = (
      [
        ['failed', 'the last run had failed'],
        ['no_tests', 'the last run had no test in it'],
        ['not_run', 'no test ran at all'],
      ] as const
    ).flatMap(([kind, what]) => {
      const count = cases.filter(({ shown }) => shown === kind).length;
      return count > 0 ? [`${what} (${plural(count, 'time')})`] : [];
    });
    const of_sessions = cases.length + 3;
    return [
      {
        id: `${CLAIM_PREFIX}said-${agent}-${repository.id}`,
        kind: 'said_passed',
        says: `The agent said in ${of_sessions} sessions that the tests pass, and in ${cases.length} of them no test run showed it: ${showed.join(', ')}.`,
        agent,
        scope: 'project',
        repository,
        times: cases.length,
        sessions: cases.length,
        of_sessions,
        first_seen_at: cases.at(-1)!.at,
        last_seen_at: cases[0].at,
        still_true: 'unknown',
        proof: cases.slice(0, 3).map(({ at, step }) => ({ session_id: step.session_id, step, at })),
        next: 'Run the tests after your last change, and read the result before you say that they pass. If you did not run them, say so.',
        change:
          'Before you say that the tests pass, run them after your last change and quote the line that shows the result. If you did not run them, or one failed, say so.',
        where: agent === 'claude_code' ? 'CLAUDE.md' : 'AGENTS.md',
        can_add: true,
      },
    ];
  });
}

/** The project whose long conversations took a large part of what it cost. */
function longSessions(sessions: readonly BuiltSession[]): CodingClaim[] {
  const largest = groupBy(
    sessions.map(({ session }) => session).filter(({ estimated_cost }) => estimated_cost),
    ({ agent, repository }) => `${agent} ${repository.id}`
  )[0]?.[1];
  if (!largest) return [];
  const byCost = [...largest].sort((a, b) => b.estimated_cost!.usd - a.estimated_cost!.usd);
  const cases = byCost
    .slice(0, 4)
    .sort((a, b) => b.last_activity_at.localeCompare(a.last_activity_at));
  if (cases.length < 3) return [];
  const [{ agent, repository }] = cases;
  const usd = addCosts(largest.map(({ estimated_cost }) => estimated_cost))!.usd;
  const took = 0.34 * usd;
  return [
    {
      id: `${CLAIM_PREFIX}long-${agent}-${repository.id}`,
      kind: 'long_sessions',
      says: `${cases.length} of ${largest.length} sessions went on past 200,000 tokens, where each answer reads the whole conversation again. These answers took 34% of the estimated cost ($${took.toFixed(2)} of $${usd.toFixed(2)}).`,
      agent,
      scope: 'project',
      repository,
      times: cases.length,
      sessions: cases.length,
      of_sessions: largest.length,
      first_seen_at: cases.at(-1)!.last_activity_at,
      last_seen_at: cases[0].last_activity_at,
      still_true: 'yes',
      proof: cases
        .slice(0, 3)
        .map(({ id, last_activity_at }) => ({ session_id: id, at: last_activity_at })),
      next: 'When the user begins a new task in a long conversation, suggest a new session and write a short summary for it.',
      change:
        'When a new task begins in a long conversation, suggest a new session, and write a short summary of what it needs to know.',
      where: agent === 'claude_code' ? 'CLAUDE.md' : 'AGENTS.md',
      can_add: true,
    },
  ];
}

/** The most useful first, as the server has them. */
const KINDS = ['worked_instead', 'unmarked_failures', 'repeated'] as const;

/** One claim for each change, with the others of the same change inside. */
function grouped(claims: readonly CodingClaim[]): CodingClaim[] {
  const groups = new Map<string, CodingClaim[]>();
  for (const claim of claims) {
    const { agent, change, id, kind, repository } = claim;
    const same = kind === 'unused_extension' ? kind : kind === 'repeated' ? id : (change ?? id);
    const key = [agent, repository?.id, same].join(' ');
    groups.set(key, [...(groups.get(key) ?? []), claim]);
  }
  return [...groups.values()].map(([first, ...others]) =>
    others.length === 0
      ? first
      : {
          ...first,
          same_change: others.map(({ extension, finding_id, id, says }) => ({
            id,
            about: extension?.name ?? says,
            finding_id,
            extension,
          })),
        }
  );
}

export function listClaims(
  sessions: readonly BuiltSession[],
  findings: readonly CodingFinding[],
  cases: ReadonlyMap<string, readonly FoundCase[]>,
  decisionOf: (claim: CodingClaim) => CodingClaim['decision'],
  { decided = false, grouped: together = false }: CodingClaimsQuery
): CodingClaimList {
  const withDecision = (claim: CodingClaim) => ({ ...claim, decision: decisionOf(claim) });
  const said = [...saidPassed(sessions), ...longSessions(sessions)].map(withDecision);
  const unused = unusedExtensions(sessions).map(withDecision);
  const isDone = ({ decision }: CodingClaim) => decision !== undefined && decision.state !== 'open';
  const waiting = [
    ...KINDS.flatMap((kind) =>
      findings
        .filter((finding) => finding.kind === kind && isOpen(finding))
        .map((finding) => claimOfFinding(finding, cases.get(finding.id) ?? [], sessions))
    ),
    ...[...said, ...unused].filter((claim) => !isDone(claim)),
  ];
  const flat = decided ? [...said, ...unused].filter(isDone) : waiting;
  const claims = together ? grouped(flat) : flat;
  return { claims, total: claims.length, outdated: false };
}
