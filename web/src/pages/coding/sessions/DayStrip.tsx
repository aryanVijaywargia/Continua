import { chartSlots } from '../home/chartData';
import { useHomeChart } from '../home/useHomeChart';
import { nameStep } from '../charts/scale';
import { Card, Dot, Waiting } from '../kit';
import { plural } from '../words';

/** When the sessions were, with those that had a problem. A click shows only that day. */
export function DayStrip({
  from,
  onPick,
  to,
}: {
  /** The time that the list shows, when it is only a part of the chosen one. */
  from?: string;
  onPick: (from?: string, to?: string) => void;
  to?: string;
}) {
  const { data, isError, isPlaceholderData } = useHomeChart('project');
  if (isError && !data) return null;
  if (!data) return <Waiting className="h-[138px] max-md:h-[156px]" />;
  if (data.slots.length < 2) return null;
  const { sessions, with_problems } = data.values;
  const most = Math.max(1, ...sessions);
  const names = chartSlots(data);
  const step = nameStep(names.length);
  const isPicked = (slot: { from: string; to: string }) =>
    !from || (slot.from >= from && (!to || slot.to <= to));
  return (
    <Card label="Sessions over time" className="!pb-2">
      <p className="m-0 mb-2 flex flex-wrap items-center gap-x-4 gap-y-0.5 text-xs text-fg-3">
        <span className="font-medium text-fg-2">Sessions over time</span>
        <span className="inline-flex items-center gap-1.5">
          <Dot /> With a problem
        </span>
        <span>Click a bar to see only its sessions</span>
      </p>
      <div
        role="group"
        aria-label="Sessions over time"
        aria-busy={isPlaceholderData}
        className="mb-[18px] flex h-[74px] aria-busy:opacity-50"
      >
        {data.slots.map((slot, index) => {
          const all = sessions[index];
          const bad = with_problems[index];
          const isOn = isPicked(slot);
          const text = `${names[index].name}: ${plural(all, 'session')}, ${bad} with a problem`;
          return (
            <button
              key={slot.from}
              type="button"
              disabled={all === 0}
              aria-pressed={Boolean(from) && isOn}
              aria-label={text}
              title={text}
              onClick={() => (from && isOn ? onPick() : onPick(slot.from, slot.to))}
              className={`group relative flex h-full min-w-0 flex-1 flex-col items-center justify-end rounded-[4px] enabled:hover:bg-hover ${
                isOn ? '' : 'opacity-35'
              }`}
            >
              <span
                className="flex w-[min(72%,44px)] flex-col gap-[2px]"
                style={{ height: `${(all / most) * 100}%` }}
              >
                <span
                  className="block min-h-0 rounded-t-[3px] bg-[var(--series-1)]"
                  style={{ flexGrow: all - bad }}
                />
                {bad > 0 ? (
                  <span
                    className={`block rounded-[1px] bg-alarm ${all === bad ? 'rounded-t-[3px]' : ''}`}
                    style={{ flexGrow: bad }}
                  />
                ) : null}
              </span>
              <span
                className={`absolute top-[calc(100%+3px)] whitespace-nowrap text-[11px] leading-[14px] text-fg-3 ${
                  index === names.length - 1 && names.length > 7 ? 'right-0' : ''
                }`}
              >
                {(names.length - 1 - index) % step === 0 ? names[index].label : ''}
              </span>
            </button>
          );
        })}
      </div>
    </Card>
  );
}
