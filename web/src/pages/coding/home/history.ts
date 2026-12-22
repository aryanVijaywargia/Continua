/** The weeks before today, for the line of the weeks and the map of the days. */

import type { CodingActivity, CodingFinding } from '../../../api/coding';
import type { HeatCell } from '../charts/HeatMaps';
import type { ChartMark } from '../charts/StackedChart';
import type { WeekMark, WeekPoint } from '../charts/WeekLine';
import { sessionsPath, timeText } from '../sessionsSearch';
import { dayText, findingTitle, modelName, plural } from '../words';

const WEEK = 7;
const WEEK_MS = WEEK * 24 * 3_600_000;

/** The start of a day, so many days before today. The same text until midnight. */
export const daysAgo = (days: number, now = new Date()) =>
  new Date(now.getFullYear(), now.getMonth(), now.getDate() - days).toISOString();

/** The Monday that begins the first of so many weeks. The last one is this week. */
export const mondayAgo = (weeks: number, now = new Date()) =>
  daysAgo(((now.getDay() + 6) % WEEK) + WEEK * (weeks - 1), now);

/** The first slot in which an agent worked, or -1. */
export const firstSlot = ({ values }: CodingActivity) =>
  values.sessions.findIndex((sessions) => sessions > 0);

/** Something that can have changed how well the agents work. */
export interface Happening {
  at: number;
  text: string;
}

/**
 * The first uses of a model, the last one at the end. In the first week that Continua knows, every
 * model would be a new one.
 */
export function newModels(activity: CodingActivity | undefined): CodingActivity['new_models'] {
  const first = activity?.slots[firstSlot(activity)];
  if (!activity || !first) return [];
  return activity.new_models
    .filter(({ first_seen_at }) => Date.parse(first_seen_at) >= Date.parse(first.from) + WEEK_MS)
    .sort((a, b) => a.first_seen_at.localeCompare(b.first_seen_at));
}

/** The findings that one decision was about are one change. */
export function changesOf(
  findings: readonly CodingFinding[]
): Array<readonly [CodingFinding, ...CodingFinding[]]> {
  const changes = new Map<string, [CodingFinding, ...CodingFinding[]]>();
  for (const finding of findings) {
    const { decided_at, state } = finding.decision;
    if (state !== 'applied' || !decided_at) continue;
    const change = changes.get(decided_at);
    if (change) change.push(finding);
    else changes.set(decided_at, [finding]);
  }
  return [...changes].sort(([a], [b]) => b.localeCompare(a)).map(([, change]) => change);
}

export function happeningsOf(
  activity: CodingActivity | undefined,
  findings: readonly CodingFinding[]
): Happening[] {
  return [
    ...newModels(activity).map(({ first_seen_at, model }) => ({
      at: Date.parse(first_seen_at),
      text: `New: ${modelName(model)}`,
    })),
    ...changesOf(findings).map(([first, ...others]) => ({
      at: Date.parse(first.decision.decided_at!),
      text: `Your change for “${findingTitle(first)}”${others.length > 0 ? `, and ${others.length} more` : ''}`,
    })),
  ];
}

/** The happenings in the columns of a chart. */
export const chartMarks = (
  { slots }: CodingActivity,
  happenings: readonly Happening[]
): ChartMark[] =>
  happenings.flatMap(({ at, text }) => {
    const slot = slots.findIndex(({ from, to }) => Date.parse(from) <= at && at < Date.parse(to));
    return slot === -1 ? [] : [{ slot, text }];
  });

/** The share of sessions with a problem in each week since the first session. */
export function weekPoints(activity: CodingActivity, now = new Date()): WeekPoint[] {
  const { slots, values } = activity;
  const first = firstSlot(activity);
  if (first === -1) return [];
  return slots.slice(first).map(({ from, to }, index): WeekPoint => {
    const sessions = values.sessions[first + index];
    const bad = values.with_problems[first + index];
    const share = sessions > 0 ? bad / sessions : undefined;
    const time = timeText({ from, to }, now);
    return {
      key: from,
      share,
      name:
        share === undefined
          ? `${time}: no sessions`
          : `${time}: ${Math.round(share * 100)}%, ${bad} of ${plural(sessions, 'session')}`,
      to: sessionsPath({ from, to, problem: bad > 0 }),
    };
  });
}

/** The points stand in the middle of their weeks, and a happening at its own time between them. */
export function weekMarks(activity: CodingActivity, happenings: readonly Happening[]): WeekMark[] {
  const known = activity.slots.slice(Math.max(0, firstSlot(activity)));
  const first = known[0];
  const last = known.at(-1);
  if (!first || !last) return [];
  const middle = ({ from, to }: typeof first) => (Date.parse(from) + Date.parse(to)) / 2;
  const start = middle(first);
  const length = middle(last) - start;
  if (length <= 0) return [];
  return happenings
    .filter(({ at }) => at >= Date.parse(first.from) && at < Date.parse(last.to))
    .map(({ at, text }) => ({ at: Math.min(1, Math.max(0, (at - start) / length)), text }));
}

const countText = (sessions: number, bad: number) =>
  sessions === 0
    ? 'no sessions'
    : `${plural(sessions, 'session')}, ${bad === 0 ? 'none' : bad} with a problem`;

/** The days as weeks from Monday. A short history has at least `fewest` of them. */
export function mapWeeks(
  activity: CodingActivity,
  { fewest, onlyProblems }: { fewest: number; onlyProblems: boolean },
  now = new Date()
) {
  const { slots, values } = activity;
  const all = Math.ceil(slots.length / WEEK);
  const first = firstSlot(activity);
  const known = first === -1 ? 0 : all - Math.floor(first / WEEK);
  const shown = Math.min(all, Math.max(fewest, known));
  return Array.from({ length: shown }, (_, index) => {
    const start = (all - shown + index) * WEEK;
    const monday = new Date(slots[start].from);
    return {
      key: slots[start].from,
      month:
        monday.getDate() <= WEEK
          ? monday.toLocaleDateString('en-US', { month: 'short' })
          : undefined,
      days: slots.slice(start, start + WEEK).map(({ from, to }, day): HeatCell => {
        const sessions = values.sessions[start + day];
        const withProblems = values.with_problems[start + day];
        return {
          sessions,
          withProblems,
          name: `${dayText(new Date(from), now)}: ${countText(sessions, withProblems)}`,
          to:
            sessions > 0
              ? sessionsPath({ from, to, problem: onlyProblems && withProblems > 0 })
              : undefined,
        };
      }),
    };
  });
}

const WEEKDAYS = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday'];

export const hourCells = (days: ReadonlyArray<{ sessions: number[]; with_problems: number[] }>) =>
  days.map(({ sessions, with_problems }, day) =>
    sessions.map(
      (count, hour): HeatCell => ({
        sessions: count,
        withProblems: with_problems[hour],
        name: `${WEEKDAYS[day]}, ${hour}:00: ${countText(count, with_problems[hour])}`,
      })
    )
  );

/** One session is not busy yet. */
const busiest = <T extends { sessions: number }>(all: readonly T[]) =>
  all.reduce<T | undefined>(
    (most, one) => (one.sessions > (most?.sessions ?? 1) ? one : most),
    undefined
  );

/** What the maps show, in a few words. */
export function mapFacts(
  { slots, values }: CodingActivity,
  hours: ReadonlyArray<{ sessions: number[] }>,
  lastDays: number,
  now = new Date()
): Array<{ name: string; text: string }> {
  const day = busiest(slots.map(({ from }, slot) => ({ from, sessions: values.sessions[slot] })));
  const hour = busiest(
    hours.flatMap((one, weekday) => one.sessions.map((sessions, at) => ({ weekday, at, sessions })))
  );
  const worked = values.sessions.slice(-lastDays).filter((sessions) => sessions > 0).length;
  return [
    ...(day
      ? [
          {
            name: 'Busiest day',
            text: `${dayText(new Date(day.from), now)}, ${plural(day.sessions, 'session')}`,
          },
        ]
      : []),
    ...(hour
      ? [
          {
            name: 'Busiest hour',
            text: `${WEEKDAYS[hour.weekday]}, ${hour.at}:00, ${plural(hour.sessions, 'session')}`,
          },
        ]
      : []),
    { name: 'Days with work', text: `${worked} of the last ${lastDays}` },
  ];
}
