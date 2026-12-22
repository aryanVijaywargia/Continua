import { Fragment, useEffect, useRef, type MouseEvent } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import type { CodingSession, CodingSessionSort } from '../../api/coding';
import { DateTime } from '../../components/ui/DateTime';
import { formatDuration, formatTokens } from '../../utils/format';
import { isTypingTarget } from '../traces/keyboard';
import { AgentName, FactLine, MatchText } from './parts';
import {
  COST_EXPLAINED,
  matchName,
  matchPath,
  plural,
  sessionCost,
  sessionPath,
  uncheckedText,
  UNTITLED_SESSION,
} from './words';

const ROW_STEPS: Record<string, number> = { j: 1, k: -1 };
const TH =
  'whitespace-nowrap border-b border-line px-2.5 py-[7px] text-[11px] font-medium text-fg-3 first:pl-5 last:pr-5';
const TD = 'overflow-hidden border-b border-line px-2.5 py-[7px] align-middle first:pl-5 last:pr-5';
const NUMBER = 'text-right font-mono text-xs tabular-nums';
/** On a phone the row keeps the task, the fact and the time; the numbers are on the session's page. */
const WIDE_ONLY = 'hidden lg:table-cell';
const WIDEST_ONLY = 'hidden xl:table-cell';
const FROM_TABLET = 'hidden md:table-cell';
const FROM_LARGE_PHONE = 'hidden sm:table-cell';
/** When each column after the task shows. */
const OTHER_COLUMNS = [
  FROM_TABLET,
  '',
  WIDEST_ONLY,
  WIDEST_ONLY,
  WIDE_ONLY,
  WIDE_ONLY,
  FROM_LARGE_PHONE,
];

const DAY = new Intl.DateTimeFormat('en-US', { weekday: 'long', month: 'short', day: 'numeric' });

function dayName(time: string): string {
  const date = new Date(time);
  const today = new Date();
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
  if (date.toDateString() === today.toDateString()) return 'Today';
  if (date.toDateString() === yesterday.toDateString()) return 'Yesterday';
  return DAY.format(date);
}

/**
 * The sessions. The whole row opens the session, and J, K and Enter work as in the traces
 * table. The duration column follows the order: the longest wait when the list is sorted by it.
 */
export function SessionsTable({
  q,
  sessions,
  sort,
}: {
  /** The text that the person searches for, or ''. */
  q: string;
  sessions: CodingSession[];
  sort: CodingSessionSort;
}) {
  const bodyRef = useRef<HTMLTableSectionElement>(null);
  const byWait = sort === 'longest_wait';
  const duration = (session: CodingSession) =>
    byWait ? (session.longest_wait_ms ?? 0) : session.length_ms;
  const longest = Math.max(1, ...sessions.map(duration));

  useEffect(() => {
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
  }, []);

  return (
    <table className="w-full table-fixed border-separate border-spacing-0 text-[13px]">
      <colgroup>
        <col />
        <col className="hidden w-[25%] md:table-column" />
        <col className="w-[104px] lg:w-[116px]" />
        <col className="hidden w-[86px] xl:table-column" />
        <col className="hidden w-[90px] xl:table-column" />
        <col className="hidden w-[78px] lg:table-column" />
        <col className="hidden w-[84px] lg:table-column" />
        <col className="hidden w-[104px] sm:table-column" />
      </colgroup>
      <thead>
        <tr>
          <th scope="col" className={`${TH} text-left`}>
            Task
          </th>
          <th scope="col" className={`${TH} ${FROM_TABLET} text-left`}>
            Worth a look
          </th>
          <th scope="col" className={`${TH} text-right`}>
            {byWait ? 'Longest wait' : 'Length'}
          </th>
          <th scope="col" className={`${TH} ${WIDEST_ONLY} text-right`}>
            New input
          </th>
          <th scope="col" className={`${TH} ${WIDEST_ONLY} text-right`}>
            Cache read
          </th>
          <th scope="col" className={`${TH} ${WIDE_ONLY} text-right`}>
            Output
          </th>
          <th scope="col" className={`${TH} ${WIDE_ONLY} text-right`} title={COST_EXPLAINED}>
            Est. cost
          </th>
          <th scope="col" className={`${TH} ${FROM_LARGE_PHONE} text-right`}>
            Last activity
          </th>
        </tr>
      </thead>
      <tbody ref={bodyRef}>
        {sessions.map((session, index) => {
          const day = dayName(session.last_activity_at);
          const isNewDay =
            sort === 'last_activity' &&
            (index === 0 || dayName(sessions[index - 1].last_activity_at) !== day);
          return (
            <Fragment key={session.id}>
              {isNewDay ? (
                <tr>
                  <th
                    scope="rowgroup"
                    className="border-b border-line-strong pb-1.5 pl-5 pt-5 text-left text-xs font-semibold text-fg"
                  >
                    {day}
                  </th>
                  {/* One cell per column, because a colSpan would bring the hidden columns back. */}
                  {OTHER_COLUMNS.map((visibility, column) => (
                    <td key={column} className={`border-b border-line-strong ${visibility}`} />
                  ))}
                </tr>
              ) : null}
              <SessionRow
                durationMs={duration(session)}
                longestMs={longest}
                q={q}
                session={session}
              />
            </Fragment>
          );
        })}
      </tbody>
    </table>
  );
}

function SessionRow({
  durationMs,
  longestMs,
  q,
  session,
}: {
  durationMs: number;
  longestMs: number;
  q: string;
  session: CodingSession;
}) {
  const navigate = useNavigate();
  const { found } = session;
  const path = found && q ? matchPath(session.id, found.best, q) : sessionPath(session.id);
  const fact = session.facts[0];
  const openRow = (event: MouseEvent<HTMLTableRowElement>) => {
    const onLink = (event.target as Element).closest('a, button') !== null;
    if (!onLink && !window.getSelection()?.toString()) navigate(path);
  };
  // A square root keeps the short sessions visible beside one very long one.
  const width = Math.max(2, Math.sqrt(durationMs / longestMs) * 100);

  return (
    <tr
      data-session-row
      tabIndex={-1}
      onClick={openRow}
      onKeyDown={(event) => {
        if (event.key === 'Enter' && event.target === event.currentTarget) navigate(path);
      }}
      className="group cursor-pointer outline-none hover:bg-hover focus-visible:bg-sel"
    >
      <th
        scope="row"
        className={`${TD} text-left font-normal group-focus-visible:shadow-[inset_3px_0_0_var(--mark)]`}
      >
        <Link
          to={path}
          className="block truncate text-[13.5px] font-medium text-fg group-hover:text-accent"
        >
          {session.title ?? UNTITLED_SESSION}
        </Link>
        <div className="mt-px flex min-w-0 items-center gap-x-2 text-xs text-fg-3">
          {session.live ? <LiveMark /> : null}
          <span className="shrink-0 text-fg-2">{session.repository.name}</span>
          <AgentName agent={session.agent} />
          {session.branch ? (
            <span className="truncate font-mono text-[11px]">{session.branch}</span>
          ) : null}
          {session.numbers_checked ? null : (
            <span className="shrink-0 text-warn" title={uncheckedText(session)}>
              not checked
            </span>
          )}
        </div>
        {found ? (
          <p className="m-0 mt-1 flex min-w-0 gap-x-2 text-xs text-fg-2">
            <span className="max-w-[45%] shrink-0 truncate text-fg-3">
              {found.total > 1 ? `${plural(found.total, 'place')}, ` : ''}
              {matchName(found.best)}
            </span>
            <span className="truncate">
              <MatchText match={found.best} />
            </span>
          </p>
        ) : null}
        {fact ? (
          <div className="mt-1 md:hidden">
            <FactLine fact={fact} />
          </div>
        ) : null}
      </th>
      <td className={`${TD} ${FROM_TABLET}`}>{fact ? <FactLine fact={fact} /> : null}</td>
      <td className={`${TD} ${NUMBER} text-fg`}>
        <span className="inline-flex w-[84px] flex-col items-end gap-[3px]">
          {formatDuration(durationMs)}
          <span
            aria-hidden="true"
            className={`h-[3px] rounded-sm ${session.live ? 'bg-accent' : 'bg-bar'}`}
            style={{ width: `${width}%` }}
          />
        </span>
      </td>
      <td className={`${TD} ${WIDEST_ONLY} ${NUMBER} text-fg-2`}>
        {formatTokens(session.tokens.input + session.tokens.cache_write)}
      </td>
      <td className={`${TD} ${WIDEST_ONLY} ${NUMBER} text-fg-3`}>
        {formatTokens(session.tokens.cache_read)}
      </td>
      <td className={`${TD} ${WIDE_ONLY} ${NUMBER} text-fg`}>
        {formatTokens(session.tokens.output)}
      </td>
      <td className={`${TD} ${WIDE_ONLY} ${NUMBER} text-fg-2`}>{sessionCost(session)}</td>
      <td className={`${TD} ${NUMBER} ${FROM_LARGE_PHONE} text-fg-2`}>
        <DateTime relative value={session.last_activity_at} />
      </td>
    </tr>
  );
}

export function LiveMark() {
  return (
    <span className="inline-flex shrink-0 items-center gap-1.5 font-medium text-accent">
      <span aria-hidden="true" className="relative h-[7px] w-[7px] rounded-full bg-accent">
        <span
          className="absolute -inset-1 rounded-full bg-accent opacity-25 motion-reduce:hidden"
          style={{ animation: 'continua-pulse 1.6s ease-out infinite' }}
        />
      </span>
      working now
    </span>
  );
}
