import { useSearchParams } from 'react-router-dom';
import type { CodingClaim, CodingExtension, CodingTool } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { NumberCard, NumberCards, PartsBar, TrendLine } from '../charts/NumberCard';
import { StackedChart } from '../charts/StackedChart';
import { REST } from '../home/chartData';
import { Card, CardHead, LoadError, PAGE, PICKED_CARD, PageTitle, STACK, Waiting } from '../kit';
import { SERIES } from '../projectLook';
import { useCodingClaims, useCodingExtensions, useCodingTools } from '../queries';
import { UseList } from '../skills/UseList';
import { useEver } from '../skills/useEver';
import { verdictOf } from '../skills/verdict';
import { slotsOf, usesIn } from '../skills/uses';
import { periodTitle, useAllTime, useCodingView } from '../view';
import { plural, serverName } from '../words';
import { useScrollToPicked } from '../scrollToPicked';
import { BuiltInTools } from './BuiltInTools';
import { FailingCommands } from './FailingCommands';
import { ServerPeek } from './ServerPeek';

/** For what is scrolled to, below the bar. */
const BELOW_BAR = 'scroll-mt-[calc(var(--top)+12px)]';
const TWO_COLUMNS = '(min-width: 1181px)';
const WITH_SIDE =
  'grid items-stretch gap-3 min-[1181px]:grid-cols-[minmax(0,1.75fr)_minmax(320px,1fr)]';
const sum = (values: readonly number[]) => values.reduce((all, value) => all + value, 0);
const write = (value: number) => value.toLocaleString('en-US');

/** The MCP servers and the built-in tools: how often they were called, and what does not work. */
export function ToolsPage() {
  useDocumentTitle('Tools and MCP');
  const isWide = useMediaQuery(TWO_COLUMNS);
  const { period, query } = useCodingView();
  const { everOf } = useEver();
  const [search] = useSearchParams();
  const wanted = search.get('server');
  const card = useScrollToPicked<HTMLDivElement>(wanted ?? undefined, !isWide);
  const serversQuery = useCodingExtensions(query);
  const toolsQuery = useCodingTools(query);
  const { data: seen } = useCodingClaims(useAllTime());
  const failing = (name: string): CodingClaim | undefined =>
    seen?.claims.find(
      ({ extension, kind, still_true }) =>
        kind === 'failing_extension' &&
        still_true !== 'no' &&
        extension?.kind === 'mcp_server' &&
        extension.name === name
    );
  const servers = serversQuery.data?.extensions
    .filter(({ kind }) => kind === 'mcp_server')
    .sort((a, b) => b.uses - a.uses);
  if (!servers) {
    return (
      <div className={`${PAGE} ${STACK}`}>
        <PageTitle>Tools and MCP</PageTitle>
        {serversQuery.isError ? (
          <LoadError
            title="Could not load the servers."
            error={serversQuery.error}
            onRetry={() => void serversQuery.refetch()}
          />
        ) : (
          <Waiting className="h-[620px]" />
        )}
      </div>
    );
  }
  const used = servers.filter(({ uses }) => uses > 0);
  const slots = slotsOf(used, period, query.from);
  const colorOf = (name: string) => {
    const place = used.findIndex((server) => server.name === name);
    return place === -1 || place >= SERIES ? REST : `var(--series-${place + 1})`;
  };
  const tagOf = (server: CodingExtension) => {
    if (failing(server.name)) return { text: 'Fails often', tone: 'bg-err-bg text-err' };
    const { text, tone } = verdictOf(server, period, everOf(server));
    return tone === 'look' ? { text, tone: 'bg-warn-bg text-warn' } : undefined;
  };
  const open = servers.find(({ name }) => name === wanted) ?? servers[0];
  const peek = open ? (
    <ServerPeek
      key={open.name}
      claim={failing(open.name)}
      color={colorOf(open.name)}
      ever={everOf(open)}
      server={open}
      slots={slots}
    />
  ) : null;
  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Tools and MCP</PageTitle>
      <Numbers
        builtIn={toolsQuery.data?.built_in}
        servers={servers}
        failing={servers.filter(({ name }) => failing(name)).length}
        trend={slots.starts.map((_, slot) => sum(used.map((one) => usesIn(one, slots)[slot])))}
        step={slots.step}
      />
      <div className={WITH_SIDE}>
        <Card labelledBy="calls" className="flex flex-col">
          <CardHead id="calls" title="Calls to your MCP servers" note={`per ${slots.step}`} />
          {used.length === 0 ? (
            <p className="m-0 text-fg-2">No server was called in this time.</p>
          ) : (
            <StackedChart
              label="Calls to MCP servers over time"
              least={1}
              series={[
                ...used.slice(0, SERIES).map((server) => ({
                  id: server.name,
                  name: serverName(server.name),
                  color: colorOf(server.name),
                  values: usesIn(server, slots),
                })),
                {
                  id: 'others',
                  name: 'Others',
                  color: REST,
                  values: slots.starts.map((_, slot) =>
                    sum(used.slice(SERIES).map((server) => usesIn(server, slots)[slot]))
                  ),
                },
              ]}
              slots={slots.slots}
              write={write}
            />
          )}
        </Card>
        {toolsQuery.data ? (
          <FailingCommands commands={toolsQuery.data.commands} />
        ) : toolsQuery.isError ? null : (
          <Waiting className="h-full min-h-[320px]" />
        )}
      </div>
      <div className="grid items-start gap-3 min-[1181px]:grid-cols-[minmax(0,1.75fr)_minmax(320px,1fr)]">
        <div className={STACK}>
          <Card labelledBy="servers" className="!pb-1.5">
            <CardHead id="servers" title="MCP servers" note={periodTitle(period)}>
              <span className="text-xs text-fg-3">
                Each one adds its instructions to every session that loads it, used or not
              </span>
            </CardHead>
            {servers.length === 0 ? (
              <p className="m-0 pb-2 text-fg-2">
                The sessions that you are looking at name no MCP servers.
              </p>
            ) : (
              <UseList
                beside={isWide}
                colorOf={colorOf}
                extensions={servers}
                label="MCP servers"
                nameOf={({ name }) => serverName(name)}
                nameTitle="Server"
                picked={open?.name}
                replace
                slots={slots}
                tagOf={tagOf}
                toOf={(name) => `?server=${encodeURIComponent(name)}`}
                usesTitle="Calls"
              />
            )}
          </Card>
          {isWide ? null : (
            <div ref={card} className={BELOW_BAR}>
              {peek}
            </div>
          )}
          {toolsQuery.data ? (
            <BuiltInTools tools={toolsQuery.data.built_in} />
          ) : toolsQuery.isError ? (
            <LoadError
              title="Could not load the built-in tools and the commands."
              error={toolsQuery.error}
              onRetry={() => void toolsQuery.refetch()}
              retrying={toolsQuery.isFetching}
            />
          ) : (
            <Waiting className="h-[320px]" />
          )}
        </div>
        {isWide ? <div className={`rounded-[10px] ${PICKED_CARD}`}>{peek}</div> : null}
      </div>
    </div>
  );
}

function Numbers({
  builtIn,
  failing,
  servers,
  step,
  trend,
}: {
  /** Absent while nobody knows. */
  builtIn?: readonly CodingTool[];
  failing: number;
  servers: readonly CodingExtension[];
  step: string;
  trend: readonly number[];
}) {
  const used = servers.filter(({ uses }) => uses > 0).length;
  const loads = sum(servers.map((one) => Math.max(one.listed_sessions, one.used_sessions)));
  const needed = sum(servers.map(({ used_sessions }) => used_sessions));
  const calls = sum(servers.map(({ uses }) => uses));
  const builtInCalls = sum((builtIn ?? []).map((tool) => tool.calls));
  const builtInFailed = sum((builtIn ?? []).map((tool) => tool.failed));
  return (
    <NumberCards label="Your tools in numbers">
      <NumberCard
        name="Servers in use"
        value={`${used} of ${servers.length}`}
        note={
          failing > 0
            ? `${plural(failing, 'server')} ${failing === 1 ? 'fails' : 'fail'} often`
            : `${servers.length - used} were loaded, and nobody used them`
        }
      >
        <PartsBar
          colors={['var(--series-1)', 'var(--bar)']}
          parts={[used, servers.length - used]}
        />
      </NumberCard>
      <NumberCard
        name="Calls to servers"
        value={write(calls)}
        note={`${(calls / Math.max(1, trend.length)).toFixed(1)} per ${step}`}
      >
        <TrendLine color="var(--series-1)" values={trend} />
      </NumberCard>
      <NumberCard
        name="Loaded for nothing"
        value={`${loads > 0 ? Math.round((100 * (loads - needed)) / loads) : 0}%`}
        note={`${write(loads - needed)} of ${write(loads)} loads were never used`}
      >
        <PartsBar colors={['var(--warn)', 'var(--bar)']} parts={[loads - needed, needed]} />
      </NumberCard>
      <NumberCard
        name="Built-in tools that failed"
        value={builtInCalls === 0 ? '–' : `${((100 * builtInFailed) / builtInCalls).toFixed(1)}%`}
        note={builtIn ? `${write(builtInFailed)} of ${plural(builtInCalls, 'call')}` : undefined}
      >
        <PartsBar
          colors={['var(--alarm)', 'var(--bar)']}
          parts={[builtInFailed, builtInCalls - builtInFailed]}
        />
      </NumberCard>
    </NumberCards>
  );
}
