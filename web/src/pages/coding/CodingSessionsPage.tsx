import { useEffect, useState } from 'react';
import { Link, useOutletContext, useSearchParams } from 'react-router-dom';
import type { CodingFinding, CodingStatus } from '../../api/coding';
import { Btn, SearchInput } from '../../components/DebuggerKit';
import { LoadErrorState } from '../../components/ui/PageState';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { FindingPicture } from './findings/FindingPicture';
import { FilterSelect, TrialMark } from './parts';
import { useCodingFindings, useCodingSessions } from './queries';
import { SessionsTable } from './SessionsTable';
import { readSessionsSearch, SORT_NAMES } from './sessionsSearch';
import {
  AGENT_NAMES,
  FACT_FILTERS,
  FINDING_KINDS,
  findingPath,
  findingTitle,
  isOpen,
  plural,
} from './words';

const MAX_SEARCH = 200;
const SEARCH_DELAY_MS = 200;
const FINDINGS_SHOWN = 3;

export function CodingSessionsPage() {
  useDocumentTitle('Coding agents');
  const status = useOutletContext<CodingStatus>();
  const [search, setSearch] = useSearchParams();
  const query = readSessionsSearch(search);
  const sessionsQuery = useCodingSessions(query, status.import?.sessions);
  const pages = sessionsQuery.data?.pages ?? [];
  const sessions = pages.flatMap((page) => page.sessions);
  const { facets, total } = pages.at(-1) ?? {};
  // An agent that Continua learned to read after the person gave the consent.
  const unread = status.agents.some((source) => source.consented)
    ? status.agents.filter((source) => source.found && !source.consented)
    : [];
  const filtered = Boolean(query.agent || query.repository || query.fact || query.q);

  const setFilter = (key: string, value: string | undefined) => {
    setSearch(
      (current) => {
        const next = new URLSearchParams(current);
        if (value) next.set(key, value);
        else next.delete(key);
        return next;
      },
      { replace: true }
    );
  };
  const clearFilters = () => {
    setSearch(query.sort ? { sort: query.sort } : {}, { replace: true });
  };

  return (
    <>
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-1 px-5 pb-1 pt-4">
        <h1 className="m-0 font-condensed text-[22px] font-semibold leading-tight tracking-[-0.01em] text-fg">
          Coding agents
        </h1>
        <span className="font-mono text-xs text-fg-3" role="status">
          {total === undefined ? null : `${plural(total, 'session')}${filtered ? ' found' : ''}`}
        </span>
        {unread.map(({ agent }) => (
          <Link
            key={agent}
            to="/agents/reader"
            className="ml-auto text-xs text-accent hover:underline"
          >
            Continua can read {AGENT_NAMES[agent]} too
          </Link>
        ))}
      </header>

      {filtered ? null : <FoundInSessions />}

      <div className="flex flex-wrap items-center gap-x-1 gap-y-2 border-b border-line px-5 pb-2 pt-3">
        <div role="group" aria-label="What to look at" className="flex flex-wrap gap-1">
          <FactFilter
            active={!query.fact}
            label="All"
            onClick={() => setFilter('fact', undefined)}
          />
          {facets?.facts.map(({ count, value }) => (
            <FactFilter
              key={value}
              active={query.fact === value}
              count={count}
              label={FACT_FILTERS[value as keyof typeof FACT_FILTERS]}
              onClick={() => setFilter('fact', query.fact === value ? undefined : value)}
            />
          ))}
        </div>
        <div className="ml-auto flex flex-wrap items-center gap-1.5">
          <SessionSearch value={query.q ?? ''} onChange={(q) => setFilter('q', q || undefined)} />
          <FilterSelect
            label="Agent"
            value={query.agent}
            onChange={(value) => setFilter('agent', value)}
            options={(facets?.agents ?? []).map(({ count, value }) => ({
              value,
              count,
              label: AGENT_NAMES[value as keyof typeof AGENT_NAMES],
            }))}
          />
          <FilterSelect
            label="Repository"
            value={query.repository}
            onChange={(value) => setFilter('repository', value)}
            options={(facets?.repositories ?? []).map(({ count, label, value }) => ({
              value,
              count,
              label: label ?? value,
            }))}
          />
          <select
            aria-label="Order"
            value={query.sort ?? 'last_activity'}
            onChange={(event) =>
              setFilter(
                'sort',
                event.target.value === 'last_activity' ? undefined : event.target.value
              )
            }
            className="h-7 rounded-[3px] border border-line-strong bg-panel px-1.5 text-xs text-fg outline-none focus-visible:ring-2 focus-visible:ring-accent"
          >
            {Object.entries(SORT_NAMES).map(([value, label]) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </select>
        </div>
      </div>

      {sessionsQuery.isError && sessions.length === 0 ? (
        <LoadErrorState onRetry={() => void sessionsQuery.refetch()}>
          Could not load the sessions: {sessionsQuery.error.message}
        </LoadErrorState>
      ) : sessionsQuery.isSuccess && sessions.length === 0 ? (
        <div className="px-5 py-12 text-[13px] text-fg-2">
          {filtered ? (
            <>
              <p className="m-0">No session matches these filters.</p>
              <Btn className="mt-3" kind="secondary" size="sm" onClick={clearFilters}>
                Clear the filters
              </Btn>
            </>
          ) : (
            <p className="m-0">No sessions yet. They show up here while your agents work.</p>
          )}
        </div>
      ) : (
        <SessionsTable sessions={sessions} sort={query.sort ?? 'last_activity'} />
      )}
      {sessionsQuery.hasNextPage ? (
        <div className="flex items-center gap-3 px-5 py-4 text-[13px]">
          <Btn
            busy={sessionsQuery.isFetchingNextPage}
            kind="secondary"
            size="sm"
            onClick={() => void sessionsQuery.fetchNextPage()}
          >
            Show more
          </Btn>
          {sessionsQuery.isFetchNextPageError ? (
            <span role="alert" className="text-err">
              {sessionsQuery.error.message}
            </span>
          ) : null}
        </div>
      ) : null}
    </>
  );
}

function FactFilter({
  active,
  count,
  label,
  onClick,
}: {
  active: boolean;
  count?: number;
  label: string;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      aria-pressed={active}
      onClick={onClick}
      className={`h-7 rounded-[3px] px-2 text-xs ${
        active
          ? 'bg-sel font-semibold text-fg shadow-[inset_0_-2px_0_var(--mark)]'
          : 'text-fg-2 hover:bg-hover hover:text-fg'
      }`}
    >
      {label}
      {count == null ? null : (
        <span className="ml-1.5 font-mono text-[11px] font-normal">{count}</span>
      )}
    </button>
  );
}

function SessionSearch({ onChange, value }: { onChange: (value: string) => void; value: string }) {
  const [draft, setDraft] = useState(value);
  // The value has no space at its end, so writing it back while the person types would eat one.
  useEffect(() => setDraft((current) => (current.trim() === value ? current : value)), [value]);
  useEffect(() => {
    const text = draft.trim();
    if (text === value) return;
    const timer = window.setTimeout(() => onChange(text), SEARCH_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [draft, onChange, value]);

  return (
    <SearchInput
      aria-label="Search sessions"
      maxLength={MAX_SEARCH}
      placeholder="Task, repository, branch"
      value={draft}
      onChange={(event) => setDraft(event.target.value)}
      onClear={() => setDraft('')}
      widthClass="w-[176px]"
    />
  );
}

/** The open findings that ask for something, above the list. Without one, there is nothing here. */
function FoundInSessions() {
  const findings = useCodingFindings().data?.findings ?? [];
  const open = FINDING_KINDS.filter(({ kind }) => kind !== 'not_seen_again').flatMap(({ kind }) =>
    findings.filter((finding) => finding.kind === kind && isOpen(finding))
  );
  if (open.length === 0) return null;
  return (
    <section aria-labelledby="found-title" className="px-5 pb-1 pt-3">
      <h2 id="found-title" className="m-0 text-xs font-normal text-fg-3">
        Found in your sessions
      </h2>
      <ul className="m-0 mt-1.5 list-none border-t border-line-strong p-0">
        {open.slice(0, FINDINGS_SHOWN).map((finding) => (
          <li key={finding.id}>
            <FindingRow finding={finding} />
          </li>
        ))}
      </ul>
      {open.length > FINDINGS_SHOWN ? (
        <Link
          to="/agents/findings"
          className="mt-2 inline-block text-xs text-accent hover:underline"
        >
          All {open.length} findings
        </Link>
      ) : null}
    </section>
  );
}

function FindingSentence({ finding }: { finding: CodingFinding }) {
  const { repeated, repository, unmarked_failures, worked_instead } = finding;
  const command = (text: string) => (
    <span className="font-mono text-[13px] font-medium">{text}</span>
  );
  return (
    <span className="min-w-0 text-[14px] leading-5 text-fg">
      {unmarked_failures ? (
        <>
          {command(unmarked_failures.check)} failed {plural(unmarked_failures.failed, 'time')} in{' '}
          {repository.name}.{' '}
          <span className="text-err">
            {plural(unmarked_failures.unmarked, 'time')} the log has no error mark.
          </span>
        </>
      ) : worked_instead ? (
        <>
          {command(worked_instead.failed_command)} failed in{' '}
          {plural(worked_instead.failed_sessions, 'session')} of {repository.name}. In{' '}
          {worked_instead.worked_sessions}, another command worked soon after it.
        </>
      ) : repeated ? (
        <>
          {findingTitle(finding)} of {repository.name}.
        </>
      ) : null}
    </span>
  );
}

function FindingRow({ finding }: { finding: CodingFinding }) {
  return (
    <Link
      to={findingPath(finding.id)}
      className="group grid items-center gap-x-6 gap-y-2 border-b border-line py-2.5 hover:bg-hover md:grid-cols-[minmax(0,1fr)_minmax(0,320px)_auto]"
    >
      <FindingSentence finding={finding} />
      <FindingPicture finding={finding} />
      <span className="flex items-baseline justify-end gap-3 whitespace-nowrap text-xs">
        <TrialMark finding={finding} />
        <span className="font-medium text-accent group-hover:underline">
          {finding.change ? 'See what to change' : 'Make a skill'}
        </span>
      </span>
    </Link>
  );
}
