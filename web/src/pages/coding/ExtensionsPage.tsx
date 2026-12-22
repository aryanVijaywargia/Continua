import { useSearchParams } from 'react-router-dom';
import type { CodingAgentId, CodingExtension } from '../../api/coding';
import { DateTime } from '../../components/ui/DateTime';
import { PageHeader } from '../../components/ui/PageHeader';
import { LoadErrorState } from '../../components/ui/PageState';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { FilterSelect, SectionTitle } from './parts';
import { useCodingExtensions, useCodingFacets } from './queries';
import { readSessionsSearch } from './sessionsSearch';
import { AGENT_NAMES, plural } from './words';

const KINDS: ReadonlyArray<{ kind: CodingExtension['kind']; title: string }> = [
  { kind: 'skill', title: 'Skills' },
  { kind: 'mcp_server', title: 'MCP servers' },
];

export function ExtensionsPage() {
  useDocumentTitle('Skills and MCP servers');
  const [search, setSearch] = useSearchParams();
  const { agent, repository } = readSessionsSearch(search);
  const extensionsQuery = useCodingExtensions({ agent, repository });
  const facets = useCodingFacets().data;
  const { extensions = [], session_count } = extensionsQuery.data ?? {};
  const setFilter = (key: string, value: string | undefined) => {
    const next = new URLSearchParams(search);
    if (value) next.set(key, value);
    else next.delete(key);
    setSearch(next, { replace: true });
  };

  return (
    <>
      <PageHeader
        title="Skills and MCP servers"
        description={`What your agents could use, and what they did use${session_count === undefined ? '' : `, in ${plural(session_count, 'session')}`}.`}
        actions={
          <>
            <FilterSelect
              label="Agent"
              value={agent}
              onChange={(value) => setFilter('agent', value)}
              options={(facets?.agents ?? []).map(({ value }) => ({
                value,
                label: AGENT_NAMES[value as CodingAgentId],
              }))}
            />
            <FilterSelect
              label="Repository"
              value={repository}
              onChange={(value) => setFilter('repository', value)}
              options={(facets?.repositories ?? []).map(({ label, value }) => ({
                value,
                label: label ?? value,
              }))}
            />
          </>
        }
      />
      {extensionsQuery.isError && !extensionsQuery.data ? (
        <LoadErrorState onRetry={() => void extensionsQuery.refetch()}>
          Could not load the skills and servers: {extensionsQuery.error.message}
        </LoadErrorState>
      ) : (
        <div className="px-5 pb-16 pt-1">
          {KINDS.map(({ kind, title }) => {
            const rows = extensions.filter((extension) => extension.kind === kind);
            return rows.length > 0 ? <ExtensionTable key={kind} rows={rows} title={title} /> : null;
          })}
          {extensionsQuery.isSuccess && extensions.length === 0 ? (
            <p className="mt-8 text-[13px] text-fg-2">
              These sessions list no skills and no MCP servers.
            </p>
          ) : null}
          <p className="mt-7 max-w-[68ch] text-xs leading-[18px] text-fg-3">
            This comes from the session history. Continua does not read the config files of your
            agents, because those can hold keys. “No use seen” means only that these sessions show
            no use.
          </p>
        </div>
      )}
    </>
  );
}

const TH = 'border-b border-line-strong py-2 pr-4 text-left text-[11px] font-medium text-fg-3';
const TD = 'border-b border-line py-2.5 pr-4 align-top text-[13px]';

function ExtensionTable({ rows, title }: { rows: CodingExtension[]; title: string }) {
  return (
    <section className="mt-6" aria-label={title}>
      <SectionTitle>{title}</SectionTitle>
      <table className="mt-1 w-full table-fixed border-separate border-spacing-0">
        <colgroup>
          <col />
          <col className="w-[150px] sm:w-[230px]" />
          <col className="hidden w-[110px] sm:table-column" />
          <col className="hidden w-[30%] lg:table-column" />
        </colgroup>
        <thead>
          <tr>
            <th scope="col" className={TH}>
              Name
            </th>
            <th scope="col" className={TH}>
              Used in
            </th>
            <th scope="col" className={`${TH} hidden sm:table-cell`}>
              Last use
            </th>
            <th scope="col" className={`${TH} hidden lg:table-cell`}>
              By
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => (
            <tr key={row.name}>
              <th scope="row" className={`${TD} text-left font-normal`}>
                <span className="block truncate font-mono text-[13px] text-fg">{row.name}</span>
                {row.tools && row.tools.length > 0 ? (
                  <span className="mt-0.5 block font-mono text-[11px] leading-4 text-fg-3">
                    {row.tools.map((tool) => `${tool.value} ×${tool.count}`).join(', ')}
                  </span>
                ) : null}
              </th>
              <td className={TD}>
                <UseShare row={row} />
              </td>
              <td className={`${TD} hidden font-mono text-xs text-fg-2 sm:table-cell`}>
                {row.last_used_at ? <DateTime relative value={row.last_used_at} /> : null}
              </td>
              <td className={`${TD} hidden text-xs leading-[18px] text-fg-2 lg:table-cell`}>
                {row.used_by.map((use) => (
                  <span key={`${use.agent}-${use.model}`} className="block">
                    {AGENT_NAMES[use.agent]}{' '}
                    <span className="font-mono text-[11px]">{use.model}</span> ×{use.uses}
                  </span>
                ))}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

/** Under so many sessions, the counts do not say much about a skill or a server. */
const ENOUGH_SESSIONS = 20;

function UseShare({ row }: { row: CodingExtension }) {
  return (
    <>
      <UseCount row={row} />
      {row.listed_sessions < ENOUGH_SESSIONS ? (
        <span className="mt-0.5 block text-xs text-fg-3">not enough history</span>
      ) : null}
    </>
  );
}

function UseCount({ row }: { row: CodingExtension }) {
  if (row.uses === 0) {
    return (
      <span className="text-fg-3">
        No use seen <span className="text-xs">in {plural(row.listed_sessions, 'session')}</span>
      </span>
    );
  }
  // A tool can be used without a record that listed it.
  if (row.listed_sessions < row.used_sessions) {
    return <span className="text-fg">{plural(row.used_sessions, 'session')}</span>;
  }
  return (
    <span className="block max-w-[190px]">
      <span className="text-fg">
        {row.used_sessions} of {plural(row.listed_sessions, 'session')}
      </span>
      <span aria-hidden="true" className="mt-1 block h-[3px] rounded-sm bg-line">
        <span
          className="block h-full min-w-[3px] rounded-sm bg-fg-3"
          style={{ width: `${(100 * row.used_sessions) / row.listed_sessions}%` }}
        />
      </span>
    </span>
  );
}
