/** When skills were used, in the columns of a chart. */

import type { CodingExtension } from '../../../api/coding';
import type { RankedPart } from '../charts/RankedBars';
import type { ChartSlot } from '../charts/StackedChart';
import { timeText } from '../sessionsSearch';
import type { Period } from '../view';
import { AGENT_NAMES, dayText, modelName } from '../words';

const MOST_DAYS = 31;

type Used = Pick<CodingExtension, 'uses_over_time'>;

export interface UseSlots {
  step: 'hour' | 'day' | 'week';
  starts: number[];
  end: number;
  slots: ChartSlot[];
}

/** The columns from the start of the chosen time until now. */
export function slotsOf(
  extensions: readonly Used[],
  period: Period,
  from: string | undefined,
  now = new Date()
): UseSlots {
  const times = extensions.flatMap(({ uses_over_time }) =>
    uses_over_time.map(({ at }) => Date.parse(at))
  );
  const first = from ? Date.parse(from) : Math.min(now.getTime(), ...times);
  const start = new Date(first);
  const step =
    period === 'today' ? 'hour' : (now.getTime() - first) / 86_400_000 > MOST_DAYS ? 'week' : 'day';
  if (step !== 'hour') start.setHours(0, 0, 0, 0);
  if (step === 'week') start.setDate(start.getDate() - ((start.getDay() + 6) % 7));
  const starts: number[] = [];
  const at = new Date(start);
  while (at <= now) {
    starts.push(at.getTime());
    if (step === 'hour') at.setHours(at.getHours() + 1);
    else at.setDate(at.getDate() + (step === 'week' ? 7 : 1));
  }
  const end = at.getTime();
  const slots = starts.map((slot, index): ChartSlot => {
    const date = new Date(slot);
    const day = `${date.getDate()} ${date.toLocaleDateString('en-US', { month: 'short' })}`;
    if (step === 'hour') {
      const clock = `${date.getHours()}:00`;
      return { key: `${slot}`, label: clock, name: `${day}, ${clock}` };
    }
    const to = new Date(starts[index + 1] ?? end).toISOString();
    return {
      key: `${slot}`,
      label:
        starts.length <= 7 && step === 'day'
          ? `${date.toLocaleDateString('en-US', { weekday: 'short' })} ${date.getDate()}`
          : day,
      name: step === 'week' ? timeText({ from: date.toISOString(), to }, now)! : dayText(date, now),
    };
  });
  return { step, starts, end, slots };
}

/** The bars of the models that used it. Without a model, the agent tells them apart. */
export const barsOfUsers = (
  users: CodingExtension['used_by'],
  colorOf: (model: string) => string
): RankedPart[] =>
  users.map(({ agent, model, uses }) => ({
    id: `${agent} ${model}`,
    name: modelName(model),
    hint: AGENT_NAMES[agent],
    color: model ? colorOf(model) : undefined,
    value: uses,
  }));

/** How often one was used in each column. */
export function usesIn({ uses_over_time }: Used, { end, starts }: UseSlots) {
  const counts = starts.map(() => 0);
  let slot = 0;
  // The first use comes first.
  for (const { at, uses } of uses_over_time) {
    const time = Date.parse(at);
    if (time < starts[0] || time >= end) continue;
    while (slot + 1 < starts.length && starts[slot + 1] <= time) slot += 1;
    counts[slot] += uses;
  }
  return counts;
}

/** How often any of them was used in each column. */
export function allUsesIn(extensions: readonly Used[], slots: UseSlots) {
  const counts = slots.starts.map(() => 0);
  for (const extension of extensions) {
    usesIn(extension, slots).forEach((uses, slot) => {
      counts[slot] += uses;
    });
  }
  return counts;
}
