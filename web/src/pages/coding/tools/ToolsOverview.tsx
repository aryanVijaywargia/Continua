import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import type { CodingFailingCommand, CodingTool } from '../../../api/coding';
import { CutName, Dot, LoadError, TEXT_LINK, Waiting } from '../kit';
import {
  CountBar,
  More,
  None,
  Panel,
  ROW,
  ROW_NAME,
  ROW_NOTE,
  ROWS,
  Tile,
  Tiles,
} from '../overview';
import { useCodingExtensions, useCodingTools } from '../queries';
import { FAILING_SERVERS, SERVERS_OFF, type ToDo } from '../suggestions/toDo';
import { useCodingView } from '../view';
import {
  ageText,
  countText,
  IN_PERIOD,
  plural,
  proofPath,
  serverName,
  serverPath,
  shareText,
  toDoPath,
  toolsPath,
} from '../words';
import {
  failsText,
  idleText,
  idOf,
  isOwn,
  markOf,
  ORIGIN_WORDS,
  serverRows,
  type Server,
} from './serverWords';

/** So many rows are in the panel of the servers, and in the ones beside it. */
const SERVERS = 14;
const FEW = 5;
/** One failure can be chance. */
const AGAIN = 2;

/** Four numbers and three questions about the tools. All of it fits a window of 1440 x 800. */
export function ToolsOverview({
  children,
  isKnown,
  off,
  picked,
  servers,
}: {
  /** What could be switched off, plugins with it, as in Suggestions. */
  off?: ToDo;
  /** What is known about one server, in the place of the panels at the right. */
  children?: ReactNode;
  /** False while nobody knows which ones fail or are never used. */
  isKnown: boolean;
  /** Its name. */
  picked?: string;
  servers: readonly Server[];
}) {
  const { period, query } = useCodingView();
  const usesQuery = useCodingExtensions(query);
  const toolsQuery = useCodingTools(query);
  if (!usesQuery.data) {
    return usesQuery.isError ? (
      <LoadError
        title="Could not look at how your servers are used."
        error={usesQuery.error}
        onRetry={() => void usesQuery.refetch()}
      />
    ) : (
      <Waiting className="h-[470px]" />
    );
  }
  const inPeriod = IN_PERIOD[period];
  const rows = serverRows(servers, usesQuery.data.extensions);
  const failing = servers.filter(({ claims }) => claims.length > 0).length;
  const idle = new Set(off?.names).size;
  const builtIn = toolsQuery.data?.built_in ?? [];
  // Not those of an agent that keeps no results.
  const calls = builtIn.reduce(
    (all, { calls, without_result = 0 }) => all + calls - without_result,
    0
  );
  const failed = builtIn.reduce((all, tool) => all + tool.failed, 0);
  return (
    <>
      <Tiles>
        <Tile
          ask="Repair"
          count={isKnown ? String(failing) : '–'}
          mark={failing > 0 ? 'var(--alarm)' : undefined}
          name={`${failing === 1 ? 'server fails' : 'servers fail'} often`}
          to={toDoPath('tools', failing > 0 ? FAILING_SERVERS : undefined)}
        />
        <Tile
          ask="Decide"
          count={isKnown ? String(idle) : '–'}
          mark={idle > 0 ? 'var(--series-2)' : undefined}
          name="could be switched off"
          hint={off?.title}
          to={toDoPath('tools', idle > 0 ? SERVERS_OFF : undefined)}
        />
        <Tile
          count={String(rows.filter(({ used }) => used > 0).length)}
          name={`of ${plural(servers.length, 'server')} used${inPeriod}`}
          to={toolsPath('all')}
        />
        <Tile
          count={toolsQuery.data && calls > 0 ? shareText(failed, calls) : '–'}
          name={
            calls > 0
              ? `of ${countText(calls)} calls to built-in tools failed`
              : 'no calls to built-in tools'
          }
        />
      </Tiles>
      <div className="grid items-start gap-2.5 min-[1100px]:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)] min-[1400px]:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)]">
        <Servers inPeriod={inPeriod} picked={picked} rows={rows} />
        {children ? (
          <div className="min-w-0">
            <Link
              to={toolsPath()}
              className={`mb-1.5 inline-flex min-h-[28px] items-center gap-1.5 text-xs ${TEXT_LINK}`}
            >
              Back to commands and tools
            </Link>
            {children}
          </div>
        ) : (
          <div className="flex h-full min-w-0 flex-col gap-2.5">
            {toolsQuery.data ? (
              <>
                <Failing
                  empty={`No command failed more than once${inPeriod}.`}
                  rest={`${toolsPath('all')}&kind=commands`}
                  rows={toolsQuery.data.commands.map(rowOfCommand)}
                  says="Failed runs, of all its runs. The most failures come first."
                  title="Which commands fail again and again?"
                />
                <Failing
                  empty={`None of them failed more than once${inPeriod}.`}
                  rest={`${toolsPath('all')}&kind=own`}
                  rows={builtIn.map(rowOfTool)}
                  says="Failed calls, of all its calls."
                  title="Which of the agent’s own tools fail?"
                />
              </>
            ) : toolsQuery.isError ? (
              <LoadError
                title="Could not load the built-in tools and the commands."
                error={toolsQuery.error}
                onRetry={() => void toolsQuery.refetch()}
              />
            ) : (
              <Waiting className="h-[380px]" />
            )}
          </div>
        )}
      </div>
    </>
  );
}

const MARKS = { repair: 'var(--alarm)', decide: 'var(--series-2)', plain: 'var(--bar)' } as const;
/** The name, the bar, both numbers and what to do. A phone has no room for the last one. */
const SERVER_ROWS =
  'grid gap-x-2.5 grid-cols-[minmax(0,1fr)_30px_auto_auto] min-[860px]:grid-cols-[fit-content(70%)_minmax(36px,1fr)_auto_auto_auto] min-[1400px]:gap-x-3';
const HEAD = 'text-[11px] font-normal text-fg-3';

function Servers({
  inPeriod,
  picked,
  rows,
}: {
  inPeriod: string;
  picked?: string;
  rows: ReturnType<typeof serverRows>;
}) {
  return (
    <Panel
      title="Which servers work, and which are needed?"
      className="h-full"
      says={
        rows.length > 0
          ? `Sessions that used each one, of those that had it${inPeriod}.`
          : undefined
      }
      more={
        rows.length > SERVERS ? (
          <More to={toolsPath('all')}>{rows.length - SERVERS} more</More>
        ) : null
      }
    >
      {rows.length === 0 ? <None>Your agents have no MCP servers here.</None> : null}
      <div
        hidden={rows.length === 0}
        className={`-mx-2 px-2 ${rows.length > 0 ? SERVER_ROWS : ''}`}
      >
        <div aria-hidden="true" className={`${ROW} ${HEAD} mb-1 mt-0.5`}>
          <span />
          <span className="col-span-2 text-right">Used in</span>
          <span className="text-right">Failed calls</span>
          {rows.some(({ server }) => ['repair', 'decide'].includes(markOf(server))) ? (
            <span className="text-right max-[859px]:hidden">All time</span>
          ) : null}
        </div>
        <ul className="col-span-full m-0 grid list-none grid-cols-subgrid p-0">
          {rows.slice(0, SERVERS).map(({ calls, failed, had, server, used }) => {
            const { name, origin } = server.row;
            const mark = markOf(server);
            const says =
              had === 0
                ? `No session had it${inPeriod}`
                : `Used in ${used} of ${plural(had, 'session')}${inPeriod}`;
            return (
              <li
                key={name}
                aria-current={name === picked || undefined}
                className={`${ROW} -mx-2 min-h-[24px] rounded-[6px] px-2 aria-[current]:bg-sel`}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <Dot color={MARKS[mark === 'repair' || mark === 'decide' ? mark : 'plain']} />
                  <Link
                    id={idOf(name)}
                    to={serverPath(name)}
                    aria-label={serverName(name)}
                    title={serverName(name)}
                    className={ROW_NAME}
                  >
                    <CutName>{serverName(name)}</CutName>
                  </Link>
                  <span className="shrink-0 text-[11px] text-fg-3 max-md:hidden min-[1100px]:max-[1399px]:hidden">
                    {/* Some names say it already, such as "Mail (claude.ai)". */}
                    {origin && serverName(name) === name ? ORIGIN_WORDS[origin] : ''}
                  </span>
                </span>
                {had === 0 ? (
                  <span className="h-[10px] rounded-[2px] border border-dashed border-line-strong" />
                ) : (
                  <CountBar
                    hasTrack
                    most={had}
                    parts={[{ color: 'var(--series-1)', value: used }]}
                    says={says}
                  />
                )}
                <span className={ROW_NOTE} title={says}>
                  {had === 0 ? (
                    <span className="text-fg-3">–</span>
                  ) : (
                    <>
                      {countText(used)} <span className="text-fg-3">of {countText(had)}</span>
                    </>
                  )}
                </span>
                <span className={ROW_NOTE}>
                  {calls === 0 ? (
                    <span className="text-fg-3">–</span>
                  ) : (
                    <>
                      <span className={failed >= AGAIN ? 'font-medium text-err' : ''}>
                        {countText(failed)}
                      </span>{' '}
                      <span className="text-fg-3">of {countText(calls)}</span>
                    </>
                  )}
                </span>
                <span className="text-right text-[11.5px] max-[859px]:hidden">
                  {mark === 'repair' ? (
                    <Link
                      to={toDoPath('tools', FAILING_SERVERS)}
                      title={failsText(server)}
                      className={ACTION}
                    >
                      {isOwn(server) ? 'Repair' : 'Look'}
                      <span className="sr-only">: {serverName(name)}</span>
                    </Link>
                  ) : mark === 'decide' ? (
                    <Link
                      to={toDoPath('tools', SERVERS_OFF)}
                      title={idleText(server)}
                      className={ACTION}
                    >
                      Not used
                      <span className="sr-only">: {serverName(name)}</span>
                    </Link>
                  ) : null}
                </span>
              </li>
            );
          })}
        </ul>
      </div>
    </Panel>
  );
}

const ACTION = 'font-medium underline decoration-fg-3 underline-offset-[3px] hover:decoration-fg';

interface FailingRow {
  name: string;
  failed: number;
  all: number;
  lastAt?: string;
  to?: string;
}

const rowOfCommand = ({
  failed,
  last_failed_at,
  name,
  proof,
  runs,
}: CodingFailingCommand): FailingRow => ({
  name,
  failed,
  all: runs,
  lastAt: last_failed_at,
  to: proofPath(proof),
});
const rowOfTool = ({ calls, failed, name, without_result = 0 }: CodingTool): FailingRow => ({
  name,
  failed,
  all: calls - without_result,
});

/** What failed more than once, the one with the most failures first. */
function Failing({
  empty,
  rest,
  rows,
  says,
  title,
}: {
  empty: string;
  /** The table with all of them. */
  rest: string;
  rows: readonly FailingRow[];
  says: string;
  title: string;
}) {
  const again = rows
    .filter(({ failed }) => failed >= AGAIN)
    .sort((a, b) => b.failed - a.failed || a.name.localeCompare(b.name));
  return (
    <Panel
      title={title}
      says={again.length > 0 ? says : undefined}
      className="flex-1"
      more={again.length > FEW ? <More to={rest}>{again.length - FEW} more</More> : null}
    >
      {again.length === 0 ? <None>{empty}</None> : null}
      <ul className={`${ROWS} grid-cols-[minmax(0,1fr)_auto_auto]`}>
        {again.slice(0, FEW).map(({ all, failed, lastAt, name, to }) => (
          <li key={name} className="col-span-full grid grid-cols-subgrid items-baseline pb-1">
            {to ? (
              <Link to={to} aria-label={name} title={name} className={ROW_NAME}>
                <CutName>{name}</CutName>
              </Link>
            ) : (
              <span title={name} className="min-w-0 font-mono text-[11.5px] leading-[19px]">
                <CutName>{name}</CutName>
              </span>
            )}
            <span className="whitespace-nowrap text-[11px] text-fg-3">
              {lastAt ? `last ${ageText(lastAt, new Date())}` : ''}
            </span>
            <span className={ROW_NOTE}>
              {countText(failed)} <span className="text-fg-3">of {countText(all)}</span>
            </span>
            <span className="col-span-3">
              <CountBar
                hasTrack
                isThin
                most={all}
                parts={[{ color: 'var(--alarm)', value: failed }]}
                says={`Failed ${failed} of ${countText(all)} times, ${shareText(failed, all)}`}
              />
            </span>
          </li>
        ))}
      </ul>
    </Panel>
  );
}
