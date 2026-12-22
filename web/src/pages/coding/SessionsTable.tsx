import { useEffect, useRef, type MouseEvent } from 'react';
import { ArrowDown } from 'lucide-react';
import { Link, useNavigate } from 'react-router-dom';
import type { CodingSession, CodingSessionSort } from '../../api/coding';
import { isTypingTarget } from '../traces/keyboard';
import { Dot, NUMBER, TD, TH } from './kit';
import { MatchText } from './parts';
import {
  AGENT_NAMES,
  costText,
  factText,
  longDuration,
  matchName,
  matchPath,
  modelName,
  NO_COST,
  plural,
  problemOf,
  PROBLEM_WORDS,
  sessionPath,
  uncheckedText,
  UNTITLED_SESSION,
  whenText,
  type ProblemFact,
} from './words';

const ROW_STEPS: Record<string, number> = { j: 1, k: -1 };
/** On a phone the row keeps the request, the outcome, the project and the length. */
const WIDE = 'hidden md:table-cell';
/** With the side menu there is room for all columns only from here. */
const WIDEST = 'hidden min-[1280px]:table-cell';

/**
 * Sessions, one in a row. The whole row opens the session. With `keys`, J, K and Enter work as
 * in the traces table.
 */
export function SessionsTable({
  keys = false,
  label,
  onSort,
  q = '',
  sessions,
  sort,
}: {
  keys?: boolean;
  label: string;
  /** Gets the order that a click on a column asks for: undefined for the newest first. */
  onSort?: (sort: CodingSessionSort | undefined) => void;
  /** The text that the person searches for, or ''. */
  q?: string;
  sessions: readonly CodingSession[];
  /** By the longest wait, the column of the length shows the wait. */
  sort?: CodingSessionSort;
}) {
  const byWait = sort === 'longest_wait';
  const bodyRef = useRef<HTMLTableSectionElement>(null);

  useEffect(() => {
    if (!keys) return;
    const moveFocus = (event: KeyboardEvent) => {
      const step = ROW_STEPS[event.key];
      if (!step || event.metaKey || event.ctrlKey || event.altKey || isTypingTarget(event.target)) {
        return;
      }
      const rows = Array.from(
        bodyRef.current?.querySelectorAll<HTMLElement>('tr[data-session-row]') ?? []
      );
      if (rows.length === 0) return;
      event.preventDefault();
      const current = rows.findIndex((row) => row.contains(document.activeElement));
      rows[current === -1 ? 0 : Math.min(rows.length - 1, Math.max(0, current + step))].focus();
    };
    window.addEventListener('keydown', moveFocus);
    return () => window.removeEventListener('keydown', moveFocus);
  }, [keys]);

  return (
    <table aria-label={label} className="w-full table-fixed border-separate border-spacing-0">
      <thead className="max-md:sr-only">
        <tr>
          <th scope="col" className={`${TH} w-[132px] ${WIDE}`}>
            When
          </th>
          <th scope="col" className={TH}>
            You asked
          </th>
          <th scope="col" className={`${TH} ${WIDE} w-[24%] min-[1280px]:w-[21%]`}>
            What went wrong
          </th>
          <th scope="col" className={`${TH} ${WIDE} w-[17%] min-[1280px]:w-[14%]`}>
            Project
          </th>
          <th scope="col" className={`${TH} ${WIDEST} w-[116px]`}>
            Model
          </th>
          <NumberHead
            className={`${WIDE} ${byWait ? 'w-[112px]' : 'w-[88px]'}`}
            onSort={onSort}
            sort={byWait ? 'longest_wait' : 'length'}
            sorted={sort}
          >
            {byWait ? 'Longest wait' : 'Worked'}
          </NumberHead>
          <NumberHead
            className={`${WIDEST} w-[92px]`}
            onSort={onSort}
            sort="estimated_cost"
            sorted={sort}
            title="Estimated from list prices"
          >
            Cost
          </NumberHead>
        </tr>
      </thead>
      <tbody ref={bodyRef}>
        {sessions.map((session) => (
          <SessionRow
            key={session.id}
            ms={byWait ? (session.longest_wait_ms ?? 0) : session.length_ms}
            q={q}
            session={session}
          />
        ))}
      </tbody>
    </table>
  );
}

/** The head of a column of numbers. A click puts the largest first, and one more the newest. */
function NumberHead({
  children,
  className,
  onSort,
  sort,
  sorted,
  title,
}: {
  children: string;
  className: string;
  onSort?: (sort: CodingSessionSort | undefined) => void;
  sort: CodingSessionSort;
  sorted?: CodingSessionSort;
  title?: string;
}) {
  const isSorted = sort === sorted;
  return (
    <th
      scope="col"
      aria-sort={isSorted ? 'descending' : undefined}
      title={title}
      className={`${TH} ${NUMBER} ${className}`}
    >
      {onSort ? (
        <button
          type="button"
          onClick={() => onSort(isSorted ? undefined : sort)}
          className={`group/sort inline-flex min-h-[24px] items-center gap-0.5 rounded-[4px] hover:text-fg ${
            isSorted ? 'text-fg' : ''
          }`}
        >
          <ArrowDown
            aria-hidden="true"
            className={`h-3 w-3 ${isSorted ? '' : 'opacity-0 group-hover/sort:opacity-60'}`}
          />
          {children}
        </button>
      ) : (
        children
      )}
    </th>
  );
}

function SessionRow({ ms, q, session }: { ms: number; q: string; session: CodingSession }) {
  const navigate = useNavigate();
  const { found } = session;
  const path = found && q ? matchPath(session.id, found.best, q) : sessionPath(session.id);
  const openRow = (event: MouseEvent<HTMLTableRowElement>) => {
    const onLink = (event.target as Element).closest('a, button') !== null;
    if (!onLink && !window.getSelection()?.toString()) navigate(path);
  };
  const cost = costText(session.estimated_cost);

  return (
    <tr
      data-session-row
      tabIndex={-1}
      onClick={openRow}
      onKeyDown={(event) => {
        if (event.key === 'Enter' && event.target === event.currentTarget) navigate(path);
      }}
      className="group cursor-pointer hover:bg-hover focus-visible:bg-sel focus-visible:!outline-offset-[-2px]"
    >
      <td className={`${TD} ${WIDE} whitespace-nowrap text-fg-2`}>
        {whenText(session.last_activity_at)}
      </td>
      <th scope="row" className={`${TD} text-left font-normal`}>
        <Link
          to={path}
          title={session.title}
          className="block truncate font-medium text-fg underline-offset-[3px] group-hover:underline max-md:line-clamp-2 max-md:whitespace-normal"
        >
          {session.title ?? UNTITLED_SESSION}
        </Link>
        {session.live ? <LiveMark /> : null}
        {session.numbers_checked ? null : (
          <span className="block text-xs text-warn" title={uncheckedText(session)}>
            numbers not checked
          </span>
        )}
        {found ? (
          <p className="m-0 mb-1 mt-0.5 line-clamp-2 text-xs text-fg-2 [overflow-wrap:anywhere]">
            <span className="text-fg-3">
              {found.total > 1 ? `${plural(found.total, 'place')}, ` : ''}
              {matchName(found.best)}:{' '}
            </span>
            <MatchText match={found.best} />
          </p>
        ) : null}
        <div className="mt-0.5 text-xs md:hidden">
          <Outcome session={session} />
          <span className="mb-1 mt-0.5 block text-fg-3">
            {session.repository.name}, {longDuration(ms)}, {whenText(session.last_activity_at)}
          </span>
        </div>
      </th>
      <td className={`${TD} ${WIDE}`}>
        <Outcome session={session} />
      </td>
      <td className={`${TD} ${WIDE} text-fg-2`}>
        <span className="block truncate" title={session.repository.name}>
          {session.repository.name}
        </span>
      </td>
      <td className={`${TD} ${WIDEST} text-fg-2`}>
        <Models session={session} />
      </td>
      <td className={`${TD} ${NUMBER} ${WIDE} text-fg-2`}>{longDuration(ms)}</td>
      <td className={`${TD} ${NUMBER} ${WIDEST} ${cost === NO_COST ? 'text-fg-3' : 'text-fg-2'}`}>
        {cost}
      </td>
    </tr>
  );
}

/** The first model, and how many more there are. The tooltip names the agent and all of them. */
function Models({ session: { agent, models } }: { session: CodingSession }) {
  const names = models.map(modelName);
  return (
    <span className="flex" title={`${AGENT_NAMES[agent]}: ${names.join(', ') || 'not recorded'}`}>
      <span className="sr-only">{AGENT_NAMES[agent]}, </span>
      <span className="truncate">{names[0] ?? 'not recorded'}</span>
      {names.length > 1 ? (
        <span className="shrink-0 pl-1.5 text-fg-3">
          <span aria-hidden="true">+{names.length - 1}</span>
          <span className="sr-only">and {names.length - 1} more</span>
        </span>
      ) : null}
    </span>
  );
}

/** What went wrong in a session, or that nothing was seen. Red is only for a problem. */
export function Outcome({ session }: { session: CodingSession }) {
  const problem = problemOf(session);
  if (!problem) return <span className="sr-only">Nothing seen</span>;
  return (
    <span className="flex min-w-0 items-center gap-2" title={factText(problem)}>
      <Dot />
      <span className="truncate text-fg">
        {upperFirst(PROBLEM_WORDS[problem.kind as ProblemFact].short)}
      </span>
    </span>
  );
}

const upperFirst = (text: string) => text[0].toUpperCase() + text.slice(1);

/** The block of the charts, for a legend or a row. */
export function OutcomeMark({ bad }: { bad: boolean }) {
  return (
    <span
      aria-hidden="true"
      className={`inline-block h-[7px] w-[7px] shrink-0 self-center rounded-full ${bad ? 'bg-alarm' : 'bg-block'}`}
    />
  );
}

export function LiveMark() {
  return (
    <span className="inline-flex shrink-0 items-center gap-2 text-xs font-medium text-accent">
      <span aria-hidden="true" className="relative h-[7px] w-[7px] rounded-full bg-accent">
        <span
          className="absolute -inset-0.5 rounded-full bg-accent opacity-25 motion-reduce:hidden"
          style={{ animation: 'continua-pulse 1.6s ease-out infinite' }}
        />
      </span>
      working now
    </span>
  );
}
