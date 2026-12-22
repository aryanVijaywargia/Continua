import { Link, useSearchParams } from 'react-router-dom';
import type { CodingClaim, CodingExtension } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  Bar,
  Card,
  CardHead,
  Chip,
  Dot,
  DUO,
  HERO,
  Label,
  LoadError,
  PAGE,
  PageTitle,
  Planned,
  PlannedAction,
  Sentence,
  STACK,
  TEXT_LINK,
  Waiting,
} from '../kit';
import { useCodingClaims, useCodingExtensions } from '../queries';
import { ExtensionsTable, PICK, PICKED_CARD } from '../skills/ExtensionsTable';
import { UsedBy } from '../skills/UsedBy';
import { useEver } from '../skills/useEver';
import { verdictOf } from '../skills/verdict';
import { periodTitle, useAllTime, useCodingView } from '../view';
import { plural, proofPath, serverName } from '../words';

/** The MCP servers that the agents could use, and which of their tools they did use. */
export function ToolsPage() {
  useDocumentTitle('Tools and MCP');
  const { advanced, period, query } = useCodingView();
  const [search, setSearch] = useSearchParams();
  const serversQuery = useCodingExtensions(query);
  const { everOf } = useEver();
  const { data: seen } = useCodingClaims(useAllTime());
  const failing = (name: string) =>
    seen?.claims.find(
      ({ extension, kind, still_true }) =>
        kind === 'failing_extension' &&
        still_true !== 'no' &&
        extension?.kind === 'mcp_server' &&
        extension.name === name
    );
  const servers = serversQuery.data?.extensions.filter(({ kind }) => kind === 'mcp_server');
  const open = servers?.find(({ name }) => name === search.get('server')) ?? servers?.[0];

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle lead="MCP servers give an agent more tools. Each one adds its instructions to every session that loads it, used or not.">
        Tools and MCP
      </PageTitle>
      {servers === undefined && serversQuery.isError ? (
        <LoadError
          title="Could not load the servers."
          error={serversQuery.error}
          onRetry={() => void serversQuery.refetch()}
        />
      ) : null}
      <div className={DUO}>
        {servers ? (
          <Card labelledBy="servers">
            <CardHead id="servers" title="MCP servers" note={periodTitle(period)}>
              {servers.length > 0 ? (
                <span className="text-xs text-fg-3">Pick one to see more</span>
              ) : null}
            </CardHead>
            {servers.length === 0 ? (
              <p className="m-0 text-fg-2">
                The sessions that you are looking at name no MCP servers.
              </p>
            ) : (
              <ExtensionsTable
                everOf={everOf}
                extensions={servers}
                label="MCP servers"
                last={{
                  title: 'Calls',
                  cell: ({ uses }) => uses.toLocaleString('en-US'),
                  isNumber: true,
                }}
                nameOf={(server) => (
                  <>
                    <button
                      type="button"
                      aria-pressed={server === open}
                      onClick={() => setSearch({ server: server.name }, { replace: true })}
                      className={PICK}
                    >
                      {serverName(server.name)}
                    </button>
                    {failing(server.name) ? (
                      <span className="pointer-events-none mb-0.5 flex items-center gap-1.5 text-xs text-fg-2">
                        <Dot /> Fails often
                      </span>
                    ) : null}
                  </>
                )}
                nameTitle="Server"
                period={period}
                picked={open?.name}
              />
            )}
          </Card>
        ) : serversQuery.isError ? null : (
          <Waiting className="h-[220px]" />
        )}
        {open ? (
          <ServerCard
            claim={failing(open.name)}
            server={open}
            verdict={verdictOf(open, period, everOf(open))}
          />
        ) : serversQuery.isPending ? (
          <Waiting className="h-[260px]" />
        ) : null}
      </div>
      {advanced ? (
        <Card labelledBy="built-in">
          <CardHead id="built-in" title="Built-in tools">
            <Planned />
          </CardHead>
          <p className="m-0 text-fg-3">
            How often the agents read, edited and ran commands, how often that failed, and how long
            it took. Until then, a session shows each of its calls.
          </p>
        </Card>
      ) : null}
    </div>
  );
}

function ServerCard({
  claim,
  server,
  verdict,
}: {
  /** What the sessions show about its failures. */
  claim?: CodingClaim;
  server: CodingExtension;
  verdict: ReturnType<typeof verdictOf>;
}) {
  const { listed_sessions, name, tools = [], used_by, used_sessions } = server;
  const most = Math.max(1, ...tools.map(({ count }) => count));
  const unused = listed_sessions - used_sessions;
  return (
    <Card label={`The server ${serverName(name)}`} className={PICKED_CARD}>
      <div className="md:px-1 md:py-1">
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
          <h2 className={`${HERO} font-mono !text-base`} title={name}>
            {serverName(name)}
          </h2>
          <Chip tone={verdict.tone}>{verdict.text}</Chip>
        </div>
        <p className="m-0 mt-3 rounded-[8px] bg-soft px-3 py-2.5 font-medium">
          {listed_sessions >= used_sessions
            ? `Loaded in ${plural(listed_sessions, 'session')} and used in ${used_sessions || 'none'}.${
                unused > 0 && used_sessions > 0
                  ? ` The other ${unused} carried it for nothing.`
                  : ''
              }`
            : `Used in ${plural(used_sessions, 'session')}.`}
        </p>
        {claim ? (
          <p className="m-0 mt-3 text-fg-2">
            <Dot /> Over all time: <Sentence>{claim.says}</Sentence>{' '}
            {claim.proof[0] ? (
              <Link to={proofPath(claim.proof[0])} className={TEXT_LINK}>
                Show the proof
              </Link>
            ) : null}
          </p>
        ) : null}
        {tools.length > 0 ? (
          <>
            <Label as="h3" className="mt-5">
              Calls to its tools
            </Label>
            <ul className="m-0 list-none p-0">
              {tools.map(({ count, value }) => (
                <li key={value} className="py-1.5">
                  <span className="mb-[5px] flex items-baseline gap-2">
                    <span className="min-w-0 flex-1 truncate font-mono text-xs" title={value}>
                      {value}
                    </span>
                    <span className="font-medium">{count.toLocaleString('en-US')}</span>
                  </span>
                  <Bar share={count / most} />
                </li>
              ))}
            </ul>
          </>
        ) : null}
        <UsedBy heading="h3" usedBy={used_by} />
        {verdict.tone === 'look' ? (
          <div className="mt-4">
            <PlannedAction>Switch it off where it is not used</PlannedAction>
          </div>
        ) : null}
      </div>
    </Card>
  );
}
