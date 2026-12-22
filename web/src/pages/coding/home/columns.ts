/** The columns of the charts on Home: an hour, a day, a week or a month each. */

import type { CodingDayPart, CodingSession } from '../../../api/coding';
import { periodStart, type Period } from '../view';
import { allTokens, dayText, problemOf } from '../words';

const DAY_MS = 24 * 3_600_000;
/** With more columns than this, only every seventh has its name. */
const NAMED_COLUMNS = 10;
const MAX_DAYS = 31;
const MAX_WEEKS = 26;

export interface Column {
  key: string;
  /** The first moment of the column. */
  start: Date;
  /** Under the column. Empty when the names would be on top of each other. */
  label: string;
  /** All of it in words, for a tooltip. */
  name: string;
  isWeekend: boolean;
  isNow: boolean;
  sessions: number;
  withProblems: number;
  usd: number;
  tokens: number;
}

const addDays = (date: Date, days: number) =>
  new Date(date.getFullYear(), date.getMonth(), date.getDate() + days);
const startOfDay = (date: Date) => addDays(date, 0);

/** A day of the server, such as 2026-12-22, at its start in the time zone of the browser. */
export function dayStart(day: string): Date {
  const [year, month, date] = day.split('-').map(Number);
  return new Date(year, month - 1, date);
}

type Named = Pick<Column, 'isNow' | 'isWeekend' | 'label' | 'name' | 'start'>;

function hoursOfToday(now: Date): Named[] {
  return Array.from({ length: now.getHours() + 1 }, (_, hour) => {
    const clock = `${String(hour).padStart(2, '0')}:00`;
    return {
      start: new Date(now.getFullYear(), now.getMonth(), now.getDate(), hour),
      label: hour % 3 === 0 ? clock : '',
      name: `Today from ${clock}`,
      isWeekend: false,
      isNow: hour === now.getHours(),
    };
  });
}

function daysFrom(first: Date, now: Date): Named[] {
  const count = Math.round((startOfDay(now).getTime() - first.getTime()) / DAY_MS) + 1;
  return Array.from({ length: count }, (_, index) => {
    const start = addDays(first, index);
    const fromLast = count - 1 - index;
    const month = start.toLocaleDateString('en-US', { month: 'short' });
    const weekday = start.toLocaleDateString('en-US', { weekday: 'short' });
    return {
      start,
      label:
        count <= NAMED_COLUMNS
          ? `${weekday} ${start.getDate()}`
          : fromLast % 7 === 0
            ? `${start.getDate()} ${month}`
            : '',
      name: dayText(start, now),
      isWeekend: start.getDay() === 0 || start.getDay() === 6,
      isNow: fromLast === 0,
    };
  });
}

function longerFrom(first: Date, now: Date): Named[] {
  const weeks = Math.ceil((now.getTime() - first.getTime()) / (7 * DAY_MS));
  const byWeek = weeks <= MAX_WEEKS;
  // Weeks end today, so the last one is as long as the others.
  const starts = byWeek
    ? Array.from({ length: weeks }, (_, index) => addDays(now, 1 - 7 * (weeks - index)))
    : Array.from(
        {
          length:
            12 * (now.getFullYear() - first.getFullYear()) + now.getMonth() - first.getMonth() + 1,
        },
        (_, index) => new Date(first.getFullYear(), first.getMonth() + index, 1)
      );
  const step = Math.ceil(starts.length / NAMED_COLUMNS);
  return starts.map((start, index) => {
    const month = start.toLocaleDateString('en-US', { month: 'short' });
    const fromLast = starts.length - 1 - index;
    return {
      start,
      label: fromLast % step === 0 ? (byWeek ? `${start.getDate()} ${month}` : month) : '',
      name: byWeek ? `7 days from ${dayText(start, now)}` : `${month} ${start.getFullYear()}`,
      isWeekend: false,
      isNow: fromLast === 0,
    };
  });
}

function namesOf(period: Period, first: Date, now: Date): Named[] {
  if (period === 'today') return hoursOfToday(now);
  const start = periodStart(period, now);
  if (start) return daysFrom(new Date(start), now);
  return now.getTime() - first.getTime() < MAX_DAYS * DAY_MS
    ? daysFrom(first, now)
    : longerFrom(first, now);
}

/** The last column that starts at or before a time. */
export function columnOf<T extends { start: Date }>(columns: readonly T[], time: Date) {
  return columns.filter(({ start }) => start <= time).at(-1);
}

/** The totals of the days, put into the columns of the period. Hours have no totals. */
export function columnsOf(
  period: Period,
  days: readonly CodingDayPart[],
  now = new Date()
): Column[] {
  const first = days.map(({ day }) => day).sort()[0];
  const columns = namesOf(period, first ? dayStart(first) : startOfDay(now), now).map(
    (named): Column => ({
      ...named,
      key: named.start.toISOString(),
      sessions: 0,
      withProblems: 0,
      usd: 0,
      tokens: 0,
    })
  );
  if (period === 'today') return columns;
  for (const { day, last_sessions, last_with_problems, totals } of days) {
    const column = columnOf(columns, dayStart(day));
    if (!column) continue;
    column.sessions += last_sessions;
    column.withProblems += last_with_problems;
    column.usd += totals.estimated_cost?.usd ?? 0;
    column.tokens += allTokens(totals.tokens);
  }
  return columns;
}

/** The sessions of each column by its key, the oldest first. */
export function sessionsByColumn(
  columns: readonly Column[],
  sessions: readonly CodingSession[]
): Map<string, CodingSession[]> {
  const byColumn = new Map<string, CodingSession[]>(columns.map(({ key }) => [key, []]));
  const oldestFirst = [...sessions].sort((a, b) =>
    a.last_activity_at.localeCompare(b.last_activity_at)
  );
  for (const session of oldestFirst) {
    const column = columnOf(columns, new Date(session.last_activity_at));
    if (column) byColumn.get(column.key)!.push(session);
  }
  return byColumn;
}

export const hasProblem = (session: CodingSession) => problemOf(session) !== undefined;
