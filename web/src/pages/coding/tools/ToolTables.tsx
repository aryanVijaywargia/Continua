/** All tools by name, in three tables: the MCP servers, the agents' own tools, and the commands. */

import type { ReactNode } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import type { CodingFailingCommand, CodingTool } from '../../../api/coding';
import { formatDuration } from '../../../utils/format';
import { Bar, LoadError, Segmented, Waiting } from '../kit';
import { Agents, NAME_LINK, Nothing, State, UsedIn } from '../listCells';
import { ListTable, type Column, type Filter } from '../ListTable';
import { useCodingTools } from '../queries';
import { FAILING_SERVERS, SERVERS_OFF } from '../suggestions/toDo';
import { useKeepList } from '../useKeepList';
import { useAllTime } from '../view';
import {
  agentsText,
  ageText,
  AGENT_NAMES,
  hasNoName,
  NOT_KNOWN,
  proofPath,
  serverName,
  serverPath,
  shareText,
  toDoPath,
} from '../words';
import { failsText, idOf, markOf, ORIGIN_NAMES, type Server } from './serverWords';

type Kind = 'servers' | 'own' | 'commands';

const count = (value: number) => value.toLocaleString('en-US');
/** More than this part of the calls is a lot. */
const MANY_FAILED = 0.1;

export function ToolTables({
  picked,
  servers,
}: {
  /** The name of the open server. */
  picked?: string;
  servers: readonly Server[];
}) {
  const [params, setParams] = useSearchParams();
  const { data, error, isError, isFetching, refetch } = useCodingTools(useAllTime());
  const wanted = params.get('kind');
  const kind: Kind = wanted === 'own' || wanted === 'commands' ? wanted : 'servers';
  const label = (name: string, number: number | undefined) =>
    number === undefined ? name : `${name} ${count(number)}`;
  const choice = (
    <Segmented<Kind>
      label="Kind of tool"
      value={kind}
      // The other tables have other columns and sources, so the choices in this one end.
      onChange={(next) => setParams({ show: 'all', ...(next === 'servers' ? {} : { kind: next }) })}
      options={[
        { value: 'servers', label: label('MCP servers', servers.length) },
        { value: 'own', label: label('Built-in tools', data?.built_in.length) },
        // Without a number, because only those that failed most are here.
        { value: 'commands', label: 'Commands' },
      ]}
    />
  );
  if (kind === 'servers') {
    return (
      <ServerTable key={kind} picked={picked} servers={servers}>
        {choice}
      </ServerTable>
    );
  }
  if (!data) {
    return (
      <div className="flex flex-col items-start gap-2.5">
        {choice}
        {isError ? (
          <LoadError
            title="Could not load the built-in tools and the commands."
            error={error}
            onRetry={() => void refetch()}
            retrying={isFetching}
          />
        ) : (
          <Waiting className="h-[300px] w-full" />
        )}
      </div>
    );
  }
  return kind === 'own' ? (
    <BuiltInTools key={kind} tools={data.built_in}>
      {choice}
    </BuiltInTools>
  ) : (
    <Commands key={kind} commands={data.commands}>
      {choice}
    </Commands>
  );
}

const isTemporary = ({ row }: Server) => row.only_temporary === true;
const isNamed = (server: Server) => !isTemporary(server) && !hasNoName(server.row.name);

const SOURCES: ReadonlyArray<Filter<Server>> = [
  ...Object.entries(ORIGIN_NAMES).map(([id, name]) => ({
    id,
    name,
    has: (server: Server) => isNamed(server) && server.row.origin === id,
  })),
  {
    id: 'other',
    name: 'Not known',
    has: (server) => isNamed(server) && server.row.origin === undefined,
  },
  {
    id: 'nameless',
    name: 'Without a name',
    has: (server) => !isTemporary(server) && hasNoName(server.row.name),
  },
  { id: 'temporary', name: 'Temporary folders', has: isTemporary },
];
const sourceOf = (server: Server) =>
  isTemporary(server) ? 'Temporary folder' : server.row.origin && ORIGIN_NAMES[server.row.origin];

const hadOf = ({ row }: Server) => Math.max(row.listed_sessions, row.used_sessions);

/** What asks for something comes first. Those without a name and of temporary folders tell the least. */
const rankOf = (server: Server) => {
  const mark = markOf(server);
  return mark === 'repair' ? 0 : mark === 'decide' ? 1 : isNamed(server) ? 2 : 3;
};

function ServerTable({
  children,
  picked,
  servers,
}: {
  children: ReactNode;
  picked?: string;
  servers: readonly Server[];
}) {
  const keep = useKeepList();
  const now = new Date();
  const pathOf = ({ row }: Server) => keep(serverPath(row.name, 'all'));
  const columns: Array<Column<Server>> = [
    {
      id: 'name',
      title: 'Server',
      width: '21%',
      by: ({ row }) => serverName(row.name).toLowerCase(),
      cell: (server) => (
        <Link
          id={idOf(server.row.name)}
          to={pathOf(server)}
          title={serverName(server.row.name)}
          className={NAME_LINK}
        >
          {serverName(server.row.name)}
        </Link>
      ),
    },
    {
      id: 'source',
      title: 'From',
      width: '11%',
      isExtra: true,
      by: sourceOf,
      cell: (server) => <span className="text-fg-2">{sourceOf(server) ?? <Nothing />}</span>,
    },
    {
      id: 'agents',
      title: 'Used by',
      width: '12%',
      isExtra: true,
      by: ({ row }) => agentsText(row.used_by.map(({ agent }) => agent)) || undefined,
      cell: ({ row }) => <Agents agents={row.used_by.map(({ agent }) => agent)} />,
    },
    {
      id: 'used',
      title: 'Used in',
      width: '16%',
      isNumber: true,
      by: ({ row }) => row.used_sessions,
      cell: (server) => <UsedIn had={hadOf(server)} used={server.row.used_sessions} />,
    },
    {
      id: 'failed',
      title: 'Failed calls',
      width: '11%',
      isNumber: true,
      isExtra: true,
      by: ({ row }) => (row.uses > 0 ? row.failed : undefined),
      cell: ({ row }) => <Failed all={row.uses} failed={row.failed} />,
    },
    {
      id: 'last',
      title: 'Last use',
      width: '9%',
      isNumber: true,
      isExtra: true,
      by: ({ row }) => row.last_used_at,
      cell: ({ row }) =>
        row.last_used_at ? (
          <span className="text-fg-2">{ageText(row.last_used_at, now)}</span>
        ) : (
          <Nothing />
        ),
    },
    {
      id: 'state',
      title: 'State',
      width: '20%',
      by: (server) => `${rankOf(server)} ${stateOf(server)}`,
      cell: (server) => {
        const mark = markOf(server);
        return (
          <State
            mark={mark}
            name={serverName(server.row.name)}
            to={
              mark === 'repair'
                ? toDoPath('tools', FAILING_SERVERS)
                : mark === 'decide'
                  ? toDoPath('tools', SERVERS_OFF)
                  : undefined
            }
          >
            {stateOf(server)}
          </State>
        );
      },
    },
  ];
  return (
    <ListTable
      columns={columns}
      filters={SOURCES}
      isNarrow={picked !== undefined}
      keyOf={({ row }) => row.name}
      label="MCP servers"
      nameOf={({ row }) => serverName(row.name)}
      picked={picked}
      rows={servers}
      sort="state"
      toOf={pathOf}
      what="server"
    >
      {children}
    </ListTable>
  );
}

/** One thing for each server. How often it is used stands in a column of its own. */
function stateOf(server: Server): string {
  if (server.claims.length > 0) return failsText(server);
  if (server.idleFor.length > 0) {
    return `Not used by ${server.idleFor.map((agent) => AGENT_NAMES[agent]).join(' or ')}`;
  }
  return server.row.used_sessions > 0 ? 'In use' : 'Not used so far';
}

function Failed({ all, failed }: { all: number; failed: number }) {
  if (all === 0) return <Nothing />;
  return (
    <span title={`${count(failed)} of ${count(all)} calls failed, ${shareText(failed, all)}`}>
      <span className={failed / all > MANY_FAILED ? 'font-medium text-err' : ''}>
        {count(failed)}
      </span>{' '}
      <span className="text-fg-3">of {count(all)}</span>
    </span>
  );
}

/** The tools that an agent has without a server. */
export function BuiltInTools({
  children,
  tools,
}: {
  children?: ReactNode;
  tools: readonly CodingTool[];
}) {
  const most = Math.max(1, ...tools.map(({ calls }) => calls));
  /** Not those of an agent that keeps no results. */
  const known = ({ calls, without_result = 0 }: CodingTool) => calls - without_result;
  const columns: Array<Column<CodingTool>> = [
    {
      id: 'name',
      title: 'Tool',
      width: '24%',
      by: ({ name }) => name.toLowerCase(),
      cell: ({ name }) => (
        <span title={name} className="font-mono text-[12px]">
          {name}
        </span>
      ),
    },
    {
      id: 'agents',
      title: 'Agents',
      width: '18%',
      isExtra: true,
      by: ({ agents }) => agentsText(agents),
      cell: ({ agents }) => <Agents agents={agents} />,
    },
    {
      id: 'calls',
      title: 'Calls',
      width: '26%',
      isNumber: true,
      by: ({ calls }) => calls,
      cell: ({ calls }) => <Amount most={most} value={calls} />,
    },
    {
      id: 'failed',
      title: 'Failed',
      width: '18%',
      isNumber: true,
      by: (tool) => (known(tool) > 0 ? tool.failed : undefined),
      cell: (tool) =>
        known(tool) > 0 ? (
          <FailedShare all={known(tool)} failed={tool.failed} />
        ) : (
          <span className="text-fg-3">{NOT_KNOWN}</span>
        ),
    },
    {
      id: 'takes',
      title: 'Usually takes',
      width: '14%',
      isNumber: true,
      isExtra: true,
      by: ({ median_duration_ms }) => median_duration_ms,
      cell: ({ median_duration_ms }) =>
        median_duration_ms === undefined ? (
          <Nothing />
        ) : (
          <span className="text-fg-2">{formatDuration(median_duration_ms)}</span>
        ),
    },
  ];
  return (
    <ListTable
      columns={columns}
      keyOf={({ name }) => name}
      label="Built-in tools"
      nameOf={({ name }) => name}
      rows={tools}
      sort="-calls"
      toOf={() => undefined}
      what="tool"
    >
      {children}
    </ListTable>
  );
}

/** Those that failed. A click leads to the last failed run. */
function Commands({
  children,
  commands,
}: {
  children: ReactNode;
  commands: readonly CodingFailingCommand[];
}) {
  const now = new Date();
  const columns: Array<Column<CodingFailingCommand>> = [
    {
      id: 'name',
      title: 'Command that failed',
      width: '30%',
      by: ({ name }) => name.toLowerCase(),
      cell: ({ name, proof }) => (
        <Link to={proofPath(proof)} title={name} className={NAME_LINK}>
          {name}
        </Link>
      ),
    },
    {
      id: 'runs',
      title: 'Runs',
      width: '12%',
      isNumber: true,
      by: ({ runs }) => runs,
      cell: ({ runs }) => count(runs),
    },
    {
      id: 'failed',
      title: 'Failed',
      width: '40%',
      isNumber: true,
      by: ({ failed }) => failed,
      cell: ({ failed, runs }) => (
        <span className="grid grid-cols-[minmax(0,1fr)_84px] items-center gap-2 max-md:block">
          <span className="max-md:hidden">
            <Bar color="var(--alarm)" share={failed / runs} />
          </span>
          <span className="text-right">
            <FailedShare all={runs} failed={failed} />
          </span>
        </span>
      ),
    },
    {
      id: 'last',
      title: 'Last failed',
      width: '18%',
      isNumber: true,
      isExtra: true,
      by: ({ last_failed_at }) => last_failed_at,
      cell: ({ last_failed_at }) => (
        <span className="text-fg-2">{ageText(last_failed_at, now)}</span>
      ),
    },
  ];
  return (
    <ListTable
      columns={columns}
      keyOf={({ name }) => name}
      label="Commands that failed"
      nameOf={({ name }) => name}
      rows={commands}
      sort="-failed"
      toOf={({ proof }) => proofPath(proof)}
      what="command"
    >
      {children}
    </ListTable>
  );
}

const Amount = ({ most, value }: { most: number; value: number }) => (
  <span className="grid grid-cols-[minmax(0,1fr)_52px] items-center gap-2 max-md:block">
    <Bar share={value / most} />
    <span className="text-right">{count(value)}</span>
  </span>
);

const FailedShare = ({ all, failed }: { all: number; failed: number }) => (
  <>
    <span className={failed / all > MANY_FAILED ? 'text-err' : 'text-fg-2'}>{count(failed)}</span>
    <span className="ml-2 inline-block w-9 text-fg-3">{shareText(failed, all)}</span>
  </>
);
