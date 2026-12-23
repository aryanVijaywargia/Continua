import { Fragment, memo, useCallback, useEffect, useMemo, useRef, type MouseEvent } from 'react';
import { ArrowDown } from 'lucide-react';
import { Link, useNavigate } from 'react-router-dom';
import type { CodingSession, CodingSessionSort } from '../../../api/coding';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { isTypingTarget } from '../../traces/keyboard';
import { useModelColor } from '../home/useHomeChart';
import { Dot, NUMBER, TD, TH } from '../kit';
import { MatchText } from '../parts';
import { ProjectIcon } from '../ProjectIcon';
import { fullName, useProjectLook } from '../projectLook';
import { useTitleOf } from '../queries';
import { LiveMark, Outcome } from '../SessionsTable';
import {
  AGENT_NAMES,
  costText,
  dayText,
  matchName,
  matchPath,
  modelName,
  NO_COST,
  NO_RESULTS,
  plural,
  problemOf,
  sessionLength,
  sessionPath,
  uncheckedText,
  whenText,
} from '../words';

const KEYS: Record<string, number> = { j: 1, k: -1 };
/** On a phone the row keeps the request, the outcome, the project and the length. */
const WIDE = 'hidden md:table-cell';
/** The model and the cost need more room when a session stands beside the list. */
const WIDEST = {
  alone: 'hidden min-[1536px]:table-cell',
  beside: 'hidden min-[2160px]:table-cell',
};

const dayOf = (session: CodingSession) => {
  const day = whenText(session.last_activity_at).split(',')[0];
  return day === 'Today' || day === 'Yesterday'
    ? `${day}, ${dayText(new Date(session.last_activity_at))}`
    : day;
};

/** The sessions, day by day. With `onPick` a click shows one beside the list. */
export function SessionList({
  onPick,
  onSort,
  picked,
  q = '',
  sessions,
  sort,
}: {
  onPick?: (id: string) => void;
  onSort: (sort: CodingSessionSort | undefined) => void;
  picked?: string;
  q?: string;
  sessions: readonly CodingSession[];
  sort?: CodingSessionSort;
}) {
  const body = useRef<HTMLTableSectionElement>(null);
  const byWait = sort === 'longest_wait';
  const msOf = (session: CodingSession) =>
    byWait ? (session.longest_wait_ms ?? 0) : session.length_ms;
  const most = {
    ms: Math.max(1, ...sessions.map(msOf)),
    usd: Math.max(1e-9, ...sessions.map(({ estimated_cost }) => estimated_cost?.usd ?? 0)),
  };
  // A line that spans columns that are not there would take their room.
  const isMiddle = useMediaQuery('(min-width: 768px)');
  const isWide = useMediaQuery(onPick ? '(min-width: 2160px)' : '(min-width: 1536px)');
  const widest = onPick ? WIDEST.beside : WIDEST.alone;
  const columns = isWide ? 6 : isMiddle ? 4 : 1;
  const isByDay = !sort || sort === 'last_activity';

  const days = useMemo(() => sessions.map(dayOf), [sessions]);
  const colorOf = useModelColor();
  const lookOf = useProjectLook();
  // The same function each time, so that a pick draws only the two rows that change.
  const latestPick = useRef(onPick);
  latestPick.current = onPick;
  const pick = useCallback((id: string) => latestPick.current?.(id), []);

  useEffect(() => {
    const move = (event: KeyboardEvent) => {
      const step = KEYS[event.key];
      if (!step || event.metaKey || event.ctrlKey || event.altKey || isTypingTarget(event.target)) {
        return;
      }
      const rows = [...(body.current?.querySelectorAll<HTMLElement>('tr[data-session-row]') ?? [])];
      if (rows.length === 0) return;
      event.preventDefault();
      const focused = rows.findIndex((row) => row.contains(document.activeElement));
      const at = focused === -1 ? rows.findIndex((row) => row.dataset.picked === 'true') : focused;
      const next = rows[Math.min(rows.length - 1, Math.max(0, at + step))];
      next.focus();
      if (next.dataset.sessionRow) pick(next.dataset.sessionRow);
    };
    window.addEventListener('keydown', move);
    return () => window.removeEventListener('keydown', move);
  }, [pick]);

  return (
    <table aria-label="Sessions" className="w-full table-fixed border-separate border-spacing-0">
      <thead className="max-md:sr-only">
        <tr>
          <th scope="col" className={`${TH} !pl-2`}>
            You asked
          </th>
          <th
            scope="col"
            className={`${TH} ${WIDE} ${onPick ? 'w-[30%] min-[2160px]:w-[25%]' : 'w-[25%]'}`}
          >
            What went wrong
          </th>
          <th scope="col" className={`${TH} ${widest} w-[136px]`}>
            Model
          </th>
          <SortHead
            onSort={onSort}
            sort={byWait ? 'longest_wait' : 'length'}
            sorted={sort}
            className={`${WIDE} w-[108px]`}
          >
            {byWait ? 'Longest wait' : 'Worked'}
          </SortHead>
          <SortHead
            onSort={onSort}
            sort="estimated_cost"
            sorted={sort}
            className={`${widest} w-[96px]`}
          >
            Cost
          </SortHead>
          <th scope="col" className={`${TH} ${WIDE} ${NUMBER} w-[64px] !pr-2`}>
            Time
          </th>
        </tr>
      </thead>
      <tbody ref={body}>
        {sessions.map((session, index) => {
          const day = days[index];
          const isNewDay = isByDay && days[index - 1] !== day;
          return (
            <Fragment key={session.id}>
              {isNewDay ? (
                <tr>
                  <th
                    scope="colgroup"
                    colSpan={columns}
                    className="h-8 border-b border-line px-2 pt-2 text-left text-xs font-medium text-fg-3"
                  >
                    {day}
                  </th>
                </tr>
              ) : null}
              <SessionRow
                colorOf={colorOf}
                costShare={(session.estimated_cost?.usd ?? 0) / most.usd}
                lookOf={lookOf}
                ms={msOf(session)}
                msShare={msOf(session) / most.ms}
                onPick={onPick ? pick : undefined}
                picked={session.id === picked}
                q={q}
                session={session}
                showsDay={!isByDay}
              />
            </Fragment>
          );
        })}
      </tbody>
    </table>
  );
}

function SortHead({
  children,
  className,
  onSort,
  sort,
  sorted,
}: {
  children: string;
  className: string;
  onSort: (sort: CodingSessionSort | undefined) => void;
  sort: CodingSessionSort;
  sorted?: CodingSessionSort;
}) {
  const isSorted = sort === sorted;
  return (
    <th
      scope="col"
      aria-sort={isSorted ? 'descending' : undefined}
      className={`${TH} ${NUMBER} ${className}`}
    >
      <button
        type="button"
        onClick={() => onSort(isSorted ? undefined : sort)}
        className={`group/sort inline-flex min-h-[24px] items-center gap-0.5 rounded-[4px] hover:text-fg ${isSorted ? 'text-fg' : ''}`}
      >
        <ArrowDown
          aria-hidden="true"
          className={`h-3 w-3 ${isSorted ? '' : 'opacity-0 group-hover/sort:opacity-60'}`}
        />
        {children}
      </button>
    </th>
  );
}

const CELL = `${TD} !h-[50px]`;

const SessionRow = memo(function SessionRow({
  colorOf,
  costShare,
  lookOf,
  ms,
  msShare,
  onPick,
  picked,
  q,
  session,
  showsDay,
}: {
  colorOf: (model: string) => string;
  costShare: number;
  lookOf: ReturnType<typeof useProjectLook>;
  ms: number;
  msShare: number;
  onPick?: (id: string) => void;
  picked: boolean;
  q: string;
  session: CodingSession;
  showsDay: boolean;
}) {
  const navigate = useNavigate();
  const titleOf = useTitleOf();
  const widest = onPick ? WIDEST.beside : WIDEST.alone;
  const { estimated_cost, found, id, models, repository, request_count } = session;
  const path = found && q ? matchPath(id, found.best, q) : sessionPath(id);
  const open = () => navigate(path);
  const onRow = (event: MouseEvent<HTMLTableRowElement>) => {
    const isLink = (event.target as Element).closest('a, button') !== null;
    if (isLink || window.getSelection()?.toString()) return;
    if (onPick) onPick(id);
    else open();
  };
  const when = whenText(session.last_activity_at).split(', ');
  const cost = costText(estimated_cost);
  return (
    <tr
      data-session-row={id}
      data-picked={picked}
      tabIndex={-1}
      onClick={onRow}
      onDoubleClick={open}
      onKeyDown={(event) => {
        if (event.key === 'Enter' && event.target === event.currentTarget) open();
      }}
      className={`group cursor-pointer focus-visible:!outline-offset-[-2px] ${picked ? 'bg-sel' : 'hover:bg-hover'}`}
    >
      <th scope="row" className={`${CELL} rounded-l-[6px] !pl-2 text-left font-normal`}>
        <span className="flex items-start gap-2.5">
          <span className="mt-0.5 flex">
            <ProjectIcon name={repository.name} size={18} tint={lookOf(repository.id).tint} />
          </span>
          <span className="min-w-0 flex-1">
            <Link
              to={path}
              title={session.title}
              aria-current={picked ? 'true' : undefined}
              onClick={(event) => {
                // Enter opens the session. Only a click of the mouse shows it beside the list.
                const isKey = event.detail === 0;
                if (!onPick || isKey || event.metaKey || event.ctrlKey || event.shiftKey) return;
                event.preventDefault();
                onPick(id);
              }}
              className="block truncate font-medium text-fg underline-offset-[3px] max-md:line-clamp-2 max-md:min-h-[24px] max-md:whitespace-normal"
            >
              {titleOf(session)}
            </Link>
            <span className="flex min-w-0 items-center gap-x-2 text-xs text-fg-3 max-md:flex-wrap">
              <span className="min-w-0 truncate">
                {fullName(repository)} · {plural(request_count, 'request')}
              </span>
              {session.live ? <LiveMark /> : null}
              {session.numbers_checked ? null : (
                <span className="shrink-0 text-warn" title={uncheckedText(session)}>
                  numbers not checked
                </span>
              )}
            </span>
            {found ? (
              <span className="mb-1 mt-0.5 line-clamp-2 block text-xs text-fg-2 [overflow-wrap:anywhere]">
                <span className="text-fg-3">
                  {found.total > 1 ? `${plural(found.total, 'place')}, ` : ''}
                  {matchName(found.best)}:{' '}
                </span>
                <MatchText match={found.best} />
              </span>
            ) : null}
            <span className="mb-1 mt-0.5 block text-xs md:hidden">
              <Outcome session={session} />
              <span className="text-fg-3">
                {sessionLength(ms)}, {when.join(', ')}
              </span>
            </span>
          </span>
        </span>
      </th>
      <td className={`${CELL} ${WIDE}`}>
        {problemOf(session) ? (
          <Outcome session={session} />
        ) : (
          <span className="text-fg-3">
            {NO_RESULTS.has(session.agent) ? 'No results kept' : 'Nothing seen'}
          </span>
        )}
      </td>
      <td className={`${CELL} ${widest} text-fg-2`}>
        <Models colorOf={colorOf} models={models} agent={AGENT_NAMES[session.agent]} />
      </td>
      <td className={`${CELL} ${NUMBER} ${WIDE} text-fg-2`}>
        <Amount share={msShare}>{sessionLength(ms)}</Amount>
      </td>
      <td className={`${CELL} ${NUMBER} ${widest} ${cost === NO_COST ? 'text-fg-3' : 'text-fg-2'}`}>
        {cost === NO_COST ? (
          <span title="Continua knows no list price for this model">no price</span>
        ) : (
          <Amount share={costShare}>{cost}</Amount>
        )}
      </td>
      <td className={`${CELL} ${NUMBER} ${WIDE} rounded-r-[6px] !pr-2 text-fg-3`}>
        {showsDay ? (
          <span className="block text-xs leading-[1.35]">
            {when[0].replace(/^\w{3} /, '')}
            <br />
            {when[1]}
          </span>
        ) : (
          when[1]
        )}
      </td>
    </tr>
  );
});

/** A number with a thin bar for its part of the largest one in the list. */
function Amount({ children, share }: { children: string; share: number }) {
  return (
    <span className="block">
      {children}
      <span aria-hidden="true" className="mt-1 flex h-[3px] justify-end">
        <span
          className="block min-w-[2px] rounded-[2px] bg-[var(--series-1)] opacity-80"
          style={{ width: `${share * 100}%` }}
        />
      </span>
    </span>
  );
}

function Models({
  agent,
  colorOf,
  models,
}: {
  agent: string;
  colorOf: (model: string) => string;
  models: readonly string[];
}) {
  const names = models.map(modelName);
  return (
    <span
      className="flex items-center gap-1.5"
      title={`${agent}: ${names.join(', ') || 'not recorded'}`}
    >
      <span className="sr-only">{agent}, </span>
      {models[0] ? <Dot color={colorOf(models[0])} /> : null}
      <span className="truncate">{names[0] ?? 'not recorded'}</span>
      {names.length > 1 ? (
        <span className="text-fg-3">
          <span aria-hidden="true">+{names.length - 1}</span>
          <span className="sr-only">and {names.length - 1} more</span>
        </span>
      ) : null}
    </span>
  );
}
