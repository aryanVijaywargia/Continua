import { useState, type KeyboardEvent } from 'react';
import { Dot } from '../kit';
import { Diamond, Legend, LegendItem, Tick } from './parts';
import { nameStep, scaleOf } from './scale';

export interface ChartSlot {
  key: string;
  /** All of it in words, for the tooltip and a screen reader. */
  name: string;
  /** Below the column, when it has room. */
  label: string;
}

export interface ChartSeries {
  id: string;
  name: string;
  color: string;
  /** One for each slot. */
  values: readonly number[];
}

/** Something that happened in a slot, such as the first day of a new model. */
export interface ChartMark {
  slot: number;
  text: string;
}

const KEYS: Record<string, number> = { ArrowLeft: -1, ArrowRight: 1 };
const FEW = 7;

/**
 * A column for each slot of time, with the series on top of each other, the first at the bottom.
 * The pointer or the arrow keys show the values of a slot, and a click opens it.
 */
export function StackedChart({
  label,
  marks = [],
  marksName = 'A change or a new model',
  onPick,
  series,
  slots,
  totalText,
  least,
  write,
}: {
  label: string;
  marks?: readonly ChartMark[];
  marksName?: string;
  onPick?: (slot: number) => void;
  series: readonly ChartSeries[];
  slots: readonly ChartSlot[];
  /** The total of a slot in words. Without it, the sum of the series. */
  totalText?: (slot: number) => string;
  /** The smallest step between two lines, such as 1 where the values count things. */
  least?: number;
  write: (value: number) => string;
}) {
  const [hot, setHot] = useState<number>();
  const [focused, setFocused] = useState(slots.length - 1);
  const drawn = series.filter(({ values }) => values.some((value) => value > 0));
  const totals = slots.map((_, slot) => drawn.reduce((sum, { values }) => sum + values[slot], 0));
  const { ticks, top } = scaleOf(Math.max(0, ...totals), least);
  const step = nameStep(slots.length);
  const text = (slot: number) => totalText?.(slot) ?? write(totals[slot]);
  // The chosen time can get shorter while the focus is on a later column.
  const inTabs = Math.min(focused, slots.length - 1);
  const shown = hot !== undefined && hot < slots.length ? hot : undefined;

  const moveFocus = (event: KeyboardEvent<HTMLButtonElement>, slot: number) => {
    const next = slot + (KEYS[event.key] ?? 0);
    if (next === slot || next < 0 || next >= slots.length) return;
    event.preventDefault();
    (event.currentTarget.parentElement?.children[next] as HTMLElement | undefined)?.focus();
  };

  return (
    <div className="flex min-w-0 flex-col pt-3.5">
      <div
        role="group"
        aria-label={label}
        className="relative mb-[22px] ml-[34px] h-[200px] md:ml-[42px] md:h-[236px] min-[2160px]:h-auto min-[2160px]:max-h-[440px] min-[2160px]:min-h-[288px] min-[2160px]:flex-1"
        onMouseLeave={() => setHot(undefined)}
      >
        {ticks.map((tick) => (
          <Tick key={tick} at={tick / top}>
            {write(tick)}
          </Tick>
        ))}
        <div className="absolute inset-0 flex">
          {slots.map((slot, index) => {
            const own = marks.filter((mark) => mark.slot === index);
            return (
              <button
                key={slot.key}
                type="button"
                tabIndex={index === inTabs ? 0 : -1}
                aria-label={[`${slot.name}: ${text(index)}`, ...own.map((mark) => mark.text)].join(
                  '. '
                )}
                onMouseEnter={() => setHot(index)}
                onFocus={() => {
                  setHot(index);
                  setFocused(index);
                }}
                onBlur={() => setHot(undefined)}
                onKeyDown={(event) => moveFocus(event, index)}
                onClick={() => {
                  if (totals[index] > 0) onPick?.(index);
                }}
                className={`relative flex h-full min-w-0 flex-1 flex-col items-center justify-end ${
                  onPick && totals[index] > 0 ? 'cursor-pointer' : 'cursor-default'
                }`}
              >
                {shown === index ? (
                  <span aria-hidden="true" className="absolute inset-0 rounded-[4px] bg-hover" />
                ) : null}
                {own.length > 0 ? (
                  <span className="absolute inset-y-0 flex w-0 justify-center border-l border-dashed border-fg-3">
                    <span className="absolute left-[-4px] top-[-5px] leading-none">
                      <Diamond />
                    </span>
                  </span>
                ) : null}
                {slots.length <= FEW && totals[index] > 0 ? (
                  <span
                    className="absolute z-[1] mb-[3px] bg-panel px-0.5 text-[11px] leading-[16px] text-fg-3"
                    style={{ bottom: `${(totals[index] / top) * 100}%` }}
                  >
                    {text(index)}
                  </span>
                ) : null}
                <span
                  className="relative flex h-full w-[min(68%,56px)] flex-col-reverse transition-opacity motion-reduce:transition-none"
                  style={{
                    opacity: shown === undefined || shown === index ? 1 : 0.4,
                  }}
                >
                  {drawn.map(({ color, id, values }) =>
                    values[index] > 0 ? (
                      <span
                        key={id}
                        // The space between two parts is in the lower one, so the column has its height.
                        className="block min-h-[3px] shrink-0 rounded-[1px] border-t-2 border-transparent bg-clip-padding last:min-h-px last:rounded-t-[3px] last:border-t-0"
                        style={{
                          backgroundColor: color,
                          height: `${(values[index] / top) * 100}%`,
                        }}
                      />
                    ) : null
                  )}
                </span>
                <span
                  // The last name would stick out of the card on a phone.
                  className={`absolute top-[calc(100%+5px)] whitespace-nowrap text-[11px] leading-[16px] text-fg-3 ${
                    index === slots.length - 1 && slots.length > FEW ? 'right-0' : ''
                  }`}
                >
                  {(slots.length - 1 - index) % step === 0 ? slot.label : ''}
                </span>
              </button>
            );
          })}
        </div>
        {shown === undefined ? null : (
          <div
            aria-hidden="true"
            className="pointer-events-none absolute z-10 w-[220px] -translate-x-1/2 rounded-[8px] border border-line-strong bg-tip px-[11px] py-[9px] text-xs text-tip-on shadow-[0_8px_24px_rgba(0,0,0,0.28)]"
            // Right over its column, but not over the edge of the chart.
            style={{
              bottom: `calc(${(100 * totals[shown]) / top}% + 10px)`,
              left: `clamp(110px, ${(100 * (shown + 0.5)) / slots.length}%, calc(100% - 110px))`,
            }}
          >
            <div className="flex min-h-5 items-center justify-between gap-4">
              <span>{slots[shown].name}</span>
              <strong className="font-semibold">{text(shown)}</strong>
            </div>
            {[...drawn].reverse().map(({ color, id, name, values }) =>
              values[shown] > 0 ? (
                <div key={id} className="flex min-h-5 items-center gap-2">
                  <Dot color={color} />
                  <span className="min-w-0 flex-1 truncate">{name}</span>
                  <span>{write(values[shown])}</span>
                </div>
              ) : null
            )}
            {marks
              .filter(({ slot }) => slot === shown)
              .map((mark) => (
                <div key={mark.text} className="flex min-h-5 items-center gap-2">
                  <Diamond />
                  <span className="min-w-0 flex-1">{mark.text}</span>
                </div>
              ))}
          </div>
        )}
      </div>
      <Legend>
        {drawn.map(({ color, id, name }) => (
          <LegendItem key={id} color={color}>
            {name}
          </LegendItem>
        ))}
        {marks.length > 0 ? <LegendItem>{marksName}</LegendItem> : null}
      </Legend>
    </div>
  );
}
