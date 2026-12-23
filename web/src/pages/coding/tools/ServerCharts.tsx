import type { CodingExtension, CodingTool } from '../../../api/coding';
import { NumberCard, NumberCards, PartsBar, TrendLine } from '../charts/NumberCard';
import { StackedChart } from '../charts/StackedChart';
import { REST } from '../home/chartData';
import { Card, CardHead, LoadError, Waiting } from '../kit';
import { SERIES } from '../projectLook';
import { useCodingExtensions, useCodingTools } from '../queries';
import { UseList } from '../skills/UseList';
import { allUsesIn, slotsOf, usesIn } from '../skills/uses';
import { useCodingView } from '../view';
import { plural, serverName } from '../words';

const sum = (values: readonly number[]) => values.reduce((all, value) => all + value, 0);
const write = (value: number) => value.toLocaleString('en-US');

/** The numbers of the chosen period, for the Advanced view. */
export function ServerCharts({
  failing,
  toOf,
}: {
  failing: number;
  toOf: (name: string) => string;
}) {
  const { period, query } = useCodingView();
  const serversQuery = useCodingExtensions(query);
  const toolsQuery = useCodingTools(query);
  if (!serversQuery.data) {
    return serversQuery.isError ? (
      <LoadError
        title="Could not load the numbers of the servers."
        error={serversQuery.error}
        onRetry={() => void serversQuery.refetch()}
      />
    ) : (
      <Waiting className="h-[420px]" />
    );
  }
  const servers = serversQuery.data.extensions
    .filter(({ kind }) => kind === 'mcp_server')
    .sort((a, b) => b.uses - a.uses);
  const used = servers.filter(({ uses }) => uses > 0);
  const slots = slotsOf(used, period, query.from);
  const colorOf = (name: string) => {
    const place = used.findIndex((server) => server.name === name);
    return place === -1 || place >= SERIES ? REST : `var(--series-${place + 1})`;
  };
  return (
    <>
      <Numbers
        builtIn={toolsQuery.data?.built_in}
        servers={servers}
        failing={failing}
        trend={allUsesIn(used, slots)}
        step={slots.step}
      />
      <Card labelledBy="calls">
        <CardHead id="calls" title="Calls to your MCP servers" note={`per ${slots.step}`} />
        {used.length === 0 ? (
          <p className="m-0 text-fg-2">No server was called in this time.</p>
        ) : (
          <>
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
                  values: allUsesIn(used.slice(SERIES), slots),
                },
              ]}
              slots={slots.slots}
              write={write}
            />
            <div className="mt-4">
              <UseList
                colorOf={colorOf}
                extensions={used}
                label="MCP servers in this time"
                nameOf={({ name }) => serverName(name)}
                nameTitle="Server"
                replace={false}
                slots={slots}
                toOf={toOf}
                usesTitle="Calls"
              />
            </div>
          </>
        )}
      </Card>
    </>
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
  // Not those of an agent that keeps no results.
  const builtInCalls = sum((builtIn ?? []).map((tool) => tool.calls - (tool.without_result ?? 0)));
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
