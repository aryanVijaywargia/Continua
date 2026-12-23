import { describe, expect, it } from 'vitest';
import type { CodingActivity, CodingActivitySeries } from '../../../api/coding';
import { timeText } from '../sessionsSearch';
import {
  chartSeries,
  chartSlots,
  lastSlots,
  modelColors,
  rankedParts,
  REST,
  type ChartColors,
} from './chartData';
import { happeningsOf, mapFacts, mapWeeks, newModels, weekMarks, weekPoints } from './history';

const day = (date: number) => new Date(2026, 11, date).toISOString();
const values = (sessions: number[], bad = sessions.map(() => 0)) => ({
  sessions,
  with_problems: bad,
  tokens: sessions.map((count) => count * 100),
  estimated_cost_usd: sessions.map((count) => count / 10),
});
const total = (sessions: number, with_problems = 0) => ({
  sessions,
  with_problems,
  tokens: sessions * 100,
  estimated_cost_usd: sessions / 10,
});
const project = (id: string, stacked: number[], all = stacked): CodingActivitySeries => ({
  repository: { id, name: id, path: `~/work/${id}` },
  total: total(all.reduce((sum, count) => sum + count, 0)),
  values: values(all),
  stacked_sessions: stacked,
  stacked_with_problems: stacked.map(() => 0),
});
const activity = (part: Partial<CodingActivity> = {}): CodingActivity => ({
  step: 'day',
  split: 'project',
  time_zone: 'UTC',
  cost_is_partial: false,
  slots: [1, 2, 3].map((date) => ({ from: day(date), to: day(date + 1) })),
  values: values([4, 0, 6], [1, 0, 2]),
  series: [
    project('two', [2, 0, 2]),
    project('small', [1, 0, 1]),
    project('one', [1, 0, 1]),
    project('tiny', [0, 0, 1]),
  ],
  new_models: [],
  ...part,
});
const colors: ChartColors = {
  project: (id) => ({ one: 'var(--series-1)', two: 'var(--series-2)' })[id] ?? REST,
  model: modelColors(['claude-opus-5-6', 'gpt-6.2-sol', 'claude-opus-4-8']),
};

describe('the series of the large chart', () => {
  it('have the projects in the order of their colors, and all the others together', () => {
    const series = chartSeries(activity(), 'done', colors);
    expect(series.map(({ name, values: own }) => [name, own])).toEqual([
      ['one', [1, 0, 1]],
      ['two', [2, 0, 2]],
      // One session of the last day is in no project, and the column still has its height.
      ['Others', [1, 0, 3]],
    ]);
  });

  it('name the only one of the others', () => {
    const series = [project('one', [3, 0, 6]), project('small', [1, 0, 0])];
    expect(chartSeries(activity({ series }), 'done', colors).map(({ name }) => name)).toEqual([
      'one',
      'small',
    ]);
  });

  it('add up a cost without making others of a rounding error', () => {
    const series = [project('one', [1, 0, 2]), project('two', [3, 0, 4])];
    series[0].values.estimated_cost_usd = [0.1, 0, 0.2];
    series[1].values.estimated_cost_usd = [0.2, 0, 0.1];
    const all = { ...values([4, 0, 6]), estimated_cost_usd: [0.30000000000000004, 0, 0.3] };
    const shown = chartSeries(activity({ series, values: all }), 'cost', colors);
    expect(shown.map(({ name }) => name)).toEqual(['one', 'two']);
  });

  it('are two for the problems, with any split', () => {
    const series = chartSeries(activity(), 'wrong', colors);
    expect(series.map(({ values: own }) => own)).toEqual([
      [1, 0, 2],
      [3, 0, 4],
    ]);
  });

  it('give the color of a family to its most used model, and the free ones to the next models', () => {
    const [opus, gpt, older, ...more] = [
      'claude-opus-5-6',
      'gpt-6.2-sol',
      'claude-opus-4-8',
      'gemini-3-pro',
      'gemini-3-flash',
      'o5',
      'one too many',
    ];
    const color = modelColors([opus, gpt, older, ...more]);
    expect([opus, gpt].map(color)).toEqual(['var(--series-1)', 'var(--series-3)']);
    expect([older, ...more].map(color)).toEqual([
      'var(--series-2)',
      'var(--series-4)',
      'var(--series-5)',
      'var(--series-6)',
      REST,
    ]);
  });
});

describe('the bars beside it', () => {
  it('have the largest part first, and leave out a part without the number', () => {
    const series = [
      project('one', [1, 0, 0]),
      project('two', [2, 0, 1]),
      project('none', [0, 0, 0]),
    ];
    expect(
      rankedParts(activity({ series }), 'tokens', colors).map(({ id, value }) => [id, value])
    ).toEqual([
      ['two', 300],
      ['one', 100],
    ]);
  });

  it('tell two projects of one name apart by the folder above', () => {
    const series = ['one', 'two'].map((id) => ({
      ...project(id, [1, 0, 1]),
      repository: { id, name: 'blog', parent: `in-${id}` },
    }));
    const parts = rankedParts(activity({ series }), 'done', colors);
    expect(parts.map(({ hint, name }) => [name, hint])).toEqual([
      ['blog', 'in-one'],
      ['blog', 'in-two'],
    ]);
    const names = chartSeries(activity({ series }), 'done', colors).map(({ name }) => name);
    expect(names.slice(0, 2)).toEqual(['in-one/blog', 'in-two/blog']);
  });
});

it('keeps only the last slots of a long history, in every list', () => {
  const cut = lastSlots(activity(), 2);
  expect(chartSlots(cut, new Date(2026, 11, 22)).map(({ name }) => name)).toEqual([
    'Wed 2 Dec',
    'Thu 3 Dec',
  ]);
  expect(cut.values.sessions).toEqual([0, 6]);
  expect(cut.series[0].stacked_sessions).toEqual([0, 2]);
});

describe('a time in words', () => {
  const now = new Date(2026, 11, 22, 12);
  const at = (...time: [number, number, number, number?]) => new Date(...time).toISOString();

  it('is a day, some days or an hour', () => {
    expect(timeText({ from: at(2026, 11, 22), to: at(2026, 11, 23) }, now)).toBe('22 Dec');
    expect(timeText({ from: at(2026, 11, 16), to: at(2026, 11, 23) }, now)).toBe('16 to 22 Dec');
    expect(timeText({ from: at(2025, 11, 28), to: at(2026, 0, 4) }, now)).toBe(
      '28 Dec 2025 to 3 Jan'
    );
    expect(timeText({ from: at(2026, 11, 22, 14), to: at(2026, 11, 22, 15) }, now)).toBe(
      '22 Dec, 14:00 to 15:00'
    );
    expect(timeText({ from: at(2026, 11, 2) }, now)).toBe('since 2 Dec');
    expect(timeText({}, now)).toBeUndefined();
  });
});

describe('the weeks before today', () => {
  const start = new Date(2026, 10, 2); // A Monday.
  const date = (days: number) => new Date(2026, 10, 2 + days).toISOString();
  const now = new Date(2026, 10, 25, 12);
  const daily = (counts: Record<number, number>) => {
    const sessions = Array.from({ length: 24 }, (_, index) => counts[index] ?? 0);
    return activity({
      slots: sessions.map((_, index) => ({ from: date(index), to: date(index + 1) })),
      values: values(
        sessions,
        sessions.map((count) => Math.min(1, count))
      ),
      series: [],
      new_models: [
        { model: 'claude-opus-5-6', first_seen_at: date(9) },
        { model: 'claude-haiku-5-5', first_seen_at: date(19) },
      ],
    });
  };

  it('do not call every model of the first week a new one', () => {
    expect(newModels(daily({ 8: 1 })).map(({ model }) => model)).toEqual(['claude-haiku-5-5']);
    expect(newModels(daily({}))).toEqual([]);
    expect(happeningsOf(daily({ 8: 1 }), []).map(({ text }) => text)).toEqual(['New: Haiku 5.5']);
  });

  it('start with the first session, with some empty weeks before it at most', () => {
    expect(start.getDay()).toBe(1);
    const counts = daily({ 15: 2, 23: 1 });
    const weeks = mapWeeks(counts, { fewest: 1, onlyProblems: true }, now);
    expect(weeks.map(({ days }) => days.length)).toEqual([7, 3]);
    expect(weeks[0].days[1]).toMatchObject({
      name: 'Tue 17 Nov: 2 sessions, 1 with a problem',
      to: expect.stringMatching(/^\/agents\/sessions\?problem=1&from=/),
    });
    expect(weeks[0].days[0].to).toBeUndefined();
    expect(mapWeeks(counts, { fewest: 3, onlyProblems: false }, now)).toHaveLength(3);
    expect(mapWeeks(counts, { fewest: 12, onlyProblems: false }, now)).toHaveLength(4);
  });

  it('name the busiest day and hour only when they had more than one session', () => {
    const hours = [{ sessions: [0, 1] }, { sessions: [3, 0] }];
    expect(mapFacts(daily({ 15: 2, 23: 1 }), hours, 7, now).map(({ text }) => text)).toEqual([
      'Tue 17 Nov, 2 sessions',
      'Tuesday, 0:00, 3 sessions',
      '1 of the last 7',
    ]);
    expect(mapFacts(daily({ 23: 1 }), [], 7, now).map(({ name }) => name)).toEqual([
      'Days with work',
    ]);
  });

  it('have a point for each week since the first session, and marks between them', () => {
    const weekly = activity({
      slots: [0, 7, 14, 21].map((from) => ({ from: date(from), to: date(from + 7) })),
      values: values([0, 4, 0, 2], [0, 1, 0, 2]),
    });
    expect(weekPoints(weekly, now).map(({ name, share }) => [name, share])).toEqual([
      ['9 to 15 Nov: 25%, 1 of 4 sessions', 0.25],
      ['16 to 22 Nov: no sessions', undefined],
      ['23 to 29 Nov: 100%, 2 of 2 sessions', 1],
    ]);
    const marks = weekMarks(weekly, [
      { at: Date.parse(date(3)), text: 'before' },
      { at: Date.parse(date(7)), text: 'first' },
      { at: Date.parse(date(17.5)), text: 'middle' },
    ]);
    expect(marks.map(({ text }) => text)).toEqual(['first', 'middle']);
    expect(marks[0].at).toBe(0);
    expect(marks[1].at).toBeCloseTo(0.5, 1);
  });
});
