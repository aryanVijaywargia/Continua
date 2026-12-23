/** What the server counted, as the columns, series and bars of the large chart. */

import type {
  CodingActivity,
  CodingActivitySeries,
  CodingActivityValues,
  CodingAgentId,
} from '../../../api/coding';
import type { ChartSeries, ChartSlot } from '../charts/StackedChart';
import type { RankedPart } from '../charts/RankedBars';
import { fullName, hintOf, SERIES } from '../projectLook';
import { timeText } from '../sessionsSearch';
import { AGENT_NAMES, dayText, isProblemFact, modelName, PROBLEM_WORDS } from '../words';
import type { Question } from './question';

export const REST = 'var(--series-rest)';
const BAD = 'var(--alarm)';
/** Less than this part of a number is only rounding. */
const ROUNDING = 1e-6;

const AGENT_COLORS: Record<CodingAgentId, string> = {
  claude_code: 'var(--series-1)',
  codex: 'var(--series-2)',
  antigravity: 'var(--series-3)',
  opencode: 'var(--series-4)',
  cursor: 'var(--series-5)',
  pi: 'var(--series-6)',
  grok: 'var(--series-7)',
  gemini_cli: REST,
};
/** The place of a family is the color of its most used model. */
const MODEL_FAMILIES = ['opus', 'sonnet', 'gpt', 'haiku'];

/**
 * The other models have the colors that are left, and then the color of the rest. `models` has the
 * most used one first.
 */
export function modelColors(models: readonly string[]): (model: string) => string {
  const first = MODEL_FAMILIES.map((family) => models.find((model) => model.includes(family)));
  const others = models.filter((model) => !first.includes(model));
  const places = Array.from({ length: SERIES }, (_, place) => first[place] ?? others.shift());
  return (model) => {
    const place = places.indexOf(model);
    return place === -1 ? REST : `var(--series-${place + 1})`;
  };
}

export interface ChartColors {
  project: (id: string) => string;
  model: (model: string) => string;
}

interface Part {
  id: string;
  /** That no other part has. */
  name: string;
  color: string;
  repository?: CodingActivitySeries['repository'];
  of: CodingActivitySeries;
}

function partsOf({ series }: CodingActivity, colors: ChartColors): Part[] {
  return series.flatMap((of): Part[] => {
    const { agent, model, problem, repository } = of;
    if (repository) {
      const { id } = repository;
      return [{ id, name: fullName(repository), color: colors.project(id), repository, of }];
    }
    if (model !== undefined) {
      return [{ id: model, name: modelName(model), color: colors.model(model), of }];
    }
    if (agent) return [{ id: agent, name: AGENT_NAMES[agent], color: AGENT_COLORS[agent], of }];
    if (problem && isProblemFact(problem)) {
      const { short } = PROBLEM_WORDS[problem];
      return [{ id: problem, name: short[0].toUpperCase() + short.slice(1), color: BAD, of }];
    }
    return [];
  });
}

/** The number of each slot. */
export function valuesOf(question: Question, values: CodingActivityValues): readonly number[] {
  switch (question) {
    case 'done':
      return values.sessions;
    case 'wrong':
      return values.with_problems;
    case 'cost':
      return values.estimated_cost_usd;
    case 'tokens':
      return values.tokens;
  }
}

/** Whether some answer in the chart has a known price. Without one, a cost of 0 would be wrong. */
export const hasCost = ({ values }: CodingActivity) =>
  values.estimated_cost_usd.some((usd) => usd > 0);

const add = (one: readonly number[], other: readonly number[]) =>
  one.map((value, slot) => value + other[slot]);

/**
 * The parts of the columns, from the bottom to the top. Those without a color of their own are
 * together, also with what belongs to no part, so that a column is as high as its number.
 */
export function chartSeries(
  activity: CodingActivity,
  question: Question,
  colors: ChartColors
): ChartSeries[] {
  const { values } = activity;
  if (question === 'wrong') {
    return [
      { id: 'wrong', name: 'With a problem', color: BAD, values: values.with_problems },
      {
        id: 'fine',
        name: 'No problem seen',
        color: 'var(--bar)',
        values: values.sessions.map((sessions, slot) => sessions - values.with_problems[slot]),
      },
    ];
  }
  const all = partsOf(activity, colors).map(({ color, id, name, of }) => ({
    id,
    name,
    color,
    values: question === 'done' ? of.stacked_sessions : valuesOf(question, of.values),
  }));
  const own = all.filter(({ color }) => color !== REST).sort((a, b) => compare(a.color, b.color));
  const rest = all.filter(({ color }) => color === REST);
  const total = valuesOf(question, values);
  const none = total.map(() => 0);
  const inParts = all.map((part) => part.values).reduce(add, none);
  const inNone = total.map((value, slot) => {
    const left = value - inParts[slot];
    return left > value * ROUNDING ? left : 0;
  });
  const isOne = rest.length === 1 && inNone.every((value) => value === 0);
  return [
    ...own,
    {
      id: 'others',
      name: isOne ? rest[0].name : 'Others',
      color: REST,
      values: rest.map((part) => part.values).reduce(add, inNone),
    },
  ].filter((series) => series.values.some((value) => value > 0));
}

const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

/** The parts of the picked number, the largest first. */
export function rankedParts(
  activity: CodingActivity,
  question: Question,
  colors: ChartColors
): RankedPart[] {
  const parts = partsOf(activity, colors);
  const value = ({ of: { total } }: Part) =>
    ({
      done: total.sessions,
      wrong: total.with_problems,
      cost: total.estimated_cost_usd,
      tokens: total.tokens,
    })[question];
  return parts
    .map((part) => ({
      id: part.id,
      name: part.repository?.name ?? part.name,
      hint: part.repository && hintOf(part.repository),
      color: question === 'wrong' ? BAD : part.color,
      value: value(part),
    }))
    .filter((part) => part.value > 0)
    .sort((a, b) => b.value - a.value);
}

const clock = (date: Date) => `${date.getHours()}:00`;

/** The names of the columns. */
export function chartSlots({ slots, step }: CodingActivity, now = new Date()): ChartSlot[] {
  return slots.map(({ from, to }) => {
    const start = new Date(from);
    const month = start.toLocaleDateString('en-US', { month: 'short' });
    const weekday = start.toLocaleDateString('en-US', { weekday: 'short' });
    const day = `${start.getDate()} ${month}`;
    if (step === 'hour') return { key: from, label: clock(start), name: `${day}, ${clock(start)}` };
    if (step === 'week') return { key: from, label: day, name: timeText({ from, to }, now)! };
    return {
      key: from,
      label: slots.length <= 7 ? `${weekday} ${start.getDate()}` : day,
      name: dayText(start, now),
    };
  });
}

/** The last slots of a long history, because more of them cannot be told apart. */
export function lastSlots(activity: CodingActivity, most: number): CodingActivity {
  if (activity.slots.length <= most) return activity;
  const cut = <T>(list: readonly T[]) => list.slice(-most);
  const values = (all: CodingActivityValues): CodingActivityValues => ({
    sessions: cut(all.sessions),
    with_problems: cut(all.with_problems),
    tokens: cut(all.tokens),
    estimated_cost_usd: cut(all.estimated_cost_usd),
  });
  return {
    ...activity,
    slots: cut(activity.slots),
    values: values(activity.values),
    series: activity.series.map((series) => ({
      ...series,
      values: values(series.values),
      stacked_sessions: cut(series.stacked_sessions),
      stacked_with_problems: cut(series.stacked_with_problems),
    })),
  };
}
