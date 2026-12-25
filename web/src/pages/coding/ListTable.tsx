/** A dense table of many things with the same facts: sort it, search it, or see only a part of it. */

import { useState, type CSSProperties, type ReactNode } from 'react';
import { ArrowDown, ArrowUp } from 'lucide-react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { QUIET_ACTION } from './kit';
import { SearchBox } from './SearchBox';

export interface Column<Row> {
  id: string;
  title: string;
  /** What it is sorted by. What nobody knows is at the end, both ways. */
  by: (row: Row) => number | string | undefined;
  cell: (row: Row) => ReactNode;
  /** Of the room that the numbers leave, for a column of words. What has no room is cut. */
  share?: number;
  /** A number, a date or a bar is as wide as it needs, and never cut. */
  isNumber?: boolean;
  /** Fixed short words, which are never cut either. */
  isWhole?: boolean;
  /** Only where there is room: not on a phone, and not beside an open one. */
  isExtra?: boolean;
}

export interface Filter<Row> {
  id: string;
  name: string;
  has: (row: Row) => boolean;
}

/** So many rows are in view before the person asks for more. */
const FIRST = 50;

const CHIP =
  'inline-flex min-h-[28px] items-center gap-1.5 rounded-[6px] px-2 text-xs font-medium text-fg-3 hover:bg-hover hover:text-fg aria-pressed:bg-sel aria-pressed:text-fg max-md:min-h-[40px]';

export function ListTable<Row>({
  children,
  columns,
  filters = [],
  isNarrow = false,
  keyOf,
  label,
  nameOf,
  picked,
  rows,
  sort: first,
  toOf,
  what,
}: {
  /** In front of the search, such as a choice between tables. */
  children?: ReactNode;
  /** The first one has the name, with its link. */
  columns: ReadonlyArray<Column<Row>>;
  filters?: ReadonlyArray<Filter<Row>>;
  /** With one of them open beside it. */
  isNarrow?: boolean;
  keyOf: (row: Row) => string;
  label: string;
  nameOf: (row: Row) => string;
  /** The key of the open one. */
  picked?: string;
  rows: readonly Row[];
  /** The id of a column. With a minus, the largest comes first. */
  sort: string;
  /** Where a click on a row leads. */
  toOf: (row: Row) => string | undefined;
  /** Such as "skill", for the search. */
  what: string;
}) {
  // In the address, so that the way back from one of them finds the table as it was.
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const [all, setAll] = useState(false);
  const set = (name: string, value: string | undefined) =>
    setParams(
      (old) => {
        const next = new URLSearchParams(old);
        if (value) next.set(name, value);
        else next.delete(name);
        return next;
      },
      { replace: true }
    );
  const text = params.get('q') ?? '';
  const words = text.toLowerCase();
  const parts = filters.filter(({ has }) => rows.some(has));
  const part = parts.find(({ id }) => id === params.get('from'));
  const wanted = params.get('sort') ?? first;
  const isDown = wanted.startsWith('-');
  const sorted = columns.find(({ id }) => id === wanted.replace('-', '')) ?? columns[0];
  const found = rows
    .filter((row) => nameOf(row).toLowerCase().includes(words) && (!part || part.has(row)))
    .sort(
      (a, b) => compare(sorted.by(a), sorted.by(b), isDown) || nameOf(a).localeCompare(nameOf(b))
    );
  const shown = all ? found : found.slice(0, FIRST);
  const seen = columns.filter(({ isExtra }) => !isNarrow || !isExtra);
  const hide = ({ isExtra }: Column<Row>) => (isExtra ? 'max-md:hidden' : '');
  const widths = widthsOf(seen);
  const onPhone = widthsOf(seen.filter(({ isExtra }) => !isExtra));
  return (
    <div className="min-w-0">
      <div className="mb-2.5 flex flex-wrap items-center gap-x-3 gap-y-2">
        {children}
        <div className="w-[230px] max-md:w-full">
          <SearchBox
            label={`Find a ${what}`}
            placeholder={`Find a ${what}`}
            onChange={(value) => set('q', value)}
            value={text}
          />
        </div>
        {parts.length > 1 ? (
          <div role="group" aria-label="Show only" className="flex flex-wrap gap-0.5">
            <button
              type="button"
              aria-pressed={!part}
              className={CHIP}
              onClick={() => set('from', undefined)}
            >
              All <span className="tabular-nums text-fg-3">{rows.length}</span>
            </button>
            {parts.map(({ has, id, name }) => (
              <button
                key={id}
                type="button"
                aria-pressed={id === part?.id}
                className={CHIP}
                onClick={() => set('from', id)}
              >
                {name} <span className="tabular-nums text-fg-3">{rows.filter(has).length}</span>
              </button>
            ))}
          </div>
        ) : null}
      </div>
      <div className="rounded-[10px] border border-line bg-panel px-1.5 pb-1.5">
        <table
          aria-label={label}
          hidden={found.length === 0}
          className="w-full border-separate border-spacing-0 text-xs"
        >
          <thead>
            <tr>
              {seen.map((column) => {
                const { id, isNumber, title } = column;
                const isSorted = column === sorted;
                const Arrow = isDown ? ArrowDown : ArrowUp;
                // Numbers are looked at from the largest one, names from the first letter.
                const next = isSorted ? (isDown ? id : `-${id}`) : isNumber ? `-${id}` : id;
                return (
                  <th
                    key={id}
                    scope="col"
                    aria-sort={isSorted ? (isDown ? 'descending' : 'ascending') : undefined}
                    style={
                      { '--width': widths(column), '--on-phone': onPhone(column) } as CSSProperties
                    }
                    className={`sticky top-[var(--top)] z-10 h-[32px] w-[var(--width)] border-b border-line bg-panel px-2 font-medium first:rounded-tl-[10px] last:rounded-tr-[10px] max-md:w-[var(--on-phone)] ${isNumber ? 'text-right' : 'text-left'} ${hide(column)}`}
                  >
                    <button
                      type="button"
                      onClick={() => set('sort', next === first ? undefined : next)}
                      className={`inline-flex max-w-full items-center gap-1 whitespace-nowrap hover:text-fg max-md:min-h-[40px] ${isSorted ? 'text-fg' : 'text-fg-3'}`}
                    >
                      {title}
                      {isSorted ? <Arrow aria-hidden="true" className="h-3 w-3 shrink-0" /> : null}
                    </button>
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody>
            {shown.map((row) => {
              const key = keyOf(row);
              const to = toOf(row);
              return (
                <tr
                  key={key}
                  aria-current={key === picked ? 'true' : undefined}
                  // The name is the link for the keyboard. The rest of the row only makes it larger.
                  onClick={(event) => {
                    if (!to || (event.target as Element).closest('a, button')) return;
                    if (window.getSelection()?.toString()) return;
                    navigate(to, { replace: picked !== undefined });
                  }}
                  className={`${to ? 'cursor-pointer' : ''} ${key === picked ? 'bg-sel' : 'hover:bg-hover'}`}
                >
                  {seen.map((column, place) => {
                    const Cell = place === 0 ? 'th' : 'td';
                    return (
                      <Cell
                        key={column.id}
                        scope={place === 0 ? 'row' : undefined}
                        className={`h-[30px] whitespace-nowrap border-b border-line px-2 font-normal max-md:h-11 [tr:last-child>&]:border-b-0 ${column.isNumber ? 'text-right tabular-nums' : column.isWhole ? 'text-left' : 'max-w-0 truncate text-left'} ${hide(column)}`}
                      >
                        {column.cell(row)}
                      </Cell>
                    );
                  })}
                </tr>
              );
            })}
          </tbody>
        </table>
        {found.length === 0 ? (
          <p role="status" className="m-0 px-2 py-3 text-fg-2">
            {words ? `No ${what} here has “${text}” in its name.` : `No ${what} here.`}
          </p>
        ) : null}
      </div>
      {shown.length < found.length ? (
        <button type="button" className={`-ml-2 mt-1 ${QUIET_ACTION}`} onClick={() => setAll(true)}>
          Show all {found.length}
        </button>
      ) : null}
    </div>
  );
}

/** The shares fill the table, so that the other columns get no more than they need. */
function widthsOf<Row>(columns: ReadonlyArray<Column<Row>>) {
  const all = columns.reduce((sum, { share = 0 }) => sum + share, 0);
  return ({ share }: Column<Row>) => (share ? `${(100 * share) / all}%` : 'auto');
}

function compare(
  a: number | string | undefined,
  b: number | string | undefined,
  isDown: boolean
): number {
  if (a === undefined || b === undefined) return Number(a === undefined) - Number(b === undefined);
  const order =
    typeof a === 'number' && typeof b === 'number' ? a - b : String(a).localeCompare(String(b));
  return isDown ? -order : order;
}
