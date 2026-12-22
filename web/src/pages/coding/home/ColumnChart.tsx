import type { ReactNode } from 'react';
import type { Column } from './columns';

export const CHART_HEIGHT = 190;

/** One column for each part of the period over a common line, with the weekends shaded. */
export function ColumnChart({
  children,
  columns,
  label,
}: {
  /** What stands on the line in a column. */
  children: (column: Column, place: 'start' | 'middle' | 'end') => ReactNode;
  columns: readonly Column[];
  label: string;
}) {
  const wide = columns.length > 10;
  return (
    <ol aria-label={label} className="m-0 mt-4 flex list-none items-stretch p-0">
      {columns.map((column, index) => (
        <li
          key={column.key}
          className={`flex min-w-0 flex-1 flex-col ${column.isWeekend ? 'bg-soft' : ''}`}
        >
          <div
            className={`flex flex-1 flex-col justify-end border-b border-line-strong pt-6 ${wide ? 'px-[12%]' : 'px-[22%] max-md:px-[14%]'}`}
            style={{ minHeight: CHART_HEIGHT + 24 }}
          >
            {children(
              column,
              index < columns.length / 4
                ? 'start'
                : index >= (3 * columns.length) / 4
                  ? 'end'
                  : 'middle'
            )}
          </div>
          <div
            className={`flex h-7 items-center justify-center overflow-visible whitespace-nowrap text-xs ${
              column.isNow ? 'font-bold text-fg' : 'text-fg-3'
            }`}
          >
            {/* The name of a narrow column can be wider than the column. */}
            <span className={index === columns.length - 1 && wide ? 'self-center' : ''}>
              {column.label}
            </span>
          </div>
        </li>
      ))}
    </ol>
  );
}

const PLACES = {
  start: 'left-0',
  middle: 'left-1/2 -translate-x-1/2',
  end: 'right-0',
};

/** What a mark in a chart stands for, while the pointer or the focus is on it. */
export function Tooltip({
  children,
  place,
}: {
  children: ReactNode;
  place: 'start' | 'middle' | 'end';
}) {
  return (
    <span
      className={`pointer-events-none absolute bottom-[calc(100%+6px)] z-20 hidden w-max max-w-[240px] rounded-[7px] bg-tip px-2.5 py-1.5 text-left text-[12.5px] font-medium leading-[1.4] text-tip-on group-hover/mark:block group-focus-visible/mark:block ${PLACES[place]}`}
    >
      {children}
    </span>
  );
}
