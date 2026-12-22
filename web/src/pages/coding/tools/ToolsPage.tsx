import { useSearchParams } from 'react-router-dom';
import type { CodingExtension } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  Bar,
  Chip,
  LoadError,
  NUMBER,
  PAGE,
  PageTitle,
  Planned,
  PlannedAction,
  SectionTitle,
  TD,
  TH,
  WaitingRows,
} from '../kit';
import { useCodingExtensions } from '../queries';
import { lastUseText, usedInText, verdictOf } from '../skills/verdict';
import { periodTitle, useCodingView, type Period } from '../view';
import { AGENT_NAMES, modelName, plural, serverName } from '../words';

/** The MCP servers that the agents could use, and which of their tools they did use. */
export function ToolsPage() {
  useDocumentTitle('Tools and MCP');
  const { advanced, period, query } = useCodingView();
  const [search, setSearch] = useSearchParams();
  const serversQuery = useCodingExtensions(query);
  const servers = serversQuery.data?.extensions.filter(({ kind }) => kind === 'mcp_server');
  const open = servers?.find(({ name }) => name === search.get('server')) ?? servers?.[0];

  return (
    <div className={PAGE}>
      <PageTitle
        lead={`MCP servers give an agent more tools. Each one adds its instructions to every session that loads it, used or not. Numbers: ${periodTitle(period)}.`}
      >
        Tools and MCP
      </PageTitle>
      <section aria-labelledby="servers" className="mt-6">
        <SectionTitle id="servers">Connected tools (MCP servers)</SectionTitle>
        {servers === undefined ? (
          serversQuery.isError ? (
            <LoadError
              title="Could not load the servers."
              error={serversQuery.error}
              onRetry={() => void serversQuery.refetch()}
            />
          ) : (
            <WaitingRows rows={4} />
          )
        ) : servers.length === 0 ? (
          <p className="mt-3 border-t border-line pt-5 text-fg-2">
            The sessions that you are looking at name no MCP servers.
          </p>
        ) : (
          <>
            <table className="mt-2 w-full border-separate border-spacing-0">
              <thead className="max-md:sr-only">
                <tr>
                  <th scope="col" className={TH}>
                    Server
                  </th>
                  <th scope="col" className={TH}>
                    What Continua sees
                  </th>
                  <th scope="col" className={`${TH} ${NUMBER} max-md:hidden`}>
                    Used in
                  </th>
                  <th scope="col" className={`${TH} ${NUMBER} max-md:hidden`}>
                    Calls
                  </th>
                  <th scope="col" className={`${TH} max-md:hidden`}>
                    Last use
                  </th>
                </tr>
              </thead>
              <tbody>
                {servers.map((server) => {
                  const verdict = verdictOf(server, period);
                  return (
                    <tr key={server.name} className={server === open ? 'bg-soft' : 'hover:bg-soft'}>
                      <th scope="row" className={`${TD} text-left !pl-2.5`}>
                        <button
                          type="button"
                          aria-pressed={server === open}
                          onClick={() => setSearch({ server: server.name }, { replace: true })}
                          className="break-all text-left font-mono text-[13.5px] font-semibold hover:underline max-md:min-h-[40px]"
                        >
                          {serverName(server.name)}
                        </button>
                        <span className="block text-[13px] font-normal text-fg-3 md:hidden">
                          used in {usedInText(server)}
                        </span>
                      </th>
                      <td className={TD}>
                        <Chip tone={verdict.tone}>{verdict.text}</Chip>
                      </td>
                      <td className={`${TD} ${NUMBER} max-md:hidden`}>{usedInText(server)}</td>
                      <td className={`${TD} ${NUMBER} max-md:hidden`}>{server.uses}</td>
                      <td className={`${TD} whitespace-nowrap text-fg-2 max-md:hidden`}>
                        {lastUseText(server)}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
            {open ? <Server period={period} server={open} /> : null}
          </>
        )}
      </section>
      {advanced ? (
        <section aria-labelledby="built-in" className="mt-9">
          <h2 id="built-in" className="m-0 flex items-center gap-2 text-base font-bold">
            Built-in tools <Planned />
          </h2>
          <p className="m-0 mt-1.5 max-w-[72ch] leading-[1.5] text-fg-2">
            How often the agents read, edited and ran commands, how often that failed, and how long
            it took. Until then, a session shows each of its calls.
          </p>
        </section>
      ) : null}
    </div>
  );
}

function Server({ period, server }: { period: Period; server: CodingExtension }) {
  const { listed_sessions, name, tools = [], used_by, used_sessions } = server;
  const verdict = verdictOf(server, period);
  const most = Math.max(1, ...tools.map(({ count }) => count));
  const unused = listed_sessions - used_sessions;
  return (
    <section
      aria-label={`The server ${serverName(name)}`}
      className="mt-5 rounded-[10px] border border-line-strong px-[22px] py-5"
    >
      <h3 className="m-0 flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <span className="break-all font-mono text-lg font-bold" title={name}>
          {serverName(name)}
        </span>
        <Chip tone={verdict.tone}>{verdict.text}</Chip>
      </h3>
      <p className="m-0 mt-2 font-semibold">
        {listed_sessions >= used_sessions
          ? `Loaded in ${plural(listed_sessions, 'session')} and used in ${used_sessions}.${
              unused > 0 && used_sessions > 0 ? ` The other ${unused} carried it for nothing.` : ''
            }`
          : `Used in ${plural(used_sessions, 'session')}.`}
      </p>
      {used_by.length > 0 ? (
        <p className="m-0 mt-1 text-fg-2">
          By{' '}
          {used_by
            .map(
              ({ agent, model, uses }) => `${modelName(model)} in ${AGENT_NAMES[agent]} (${uses})`
            )
            .join(', ')}
        </p>
      ) : null}
      {tools.length > 0 ? (
        <>
          <h4 className="m-0 mt-4 text-[13px] font-bold text-fg-3">Calls to each of its tools</h4>
          <ul className="m-0 mt-1.5 max-w-[560px] list-none p-0">
            {tools.map(({ count, value }) => (
              <li
                key={value}
                className="grid grid-cols-[minmax(0,1fr)_40px_30%] items-center gap-3 py-1"
              >
                <span className="truncate font-mono text-[13px]" title={value}>
                  {value}
                </span>
                <span className="text-right tabular-nums">{count}</span>
                <Bar share={count / most} />
              </li>
            ))}
          </ul>
        </>
      ) : null}
      {verdict.tone === 'look' ? (
        <div className="mt-4">
          <PlannedAction>Switch it off where it is not used</PlannedAction>
        </div>
      ) : null}
    </section>
  );
}
