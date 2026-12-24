/** The parts of an overview: numbers above panels, each panel with one question and named rows. */

import { useId, type ReactNode } from 'react';
import { ArrowUpRight } from 'lucide-react';
import { Link, type To } from 'react-router-dom';
import { Dot, SectionTitle, TEXT_LINK } from './kit';
import type { PageShow } from './words';

const TAB =
  'inline-flex min-h-[28px] items-center gap-1.5 rounded-[6px] px-2.5 text-xs font-medium text-fg-2 hover:bg-hover hover:text-fg aria-[current=page]:bg-sel aria-[current=page]:text-fg max-md:min-h-[40px]';

/** The parts of a page: its overview, and the lists that the overview leads to. */
export function PageTabs({
  label,
  show,
  tabs,
  toDo,
}: {
  label: string;
  show?: PageShow;
  /** What the person can do about it is on the page of the suggestions. */
  toDo?: { count: number; to: To };
  tabs: ReadonlyArray<{ count?: number; name: string; of?: PageShow; to: To }>;
}) {
  return (
    <nav aria-label={label} className="flex gap-1 pb-3">
      {tabs.map(({ count, name, of, to }) => (
        <Link key={name} to={to} aria-current={of === show ? 'page' : undefined} className={TAB}>
          {name}
          {count ? <span className="tabular-nums text-fg-3">{count}</span> : null}
        </Link>
      ))}
      {toDo ? (
        <Link to={toDo.to} className={`${TAB} ml-1 border border-line-strong`}>
          To do
          {toDo.count > 0 ? <span className="tabular-nums text-fg-3">{toDo.count}</span> : null}
          <span className="sr-only">, in Suggestions</span>
          <ArrowUpRight aria-hidden="true" className="h-3 w-3 text-fg-3" />
        </Link>
      ) : null}
    </nav>
  );
}

export const Tiles = ({ children }: { children: ReactNode }) => (
  <ul className="m-0 grid list-none grid-cols-2 gap-2.5 p-0 min-[1260px]:grid-cols-4">
    {children}
  </ul>
);

const TILE =
  'flex h-full items-center gap-2.5 rounded-[10px] border border-line bg-panel px-3.5 py-1';

/** One number that asks for something, or that says how much of all is used. */
export function Tile({
  ask,
  count,
  hint,
  mark,
  name,
  to,
}: {
  /** What a click is for, such as "Repair". */
  ask?: string;
  count: string;
  /** More about the number, for the pointer and for a screen reader. */
  hint?: string;
  mark?: string;
  name: string;
  to?: To;
}) {
  const all = (
    <>
      <span className="text-[22px] font-semibold leading-8 tabular-nums tracking-[-0.02em]">
        {count}
      </span>
      {mark ? <Dot color={mark} /> : null}
      <span className="min-w-0 text-xs leading-[1.35] text-fg-2">{name}</span>
      {ask && mark ? (
        <span className="ml-auto text-xs font-medium underline decoration-fg-3 underline-offset-[3px] max-md:hidden">
          {ask}
        </span>
      ) : null}
      {hint ? <span className="sr-only">{hint}</span> : null}
    </>
  );
  return (
    <li title={hint}>
      {to ? (
        <Link to={to} className={`hover:border-line-strong ${TILE}`}>
          {all}
        </Link>
      ) : (
        <div className={TILE}>{all}</div>
      )}
    </li>
  );
}

export function Panel({
  children,
  className = '',
  more,
  says,
  title,
}: {
  children: ReactNode;
  className?: string;
  /** At its end: what the colors mean, or a link to the rest. */
  more?: ReactNode;
  /** What the rows show, in one short sentence. */
  says?: ReactNode;
  title: string;
}) {
  const id = useId();
  return (
    <section
      aria-labelledby={id}
      className={`flex min-w-0 flex-col rounded-[10px] border border-line bg-panel px-3.5 pb-2.5 pt-2.5 ${className}`}
    >
      <SectionTitle id={id}>{title}</SectionTitle>
      {says ? <p className="m-0 mb-1.5 text-xs leading-[1.4] text-fg-3">{says}</p> : null}
      {children}
      {more ? (
        <div className="mt-auto flex flex-wrap items-center gap-x-3 pt-1.5 text-[11px] leading-[16px] text-fg-3">
          {more}
        </div>
      ) : null}
    </section>
  );
}

/** The link to the rows for which there is no room, at the end of the line. */
export const More = ({ children, to }: { children: ReactNode; to: To }) => (
  <Link to={to} className={`ml-auto ${TEXT_LINK}`}>
    {children}
  </Link>
);

export const None = ({ children }: { children: ReactNode }) => (
  <p className="m-0 text-xs text-fg-2">{children}</p>
);

export const Key = ({ children, color }: { children: ReactNode; color: string }) => (
  <span className="inline-flex items-center gap-1.5">
    <Dot color={color} />
    {children}
  </span>
);

/**
 * The rows of a panel share their columns. A column of numbers is as wide as the longest one, so that none is
 * cut or stands in another column. A name gets the room that it needs, and the bars get the rest.
 */
export const ROWS = 'm-0 grid list-none gap-x-3 p-0';
export const ROW = 'col-span-full grid grid-cols-subgrid items-center';

export const ROW_NAME = 'min-w-0 font-mono text-[11.5px] leading-[19px] hover:underline';
export const ROW_NOTE = 'whitespace-nowrap text-right text-[11.5px] tabular-nums text-fg-2';

export interface RowBar {
  color: string;
  value: number;
}

/** With so few, a person can count the blocks. */
const COUNTED = 10;

/** A bar with up to a few parts. A small count is as many blocks. */
export function CountBar({
  hasTrack = false,
  isThin = false,
  most,
  parts,
  says,
}: {
  /** Shows what is missing to the most. */
  hasTrack?: boolean;
  isThin?: boolean;
  /** What the whole width stands for. */
  most: number;
  parts: readonly RowBar[];
  says: string;
}) {
  const isCounted =
    !hasTrack && most <= COUNTED && parts.every(({ value }) => Number.isInteger(value));
  const all = parts.reduce((sum, { value }) => sum + value, 0);
  const track = hasTrack ? [{ color: 'var(--heat-0)', value: Math.max(0, most - all) }] : [];
  const blocks = [...parts, ...track].flatMap(({ color, value }) =>
    isCounted
      ? Array.from({ length: value }, () => ({ color, width: 100 / COUNTED }))
      : value > 0
        ? [{ color, width: (100 * value) / most }]
        : []
  );
  return (
    <span
      role="img"
      aria-label={says}
      title={says}
      className={`flex gap-px ${isThin ? 'h-[6px]' : 'h-[10px]'}`}
    >
      {blocks.map(({ color, width }, index) => (
        <span
          key={index}
          className="min-w-[3px] rounded-[2px]"
          style={{ background: color, width: `${width}%` }}
        />
      ))}
    </span>
  );
}
