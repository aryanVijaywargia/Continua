import type {
  CodingExtension,
  CodingFactKind,
  CodingSessionSort,
  CodingSessionsQuery,
} from '../../api/coding';
import { FACT_FILTERS, PATHS } from './words';

export const SORT_NAMES: Record<CodingSessionSort, string> = {
  last_activity: 'Newest first',
  length: 'Longest first',
  longest_wait: 'Longest wait first',
  estimated_cost: 'Highest cost first',
  output_tokens: 'Most output first',
};

/** What the filter by a skill or a server says before the name. */
export const EXTENSION_NAMES: Record<CodingExtension['kind'], string> = {
  skill: 'Skill',
  mcp_server: 'Server',
};

const oneOf = <T extends string>(names: Record<T, string>, value: string | null) =>
  value !== null && value in names ? (value as T) : undefined;

type OwnFilters = Pick<
  CodingSessionsQuery,
  'extension' | 'extension_kind' | 'fact' | 'from' | 'model' | 'problem' | 'q' | 'sort' | 'to'
>;

const timeOf = (value: string | null) =>
  value !== null && !Number.isNaN(Date.parse(value)) ? value : undefined;

/**
 * The filters that only the session list has. They live in its URL, so Home can link to exactly
 * the sessions that it counts. A time in it takes the place of the chosen period.
 */
export function readSessionsSearch(search: URLSearchParams): OwnFilters {
  const kind = oneOf(EXTENSION_NAMES, search.get('extension_kind'));
  const extension = search.get('extension') || undefined;
  return {
    fact: oneOf<CodingFactKind>(FACT_FILTERS, search.get('fact')),
    problem: search.has('problem') || undefined,
    q: search.get('q') ?? undefined,
    sort: oneOf<CodingSessionSort>(SORT_NAMES, search.get('sort')),
    from: timeOf(search.get('from')),
    to: timeOf(search.get('to')),
    model: search.get('model') || undefined,
    // The server takes only both.
    ...(kind && extension ? { extension, extension_kind: kind } : {}),
  };
}

/** The session list with some of its filters. */
export function sessionsPath({ problem, ...filters }: OwnFilters): string {
  const search = new URLSearchParams();
  if (problem) search.set('problem', '1');
  for (const [key, value] of Object.entries(filters)) if (value) search.set(key, String(value));
  const text = search.toString();
  return text ? `${PATHS.sessions}?${text}` : PATHS.sessions;
}

const HOUR_MS = 3_600_000;

/** "22 Dec", "16 to 22 Dec", "28 Nov to 4 Dec" or "22 Dec, 14:00 to 15:00". */
export function timeText(
  { from, to }: Pick<OwnFilters, 'from' | 'to'>,
  now = new Date()
): string | undefined {
  const start = from ? new Date(from) : undefined;
  // The end is the first moment that is not in it any more.
  const last = to ? new Date(Date.parse(to) - 1) : undefined;
  if (!start || !last) {
    if (start) return `since ${dayName(start, now)}`;
    return last && `until ${dayName(last, now)}`;
  }
  if (last.getTime() - start.getTime() < HOUR_MS) {
    return `${dayName(start, now)}, ${clock(start)} to ${clock(new Date(to!))}`;
  }
  if (start.toDateString() === last.toDateString()) return dayName(start, now);
  const isOneMonth =
    start.getMonth() === last.getMonth() && start.getFullYear() === last.getFullYear();
  return `${isOneMonth ? start.getDate() : dayName(start, now)} to ${dayName(last, now)}`;
}

function dayName(date: Date, now: Date): string {
  const month = date.toLocaleDateString('en-US', { month: 'short' });
  const year = date.getFullYear() === now.getFullYear() ? '' : ` ${date.getFullYear()}`;
  return `${date.getDate()} ${month}${year}`;
}

const clock = (date: Date) => `${date.getHours()}:${String(date.getMinutes()).padStart(2, '0')}`;
