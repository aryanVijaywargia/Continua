import { useState, type KeyboardEvent } from 'react';
import { Link } from 'react-router-dom';

export interface HeatCell {
  sessions: number;
  withProblems: number;
  /** All of it in words. */
  name: string;
  /** What a click opens. Without it, there is nothing to see. */
  to?: string;
}

/** What the color of a square says. */
export type HeatBy = 'sessions' | 'problems';

const STEPS = 4;
const PROBLEM_STEPS = [0.2, 0.4, 0.6];
const WEEKDAYS = ['Mon', '', 'Wed', '', 'Fri', '', 'Sun'];

/** `most` is the largest number of sessions in a square of the map. */
function heatColor({ sessions, withProblems }: HeatCell, by: HeatBy, most: number): string {
  if (sessions === 0) return 'var(--heat-0)';
  if (by === 'sessions') {
    return `var(--heat-${Math.min(STEPS, Math.max(1, Math.ceil((sessions / most) * STEPS)))})`;
  }
  if (withProblems === 0) return 'var(--bar)';
  const step = PROBLEM_STEPS.findIndex((share) => withProblems / sessions <= share);
  return `var(--hurt-${step === -1 ? STEPS : step + 1})`;
}

/** One very busy day must not make all the others pale, so the strongest color starts earlier. */
function usualMost(cells: readonly HeatCell[]): number {
  const counts = cells
    .flatMap(({ sessions }) => (sessions > 0 ? [sessions] : []))
    .sort((a, b) => a - b);
  return Math.max(STEPS, counts[Math.floor((counts.length - 1) * 0.95)] ?? 0);
}

/** How many days each arrow key goes on. The weeks are columns. */
const MOVES: Record<string, number> = {
  ArrowUp: -1,
  ArrowDown: 1,
  ArrowLeft: -7,
  ArrowRight: 7,
};

const SQUARE = 'block aspect-square w-full rounded-[3px]';
const RING = 'hover:outline hover:outline-[1.5px] hover:outline-fg';

/**
 * The weeks from left to right, each a column from Monday to Sunday. The last one can be short. The
 * map is one stop of the Tab key, and the arrow keys go from day to day.
 */
export function DayMap({
  by,
  label,
  weeks,
}: {
  by: HeatBy;
  label: string;
  weeks: ReadonlyArray<{
    key: string;
    /** The name of the month above its first week. */
    month?: string;
    days: readonly HeatCell[];
  }>;
}) {
  const all = weeks.flatMap(({ days }) => days);
  const most = usualMost(all);
  const [picked, setPicked] = useState<string>();
  const links = all.flatMap(({ name, to }) => (to ? name : []));
  const stop = picked !== undefined && links.includes(picked) ? picked : links.at(-1);

  const move = (event: KeyboardEvent<HTMLDivElement>) => {
    const days = MOVES[event.key];
    if (!days) return;
    event.preventDefault();
    let at = all.findIndex(({ name }) => name === stop) + days;
    while (all[at] && !all[at].to) at += days;
    if (!all[at]) return;
    const squares = event.currentTarget.querySelectorAll('a');
    squares[links.indexOf(all[at].name)].focus();
  };

  return (
    <div
      role="group"
      aria-label={label}
      onKeyDown={move}
      className="flex gap-[3px] text-[11px] text-fg-3"
    >
      <div
        aria-hidden="true"
        className="grid shrink-0 grid-rows-[16px_repeat(7,1fr)] gap-[3px] pr-[5px]"
      >
        <span />
        {WEEKDAYS.map((name, index) => (
          <span key={index} className="flex items-center leading-none">
            {name}
          </span>
        ))}
      </div>
      {weeks.map(({ days, key, month }) => (
        <div
          key={key}
          className="grid min-w-0 flex-1 grid-rows-[16px_repeat(7,auto)] content-start gap-[3px]"
        >
          <span aria-hidden="true" className="w-0 whitespace-nowrap leading-[14px]">
            {month}
          </span>
          {days.map((day) => {
            const style = { background: heatColor(day, by, most) };
            return day.to ? (
              <Link
                key={day.name}
                to={day.to}
                tabIndex={day.name === stop ? 0 : -1}
                onFocus={() => setPicked(day.name)}
                title={day.name}
                aria-label={day.name}
                className={`${SQUARE} ${RING}`}
                style={style}
              />
            ) : (
              <span key={day.name} title={day.name} className={SQUARE} style={style} />
            );
          })}
        </div>
      ))}
    </div>
  );
}

/** The hours of the week, one line for each day from Monday to Sunday. */
export function HourMap({
  by,
  days,
  label,
}: {
  by: HeatBy;
  /** Seven days with 24 hours each. */
  days: ReadonlyArray<readonly HeatCell[]>;
  label: string;
}) {
  const most = usualMost(days.flat());
  return (
    <>
      <div role="img" aria-label={label} className="text-[11px] text-fg-3">
        <div className="grid h-[19px] grid-cols-4 pl-[34px] leading-[14px]">
          {[0, 6, 12, 18].map((hour) => (
            <span key={hour}>{hour}</span>
          ))}
        </div>
        {days.map((hours, index) => (
          <div
            key={index}
            className="mb-[3px] grid grid-cols-[31px_repeat(24,minmax(0,1fr))] items-center gap-[3px]"
          >
            <span className="h-0 leading-[0]">{WEEKDAYS[index]}</span>
            {hours.map((hour) => (
              <span
                key={hour.name}
                title={hour.name}
                className={`${SQUARE} ${RING}`}
                style={{ background: heatColor(hour, by, most) }}
              />
            ))}
          </div>
        ))}
      </div>
      {/* The squares have no text of their own. */}
      <ul className="sr-only">
        {days
          .flat()
          .map(({ name, sessions }) => (sessions > 0 ? <li key={name}>{name}</li> : null))}
      </ul>
    </>
  );
}

/** The colors of a map from few to many. */
export function HeatLegend({ by }: { by: HeatBy }) {
  const colors =
    by === 'sessions'
      ? [0, 1, 2, 3, 4].map((step) => `var(--heat-${step})`)
      : ['var(--bar)', ...[1, 2, 3, 4].map((step) => `var(--hurt-${step})`)];
  return (
    <span className="inline-flex items-center gap-2 text-xs text-fg-3">
      {by === 'sessions' ? 'Fewer' : 'No problem'}
      <span aria-hidden="true" className="flex gap-[3px]">
        {colors.map((color) => (
          <span
            key={color}
            className="h-[11px] w-[11px] rounded-[3px]"
            style={{ background: color }}
          />
        ))}
      </span>
      {by === 'sessions' ? 'More' : 'Most of them'}
    </span>
  );
}
