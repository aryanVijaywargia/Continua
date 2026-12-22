import { useEffect, useRef, type MouseEvent } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import type { CodingSession } from '../../api/coding';
import { isTypingTarget } from '../traces/keyboard';
import { NUMBER, TD, TH } from './kit';
import { MatchText } from './parts';
import {
  AGENT_MARKS,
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
/** So many models are named in a row before it says how many more there are. */
const MODELS = 2;

/**
 * Sessions, one in a row. The whole row opens the session. With `keys`, J, K and Enter work as
 * in the traces table.
 */
export function SessionsTable({
  byWait = false,
  keys = false,
  label,
  q = '',
  sessions,
}: {
  /** Shows the longest wait in place of the length. */
  byWait?: boolean;
  keys?: boolean;
  label: string;
  /** The text that the person searches for, or ''. */
  q?: string;
  sessions: readonly CodingSession[];
}) {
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
    <table aria-label={label} className="w-full border-separate border-spacing-0">
      <thead className="max-md:sr-only">
        <tr>
          <th scope="col" className={`${TH} w-[132px] ${WIDE}`}>
            When
          </th>
          <th scope="col" className={`${TH} md:w-[32%] md:min-w-[180px]`}>
            You asked
          </th>
          <th scope="col" className={`${TH} ${WIDE} min-w-[120px] min-[1280px]:min-w-[150px]`}>
            What went wrong
          </th>
          <th scope="col" className={`${TH} ${WIDE}`}>
            Project
          </th>
          <th scope="col" className={`${TH} ${WIDEST}`}>
            Agent and model
          </th>
          <th scope="col" className={`${TH} ${NUMBER} ${WIDE}`}>
            {byWait ? 'Longest wait' : 'Worked for'}
          </th>
          <th scope="col" className={`${TH} ${NUMBER} ${WIDEST}`}>
            Est. cost
          </th>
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
      className="group cursor-pointer hover:bg-soft focus-visible:bg-sel focus-visible:!outline-offset-[-2px]"
    >
      <td className={`${TD} ${WIDE} text-fg-2 min-[1440px]:whitespace-nowrap`}>
        {whenText(session.last_activity_at)}
      </td>
      <th scope="row" className={`${TD} text-left font-normal`}>
        <Link
          to={path}
          className="line-clamp-2 font-semibold text-fg [overflow-wrap:anywhere] group-hover:underline"
        >
          {session.title ?? UNTITLED_SESSION}
        </Link>
        {session.live ? <LiveMark /> : null}
        {session.numbers_checked ? null : (
          <span className="block text-[12.5px] text-warn" title={uncheckedText(session)}>
            numbers not checked
          </span>
        )}
        {found ? (
          <p className="m-0 mt-1 line-clamp-2 text-[12.5px] text-fg-2 [overflow-wrap:anywhere]">
            <span className="text-fg-3">
              {found.total > 1 ? `${plural(found.total, 'place')}, ` : ''}
              {matchName(found.best)}:{' '}
            </span>
            <MatchText match={found.best} />
          </p>
        ) : null}
        <div className="mt-1 text-[13px] md:hidden">
          <Outcome session={session} />
          <span className="mt-0.5 block text-fg-3">
            {session.repository.name}, {longDuration(ms)}, {whenText(session.last_activity_at)}
          </span>
        </div>
      </th>
      <td className={`${TD} ${WIDE}`}>
        <Outcome session={session} />
      </td>
      <td className={`${TD} ${WIDE} text-fg-2`}>
        <span
          className="block max-w-[110px] truncate min-[1440px]:max-w-[150px]"
          title={session.repository.name}
        >
          {session.repository.name}
        </span>
      </td>
      <td className={`${TD} ${WIDEST} text-fg-2`}>
        <Models session={session} />
      </td>
      <td className={`${TD} ${NUMBER} ${WIDE}`}>{longDuration(ms)}</td>
      <td className={`${TD} ${NUMBER} ${WIDEST} ${cost === NO_COST ? 'text-fg-3' : ''}`}>{cost}</td>
    </tr>
  );
}

/** The agent and its models, below each other so that long names do not make the table wide. */
function Models({ session: { agent, models } }: { session: CodingSession }) {
  const names = models.map(modelName);
  const shown = names.length > MODELS + 1 ? names.slice(0, MODELS) : names;
  return (
    <span className="flex gap-1.5" title={names.join(', ')}>
      <span aria-hidden="true" className="text-fg-3">
        {AGENT_MARKS[agent]}
      </span>
      <span className="sr-only">{AGENT_NAMES[agent]}, </span>
      <span className="min-w-0">
        {names.length === 0 ? 'not recorded' : null}
        {shown.map((name) => (
          <span key={name} className="block max-w-[150px] truncate">
            {name}
          </span>
        ))}
        {names.length > shown.length ? (
          <span className="block text-[12.5px] text-fg-3">
            and {names.length - shown.length} more
          </span>
        ) : null}
      </span>
    </span>
  );
}

/** What went wrong in a session, or that nothing was seen. Red is only for a problem. */
export function Outcome({ session }: { session: CodingSession }) {
  const problem = problemOf(session);
  return (
    <span className="inline-flex items-baseline gap-2" title={problem && factText(problem)}>
      <OutcomeMark bad={problem !== undefined} />
      {problem ? (
        <span className="font-semibold text-err">
          {upperFirst(PROBLEM_WORDS[problem.kind as ProblemFact].short)}
        </span>
      ) : (
        <span className="text-fg-3">Nothing seen</span>
      )}
    </span>
  );
}

const upperFirst = (text: string) => text[0].toUpperCase() + text.slice(1);

/** The block of the charts, for a legend or a row. */
export function OutcomeMark({ bad }: { bad: boolean }) {
  return (
    <span
      aria-hidden="true"
      className={`inline-block h-3.5 w-[9px] shrink-0 translate-y-0.5 rounded-[2px] ${bad ? 'bg-alarm' : 'bg-block'}`}
    />
  );
}

export function LiveMark() {
  return (
    <span className="inline-flex shrink-0 items-center gap-2 pl-1 text-[12.5px] font-semibold text-accent">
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
