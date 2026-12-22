import { useMemo } from 'react';
import type { CodingActivity, CodingActivitySplit } from '../../../api/coding';
import { useCodingActivity } from '../activity';
import { useProjectLook } from '../projectLook';
import { useCodingView } from '../view';
import { lastSlots, modelColors, type ChartColors } from './chartData';

const DAY_MS = 24 * 3_600_000;
/** A longer history has a column for each week. */
const MOST_DAYS = 31;
export const MOST_WEEKS = 52;

/** The numbers of the chosen time in columns that can be told apart: hours, days or weeks. */
export function useHomeChart(split: CodingActivitySplit) {
  const { period, query } = useCodingView();
  const isAll = period === 'all';
  // Only its first slot says how long the history is.
  const history = useCodingActivity(query, 'week', undefined, isAll).data;
  const start = history?.slots[0]?.from;
  const isLong = start !== undefined && Date.now() - Date.parse(start) > MOST_DAYS * DAY_MS;
  const step = period === 'today' ? 'hour' : isAll && isLong ? 'week' : 'day';
  const chart = useCodingActivity(query, step, split, !isAll || history !== undefined);
  const data = useMemo(() => chart.data && lastSlots(chart.data, MOST_WEEKS), [chart.data]);
  return { ...chart, data };
}

/** The colors of the parts, which stay the same with each filter. */
export function useChartColors(activity: CodingActivity | undefined): ChartColors {
  const lookOf = useProjectLook();
  const { data: everything = activity } = useCodingActivity(
    {},
    'week',
    'model',
    activity?.split === 'model'
  );
  return useMemo(
    () => ({
      project: (id) => lookOf(id).color,
      model: modelColors(everything?.series.flatMap(({ model }) => model ?? []) ?? []),
    }),
    [everything, lookOf]
  );
}
