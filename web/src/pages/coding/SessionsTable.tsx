import type { MouseEvent } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import type { CodingSession } from '../../api/coding';
import { Dot, NUMBER, TD, TH } from './kit';
import { ProjectName } from './ProjectIcon';
import { fullName, hintOf } from './projectLook';
import { useTitleOf } from './queries';
import {
  AGENT_NAMES,
  costText,
  factText,
  modelName,
  NO_COST,
  NO_RESULTS,
  problemOf,
  PROBLEM_WORDS,
  sessionLength,
  sessionPath,
  uncheckedText,
  whenText,
  type ProblemFact,
} from './words';

/** On a phone the row keeps the request, the outcome, the project and the length. */
const WIDE = 'hidden md:table-cell';
/** With the side menu there is room for all columns only from here. */
const WIDEST = 'hidden min-[1536px]:table-cell';

/** Sessions, one in a row. The whole row opens the session. */
export function SessionsTable({
  label,
  sessions,
}: {
  label: string;
  sessions: readonly CodingSession[];
}) {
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
          <th scope="col" className={`${TH} ${WIDE} w-[24%] min-[1536px]:w-[21%]`}>
            What went wrong
          </th>
          <th scope="col" className={`${TH} ${WIDE} w-[17%] min-[1536px]:w-[14%]`}>
            Project
          </th>
          <th scope="col" className={`${TH} ${WIDEST} w-[116px]`}>
            Model
          </th>
          <th scope="col" className={`${TH} ${NUMBER} ${WIDE} w-[88px]`}>
            Worked
          </th>
          <th
            scope="col"
            title="Estimated from list prices"
            className={`${TH} ${NUMBER} ${WIDEST} w-[92px]`}
          >
            Cost
          </th>
        </tr>
      </thead>
      <tbody>
        {sessions.map((session) => (
          <SessionRow key={session.id} session={session} />
        ))}
      </tbody>
    </table>
  );
}

function SessionRow({ session }: { session: CodingSession }) {
  const titleOf = useTitleOf();
  const navigate = useNavigate();
  const path = sessionPath(session.id);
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
          className="block truncate font-medium text-fg underline-offset-[3px] group-hover:underline max-md:line-clamp-2 max-md:min-h-[24px] max-md:whitespace-normal"
        >
          {titleOf(session)}
        </Link>
        {session.live ? <LiveMark /> : null}
        {session.numbers_checked ? null : (
          <span className="block text-xs text-warn" title={uncheckedText(session)}>
            numbers not checked
          </span>
        )}
        <div className="mt-0.5 text-xs md:hidden">
          <Outcome session={session} />
          <span className="mb-1 mt-0.5 block text-fg-3">
            {fullName(session.repository)},{' '}
            {session.length_ms > 0 ? `${sessionLength(session.length_ms)}, ` : ''}
            {whenText(session.last_activity_at)}
          </span>
        </div>
      </th>
      <td className={`${TD} ${WIDE}`}>
        <Outcome session={session} />
      </td>
      <td className={`${TD} ${WIDE} text-fg-2`}>
        <span className="flex items-baseline gap-1.5" title={fullName(session.repository)}>
          <ProjectName name={session.repository.name} hint={hintOf(session.repository)} />
        </span>
      </td>
      <td className={`${TD} ${WIDEST} text-fg-2`}>
        <Models session={session} />
      </td>
      <td className={`${TD} ${NUMBER} ${WIDE} text-fg-2`}>{sessionLength(session.length_ms)}</td>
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
  if (!problem) {
    return (
      <span className="sr-only">
        {NO_RESULTS.has(session.agent) ? 'No results kept' : 'Nothing seen'}
      </span>
    );
  }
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
