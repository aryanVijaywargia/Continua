/**
 * The charts of the made-up sessions. As on the server, a session is in each slot in which it
 * worked, so one that goes over midnight is on both days. Its tokens are all where it began.
 */

import type {
  CodingActivity,
  CodingActivityQuery,
  CodingActivitySeries,
  CodingActivitySplit,
  CodingActivityStep,
  CodingActivityValues,
  CodingHours,
  CodingSession,
} from '../../../api/coding';
import { allTokens, isProblemFact, problemOf } from '../words';

const HOURS = 24;
const WEEKDAYS = 7;

const addDays = (date: Date, days: number) =>
  new Date(date.getFullYear(), date.getMonth(), date.getDate() + days);
const sum = (values: readonly number[]) => values.reduce((total, value) => total + value, 0);
const withProblems = (sessions: readonly CodingSession[]) =>
  sessions.filter((session) => problemOf(session) !== undefined).length;
const costOf = ({ estimated_cost }: CodingSession) => estimated_cost?.usd ?? 0;

function slotsOf(step: CodingActivityStep, from: Date, to: Date): CodingActivity['slots'] {
  const starts: Date[] = [];
  if (step === 'week') {
    for (let start = addDays(to, -WEEKDAYS); ; start = addDays(start, -WEEKDAYS)) {
      starts.unshift(start > from ? start : from);
      if (start <= from) break;
    }
  } else {
    let start = from;
    while (start < to) {
      starts.push(start);
      start =
        step === 'day'
          ? addDays(start, 1)
          : new Date(start.getFullYear(), start.getMonth(), start.getDate(), start.getHours() + 1);
    }
  }
  return starts.map((start, index) => ({
    from: start.toISOString(),
    to: (starts[index + 1] ?? to).toISOString(),
  }));
}

/** What a series is about, the main one first. */
function aboutOf(split: CodingActivitySplit, session: CodingSession) {
  switch (split) {
    case 'project':
      return [{ repository: session.repository }];
    case 'agent':
      return [{ agent: session.agent }];
    case 'model':
      return session.models.slice(0, 1).map((model) => ({ model }));
    case 'problem':
      return session.facts.flatMap(({ kind }) => (isProblemFact(kind) ? [{ problem: kind }] : []));
  }
}

/** The same limits as those of the list that a column opens. */
const isIn = (
  { from, to }: CodingActivity['slots'][number],
  { last_activity_at, started_at }: CodingSession
) => last_activity_at >= from && started_at < to;

/** `sessions` are those that match the filters of the query. */
export function drawActivity(
  sessions: readonly CodingSession[],
  { from, split, step, time_zone, to }: CodingActivityQuery,
  now: number
): CodingActivity {
  const oldestFirst = [...sessions].sort((a, b) => a.started_at.localeCompare(b.started_at));
  const start = from ?? oldestFirst[0]?.started_at;
  const slots = start
    ? slotsOf(step, new Date(start), to ? new Date(to) : addDays(new Date(now), 1))
    : [];
  const valuesOf = (group: readonly CodingSession[]): CodingActivityValues => {
    const there = slots.map((slot) => group.filter((session) => isIn(slot, session)));
    const begun = slots.map((_, index) =>
      there[index].filter((session) => index === 0 || !isIn(slots[index - 1], session))
    );
    return {
      sessions: there.map((sessions) => sessions.length),
      with_problems: there.map(withProblems),
      tokens: begun.map((sessions) => sum(sessions.map(({ tokens }) => allTokens(tokens)))),
      estimated_cost_usd: begun.map((sessions) => sum(sessions.map(costOf))),
    };
  };

  interface Group {
    about: Partial<CodingActivitySeries>;
    all: CodingSession[];
    main: CodingSession[];
  }
  const groups = new Map<string, Group>();
  for (const session of split ? oldestFirst : []) {
    aboutOf(split!, session).forEach((about, place) => {
      const key = JSON.stringify(about);
      const group: Group = groups.get(key) ?? { about, all: [], main: [] };
      group.all.push(session);
      if (place === 0) group.main.push(session);
      groups.set(key, group);
    });
  }
  const firstUses = new Map<string, string>();
  for (const { models, started_at } of oldestFirst) {
    for (const model of models) if (!firstUses.has(model)) firstUses.set(model, started_at);
  }

  return {
    step,
    ...(split ? { split } : {}),
    time_zone,
    cost_is_partial: sessions.some(
      ({ estimated_cost }) => !estimated_cost || estimated_cost.partial
    ),
    slots,
    values: valuesOf(oldestFirst),
    series: [...groups.values()]
      .map(({ about, all, main }): CodingActivitySeries => {
        const stacked = valuesOf(main);
        return {
          ...about,
          total: {
            sessions: all.length,
            with_problems: withProblems(all),
            tokens: sum(all.map(({ tokens }) => allTokens(tokens))),
            estimated_cost_usd: sum(all.map(costOf)),
          },
          values: valuesOf(all),
          stacked_sessions: stacked.sessions,
          stacked_with_problems: stacked.with_problems,
        };
      })
      .sort((a, b) => b.total.sessions - a.total.sessions),
    new_models: [...firstUses].map(([model, first_seen_at]) => ({ model, first_seen_at })),
  };
}

export function countHours(sessions: readonly CodingSession[], timeZone: string): CodingHours {
  const perHour = Array.from({ length: WEEKDAYS }, () =>
    Array.from({ length: HOURS }, (): CodingSession[] => [])
  );
  for (const session of sessions) {
    const time = new Date(session.started_at);
    // JavaScript counts from Sunday.
    perHour[(time.getDay() + 6) % WEEKDAYS][time.getHours()].push(session);
  }
  return {
    time_zone: timeZone,
    days: perHour.map((hours, index) => ({
      weekday: index + 1,
      sessions: hours.map((own) => own.length),
      with_problems: hours.map(withProblems),
    })),
  };
}
