import { Link } from 'react-router-dom';
import type { CodingOverview, CodingSession } from '../../../api/coding';
import { Bar, LoadError, NUMBER, Planned, SectionTitle, TD, TEXT_LINK, TH } from '../kit';
import { MAX_LIMIT, useSomeCodingSessions } from '../queries';
import { OutcomeMark, SessionsTable } from '../SessionsTable';
import { useCodingView, type Period } from '../view';
import {
  AGENT_MARKS,
  AGENT_NAMES,
  costText,
  longDuration,
  PATHS,
  plural,
  problemOf,
  PROBLEM_WORDS,
  sessionPath,
  UNTITLED_SESSION,
  whenText,
  type ProblemFact,
} from '../words';
import { CHART_HEIGHT, ColumnChart, Tooltip } from './ColumnChart';
import { columnsOf, hasProblem, sessionsByColumn, type Column } from './columns';

const LATEST = 8;
const MIN_BLOCK = 8;
const GAP = 2;
/** More blocks than this do not fit into one column. */
const MAX_BLOCKS = Math.floor(CHART_HEIGHT / (MIN_BLOCK + GAP));

/** What the agents did: each session as a block, and the totals of the projects and agents. */
export function Activity({ overview }: { overview: CodingOverview }) {
  const { advanced, period, query } = useCodingView();
  const isSmall = overview.done.total.sessions <= MAX_LIMIT;
  const sessionsQuery = useSomeCodingSessions({ ...query, limit: MAX_LIMIT }, isSmall);
  const sessions = sessionsQuery.data?.sessions;
  const columns = columnsOf(period, overview.done.by_day);

  return (
    <>
      <section aria-labelledby="activity" className="mt-7">
        <div className="flex flex-wrap items-baseline justify-between gap-x-5 gap-y-2">
          <SectionTitle id="activity">{TITLES[period]}</SectionTitle>
          <div className="flex flex-wrap gap-x-4 gap-y-1 text-[12.5px] text-fg-2">
            <span className="inline-flex gap-1.5">
              <OutcomeMark bad={false} /> No problem seen
            </span>
            <span className="inline-flex gap-1.5">
              <OutcomeMark bad /> With a problem
            </span>
          </div>
        </div>
        {!isSmall ? (
          period === 'today' ? (
            <p className="m-0 mt-3 text-fg-2">
              There are too many sessions today to show them by hour.
            </p>
          ) : (
            <Bars columns={columns} />
          )
        ) : sessions ? (
          <Chart columns={columns} sessions={sessions} />
        ) : sessionsQuery.isError ? (
          <LoadError
            title="Could not load the sessions."
            error={sessionsQuery.error}
            onRetry={() => void sessionsQuery.refetch()}
            retrying={sessionsQuery.isFetching}
          />
        ) : (
          <div style={{ height: CHART_HEIGHT + 76 }} />
        )}
      </section>
      <div className="mt-9 grid gap-x-11 gap-y-8 xl:grid-cols-[3fr_2fr]">
        <ByProject overview={overview} />
        <ByAgent overview={overview} />
      </div>
      {advanced && sessions && sessions.length > 0 ? (
        <section aria-labelledby="latest" className="mt-9">
          <div className="mb-2 flex items-baseline justify-between gap-3">
            <SectionTitle id="latest">Latest sessions</SectionTitle>
            <Link to={PATHS.sessions} className={TEXT_LINK}>
              See all sessions
            </Link>
          </div>
          <SessionsTable label="Latest sessions" sessions={sessions.slice(0, LATEST)} />
        </section>
      ) : null}
    </>
  );
}

const TITLES: Record<Period, string> = {
  today: 'Sessions by hour',
  '7d': 'Sessions per day',
  '30d': 'Sessions per day',
  all: 'Sessions over time',
};

function Chart({
  columns,
  sessions,
}: {
  columns: readonly Column[];
  sessions: readonly CodingSession[];
}) {
  const byColumn = sessionsByColumn(columns, sessions);
  const most = Math.max(...[...byColumn.values()].map((group) => group.length));
  if (most > MAX_BLOCKS) {
    // Counted from the sessions, because the server has no totals for each hour.
    const counted = columns.map((column) => {
      const group = byColumn.get(column.key)!;
      return { ...column, sessions: group.length, withProblems: group.filter(hasProblem).length };
    });
    return <Bars columns={counted} />;
  }
  const longest = Math.max(
    1,
    ...[...byColumn.values()].map((group) =>
      group.reduce((total, { length_ms }) => total + length_ms, 0)
    )
  );
  const room = CHART_HEIGHT - most * GAP;
  return (
    <>
      <p className="m-0 mt-1 text-[13px] text-fg-2">
        Each block is one session. A taller block worked longer. Click a block to open the session.
      </p>
      <ColumnChart columns={columns} label="Sessions as blocks">
        {({ key }, place) =>
          byColumn.get(key)!.map((session) => {
            const problem = problemOf(session);
            const outcome = problem
              ? PROBLEM_WORDS[problem.kind as ProblemFact].title
              : 'No problem seen';
            const title = session.title ?? UNTITLED_SESSION;
            const facts = `${session.repository.name}, ${AGENT_NAMES[session.agent]}, ${longDuration(session.length_ms)}`;
            return (
              <Link
                key={session.id}
                to={sessionPath(session.id)}
                aria-label={`${title}. ${facts}. ${outcome}.`}
                className={`group/mark relative mt-0.5 block shrink-0 rounded-[3px] hover:brightness-125 focus-visible:z-10 ${
                  hasProblem(session) ? 'bg-alarm' : 'bg-block'
                }`}
                style={{ height: Math.max(MIN_BLOCK, (room * session.length_ms) / longest) }}
              >
                <Tooltip place={place}>
                  <strong className="block">{title}</strong>
                  <span className="block opacity-85">{facts}</span>
                  <span className="block opacity-85">
                    {whenText(session.last_activity_at)}. {outcome}.
                  </span>
                </Tooltip>
              </Link>
            );
          })
        }
      </ColumnChart>
      {columns.some(({ isWeekend }) => isWeekend) ? (
        <p className="m-0 mt-1 text-[12.5px] text-fg-3">Shaded days are weekends.</p>
      ) : null}
    </>
  );
}

/** The number of sessions, when there are too many for a block each. */
function Bars({ columns }: { columns: readonly Column[] }) {
  const most = Math.max(1, ...columns.map(({ sessions }) => sessions));
  return (
    <>
      <p className="m-0 mt-1 text-[13px] text-fg-2">
        How many sessions there were, and how many of them had a problem.
      </p>
      <ColumnChart columns={columns} label="Number of sessions">
        {({ name, sessions, withProblems }, place) => {
          const text = `${plural(sessions, 'session')}, ${withProblems} with a problem`;
          return sessions === 0 ? null : (
            <span
              tabIndex={0}
              role="img"
              aria-label={`${name}: ${text}`}
              className="group/mark relative block"
            >
              <span
                className="block rounded-t-[3px] bg-block"
                style={{ height: (CHART_HEIGHT * (sessions - withProblems)) / most }}
              />
              <span
                className="mt-0.5 block rounded-[2px] bg-alarm"
                style={{ height: (CHART_HEIGHT * withProblems) / most }}
              />
              <Tooltip place={place}>
                <strong className="block">{name}</strong>
                {text}
              </Tooltip>
            </span>
          );
        }}
      </ColumnChart>
    </>
  );
}

function ByProject({ overview: { done } }: { overview: CodingOverview }) {
  const { setProjects } = useCodingView();
  const most = Math.max(1, ...done.by_project.map(({ totals }) => totals.sessions));
  return (
    <section aria-labelledby="by-project" className="min-w-0">
      <SectionTitle id="by-project">By project</SectionTitle>
      <table className="mt-2 w-full border-separate border-spacing-0">
        <thead>
          <tr>
            <th scope="col" className={TH}>
              Project
            </th>
            <th scope="col" className={`${TH} w-[30%]`}>
              Sessions
            </th>
            <th scope="col" className={`${TH} ${NUMBER} max-md:hidden`}>
              Agent time
            </th>
            <th scope="col" className={`${TH} ${NUMBER}`}>
              Problems
            </th>
            <th scope="col" className={`${TH} ${NUMBER} max-md:hidden`}>
              Est. cost
            </th>
          </tr>
        </thead>
        <tbody>
          {done.by_project.map(({ repository, totals }) => (
            <tr key={repository.id}>
              <th scope="row" className={`${TD} text-left`}>
                <button
                  type="button"
                  title={`Show only ${repository.name}`}
                  onClick={() => setProjects([repository.id])}
                  className="text-left font-semibold hover:underline"
                >
                  {repository.name}
                </button>
              </th>
              <td className={TD}>
                <span className="flex items-center gap-2">
                  <span className="min-w-6 text-right tabular-nums">{totals.sessions}</span>
                  <Bar share={totals.sessions / most} />
                </span>
              </td>
              <td className={`${TD} ${NUMBER} text-fg-2 max-md:hidden`}>
                {longDuration(totals.active_ms)}
              </td>
              <td
                className={`${TD} ${NUMBER} ${totals.with_problems > 0 ? 'font-bold text-err' : 'text-fg-3'}`}
              >
                {totals.with_problems}
              </td>
              <td className={`${TD} ${NUMBER} max-md:hidden`}>{costText(totals.estimated_cost)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

const PLANNED_AGENTS = ['Gemini in Antigravity', 'Cursor'];

function ByAgent({ overview: { done } }: { overview: CodingOverview }) {
  return (
    <section aria-labelledby="by-agent" className="min-w-0">
      <SectionTitle id="by-agent">By agent</SectionTitle>
      <table className="mt-2 w-full border-separate border-spacing-0">
        <thead>
          <tr>
            <th scope="col" className={TH}>
              Agent
            </th>
            <th scope="col" className={`${TH} ${NUMBER}`}>
              Sessions
            </th>
            <th scope="col" className={`${TH} ${NUMBER}`}>
              Agent time
            </th>
            <th scope="col" className={`${TH} ${NUMBER}`}>
              Problems
            </th>
          </tr>
        </thead>
        <tbody>
          {done.by_agent.map(({ agent, totals }) => (
            <tr key={agent}>
              <th scope="row" className={`${TD} text-left font-semibold`}>
                <span aria-hidden="true" className="inline-block w-[18px] text-fg-3">
                  {AGENT_MARKS[agent]}
                </span>
                {AGENT_NAMES[agent]}
              </th>
              <td className={`${TD} ${NUMBER}`}>{totals.sessions}</td>
              <td className={`${TD} ${NUMBER} text-fg-2`}>{longDuration(totals.active_ms)}</td>
              <td
                className={`${TD} ${NUMBER} ${totals.with_problems > 0 ? 'font-bold text-err' : 'text-fg-3'}`}
              >
                {totals.with_problems}
              </td>
            </tr>
          ))}
          {PLANNED_AGENTS.map((name) => (
            <tr key={name}>
              <th scope="row" className={`${TD} text-left font-medium text-fg-3`}>
                <span aria-hidden="true" className="inline-block w-[18px]">
                  ○
                </span>
                {name}
              </th>
              <td colSpan={3} className={`${TD} text-right`}>
                <Planned />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}
