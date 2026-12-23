import type { ReactNode } from 'react';
import { linePaths } from './scale';

const WIDTH = 120;
const HEIGHT = 34;

// From 1417 to 1799 px, four cards stand in a row that has little room.
const AT_THE_SIDE =
  'absolute right-4 w-[42%] min-[1417px]:max-[1799px]:w-[34%] max-[616px]:static max-[616px]:mt-2 max-[616px]:w-full';

// A long value, such as the name of a model, ends before the drawing at the side.
const BESIDE =
  'max-w-[calc(58%-20px)] min-[1417px]:max-[1799px]:max-w-[calc(66%-20px)] max-[616px]:max-w-none';

/** A small line over the days of a number. The large chart has its values. */
export function TrendLine({ color, values }: { color: string; values: readonly number[] }) {
  const { area, line } = linePaths(values, Math.max(...values, 1e-9), WIDTH, HEIGHT);
  return (
    <svg
      aria-hidden="true"
      viewBox={`0 -2 ${WIDTH} ${HEIGHT + 4}`}
      preserveAspectRatio="none"
      className={`top-[18px] h-[42px] ${AT_THE_SIDE}`}
    >
      <path d={area} fill={color} opacity={0.16} />
      <path
        d={line}
        fill="none"
        stroke={color}
        strokeWidth={1.6}
        strokeLinejoin="round"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  );
}

/** What a number is made of, as one bar. */
export function PartsBar({
  colors,
  parts,
}: {
  /** One for each part. Without them, the parts are kinds of tokens. */
  colors?: readonly string[];
  parts: readonly number[];
}) {
  return (
    <span aria-hidden="true" className={`top-9 flex h-2 gap-0.5 ${AT_THE_SIDE}`}>
      {parts.map((part, index) =>
        part > 0 ? (
          <span
            key={index}
            className="min-w-[2px] rounded-[2px]"
            style={{
              background: colors?.[index] ?? `var(--part-${index + 1})`,
              flexGrow: part,
              flexBasis: 0,
            }}
          />
        ) : null
      )}
    </span>
  );
}

/** One number of the period. A click shows it in the large chart. */
export function NumberCard({
  children,
  name,
  note,
  noteTone = 'text-fg-3',
  onPick,
  picked,
  value,
}: {
  /** A `TrendLine` or a `PartsBar`. */
  children?: ReactNode;
  name: string;
  note?: ReactNode;
  noteTone?: 'text-fg-3' | 'text-ok' | 'text-err';
  /** Without it, the card is only a number. */
  onPick?: () => void;
  picked?: boolean;
  value: string;
}) {
  const besides = children ? BESIDE : '';
  const Tag = onPick ? 'button' : 'div';
  return (
    <Tag
      {...(onPick ? { type: 'button', 'aria-pressed': picked, onClick: onPick } : {})}
      className="relative flex min-w-0 flex-col overflow-hidden rounded-[10px] border border-line bg-panel px-4 pb-3 pt-[13px] text-left tabular-nums [button&]:hover:border-line-strong aria-pressed:border-fg-3 aria-pressed:bg-hover max-[616px]:px-3"
    >
      <span className="text-xs font-medium text-fg-2">{name}</span>
      <span
        title={value}
        className={`mt-0.5 truncate text-[28px] font-semibold leading-9 tracking-[-0.025em] text-fg max-[616px]:text-2xl min-[1417px]:max-[1799px]:text-2xl ${besides}`}
      >
        {value}
      </span>
      {children}
      <span className={`mt-2 w-full text-xs ${noteTone}`}>{note}</span>
    </Tag>
  );
}

/** The number cards of a page, beside each other when they have room. */
export function NumberCards({ children, label }: { children: ReactNode; label: string }) {
  return (
    <div
      role="group"
      aria-label={label}
      className="grid grid-cols-2 gap-3 min-[1417px]:grid-cols-4"
    >
      {children}
    </div>
  );
}
