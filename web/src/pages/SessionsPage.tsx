import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { useCallback, useEffect, useState } from 'react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { Download } from 'lucide-react';
import { fetchSessions, isAuthError, type Session } from '../api/client';
import { AuthErrorBanner } from '../components/AuthErrorBanner';
import {
  Btn,
  Chip,
  DataTable,
  FilterBar,
  SearchInput,
  Td,
  Th,
  Tr,
} from '../components/DebuggerKit';
import { DateTime } from '../components/ui/DateTime';
import { PageHeader } from '../components/ui/PageHeader';
import { PaginationControls } from '../components/PaginationControls';
import { useSessionsSearchParams } from '../hooks/useSessionsSearchParams';
import { DEFAULT_PAGE_SIZE, getLastValidOffset } from '../utils/pagination';
import { buildSessionsQueryString } from '../utils/sessionsSearchParams';
import { shortId } from './session/sessionDisplay';
import { appendProjectToPath } from '../utils/projectSearchParams';
import { downloadJsonFile } from '../utils/downloadJson';

const DEBOUNCE_MS = 300;
const EMPTY_SESSIONS: Session[] = [];
const USER_SEARCH_PREFIX = 'user:';

function normalizeDraft(value: string): string {
  return value.trim();
}

export function SessionsPage() {
  return <SessionsContent />;
}

function SessionsContent() {
  const location = useLocation();
  const { filters, setFilters, clearAll } = useSessionsSearchParams();
  const [searchDraft, setSearchDraft] = useState(filters.q ?? '');
  const isSearchActive = Boolean(filters.q);
  const currentListUrl = `${location.pathname}${location.search}`;

  useEffect(() => {
    if (filters.q) {
      setSearchDraft(filters.q);
      return;
    }

    setSearchDraft(filters.user_id ? `${USER_SEARCH_PREFIX}${filters.user_id}` : '');
  }, [filters.q, filters.user_id]);

  const commitSearch = useCallback(
    (value: string) => {
      const normalizedValue = normalizeDraft(value);
      if (normalizedValue.toLowerCase().startsWith(USER_SEARCH_PREFIX)) {
        const userId = normalizeDraft(normalizedValue.slice(USER_SEARCH_PREFIX.length));
        setFilters({ q: undefined, user_id: userId || undefined }, 'replace');
        return;
      }

      setFilters({ q: normalizedValue || undefined }, 'replace');
    },
    [setFilters]
  );

  useEffect(() => {
    const committedSearchDraft = filters.q
      ? filters.q
      : filters.user_id
        ? `${USER_SEARCH_PREFIX}${filters.user_id}`
        : '';

    if (normalizeDraft(searchDraft) === committedSearchDraft) {
      return;
    }

    const timeoutId = window.setTimeout(() => {
      commitSearch(searchDraft);
    }, DEBOUNCE_MS);

    return () => window.clearTimeout(timeoutId);
  }, [commitSearch, filters.q, filters.user_id, searchDraft]);

  const handleCreatedSortToggle = useCallback(() => {
    if (isSearchActive) {
      return;
    }

    setFilters(
      {
        sort_by: 'created_at',
        sort_dir:
          filters.sort_by === 'created_at' && filters.sort_dir === 'asc'
            ? 'desc'
            : 'asc',
      },
      'push'
    );
  }, [filters.sort_by, filters.sort_dir, isSearchActive, setFilters]);

  const handleTraceCountSortToggle = useCallback(() => {
    if (isSearchActive) {
      return;
    }

    setFilters(
      {
        sort_by: 'trace_count',
        sort_dir:
          filters.sort_by === 'trace_count' && filters.sort_dir === 'asc'
            ? 'desc'
            : 'asc',
      },
      'push'
    );
  }, [filters.sort_by, filters.sort_dir, isSearchActive, setFilters]);

  const queryParams = { ...filters };
  const canonicalQueryString = buildSessionsQueryString(queryParams);
  const sessionsQuery = useQuery({
    queryKey: ['sessions', canonicalQueryString],
    queryFn: () => fetchSessions(queryParams),
    placeholderData: keepPreviousData,
  });

  const sessions = sessionsQuery.data?.sessions ?? EMPTY_SESSIONS;
  const total = sessionsQuery.data?.total ?? 0;
  const hasFilters = Boolean(filters.q || filters.user_id);
  const filterCount = Number(Boolean(filters.q)) + Number(Boolean(filters.user_id));
  const handleExport = useCallback(() => {
    downloadJsonFile('continua-sessions.json', {
      exported_at: new Date().toISOString(),
      source: currentListUrl,
      filters,
      total,
      count: sessions.length,
      sessions,
    });
  }, [currentListUrl, filters, sessions, total]);

  useEffect(() => {
    if (sessions.length !== 0 || total === 0 || filters.offset === 0) {
      return;
    }

    const lastValidOffset = getLastValidOffset(total, filters.limit ?? DEFAULT_PAGE_SIZE);
    if (lastValidOffset !== filters.offset) {
      setFilters({ offset: lastValidOffset }, 'replace');
    }
  }, [filters.limit, filters.offset, sessions.length, setFilters, total]);

  const firstRow = sessions.length > 0 ? filters.offset + 1 : 0;
  const lastRow = filters.offset + sessions.length;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader
        actions={
          <Btn kind="secondary" leadingIcon={Download} size="sm" onClick={handleExport}>
            Export
          </Btn>
        }
        title="Sessions"
      />

      <FilterBar
        count={filterCount}
        onClear={clearAll}
        right={
          <span className="font-mono text-xs tabular-nums text-fg-3">
            {sessionsQuery.isFetching && !sessionsQuery.isPending ? 'refreshing · ' : ''}
            {total === 0
              ? hasFilters
                ? 'No matching sessions'
                : 'No sessions'
              : `${firstRow}–${lastRow} of ${total} ${hasFilters ? 'matching ' : ''}session${
                  total === 1 ? '' : 's'
                }`}
          </span>
        }
      >
        <SearchInput
          aria-label="Search"
          value={searchDraft}
          onChange={(event) => setSearchDraft(event.target.value)}
          onClear={() => {
            setSearchDraft('');
            setFilters({ q: undefined, user_id: undefined }, 'push');
          }}
          placeholder="Search name, ID, or user…"
          title="Type user:<id> to filter by user"
          widthClass="w-full max-w-[320px]"
        />
        {filters.q && filters.user_id ? (
          <Chip
            closeLabel="Clear User filter"
            onClose={() => setFilters({ user_id: undefined }, 'push')}
          >
            <span>user:</span> <span>{filters.user_id}</span>
          </Chip>
        ) : null}
      </FilterBar>

      {sessionsQuery.error ? (
        isAuthError(sessionsQuery.error) ? (
          <AuthErrorBanner
            message={
              sessionsQuery.error instanceof Error
                ? sessionsQuery.error.message
                : 'Invalid or missing API key'
            }
          />
        ) : (
          <div className="border-b border-err-line bg-err-bg px-5 py-3 text-sm text-err">
            Error loading sessions:{' '}
            {sessionsQuery.error instanceof Error
              ? sessionsQuery.error.message
              : 'Unknown error'}
          </div>
        )
      ) : null}

      {sessionsQuery.isPending && !sessionsQuery.data ? (
        <div className="app-empty-state">Loading sessions...</div>
      ) : sessions.length === 0 ? (
        <div className="app-empty-state">
          <h2 className="text-base font-semibold text-fg">
            {hasFilters ? 'No matching sessions' : 'No sessions yet'}
          </h2>
          <p className="mt-2">
            {hasFilters
              ? 'Try broadening the filters or clearing them.'
              : 'Sessions are created when traces include a session identifier.'}
          </p>
        </div>
      ) : (
        <>
          <div className="min-h-0 flex-1 overflow-auto">
            <DataTable className="min-w-0 [&>table]:min-w-[640px]">
              <colgroup>
                <col className="w-[48%]" />
                <col className="w-[22%]" />
                <col className="w-[90px]" />
                <col className="w-[170px]" />
              </colgroup>
              <thead>
                <tr>
                  <Th className="pl-5 font-medium">Session</Th>
                  <Th className="font-medium">User</Th>
                  <Th
                    align="right"
                    className="font-medium"
                    sortable={!isSearchActive}
                    sortActive={filters.sort_by === 'trace_count'}
                    sortDir={filters.sort_dir}
                    onSort={handleTraceCountSortToggle}
                  >
                    Traces
                  </Th>
                  <Th
                    align="right"
                    className="pr-5 font-medium"
                    sortable={!isSearchActive}
                    sortActive={filters.sort_by === 'created_at'}
                    sortDir={filters.sort_dir}
                    onSort={handleCreatedSortToggle}
                  >
                    Created
                  </Th>
                </tr>
              </thead>
              <tbody>
                {sessions.map((session) => (
                  <SessionRow
                    key={session.id}
                    onFilterUser={(userId) =>
                      setFilters({ q: undefined, user_id: userId }, 'push')
                    }
                    projectId={filters.project_id}
                    returnTo={currentListUrl}
                    session={session}
                  />
                ))}
              </tbody>
            </DataTable>
          </div>
          <div className="border-t border-line px-5 py-2">
            <PaginationControls
              offset={filters.offset}
              pageSize={filters.limit ?? DEFAULT_PAGE_SIZE}
              total={total}
              currentItemCount={sessions.length}
              onOffsetChange={(offset) => setFilters({ offset }, 'push')}
              onPageSizeChange={(limit) => setFilters({ limit }, 'push')}
              onRepairOffset={(offset) => setFilters({ offset }, 'replace')}
            />
          </div>
        </>
      )}
    </div>
  );
}

function SessionRow({
  onFilterUser,
  projectId,
  returnTo,
  session,
}: {
  onFilterUser: (userId: string) => void;
  projectId?: string;
  returnTo: string;
  session: Session;
}) {
  const navigate = useNavigate();
  const sessionPath = appendProjectToPath(`/sessions/${session.id}`, projectId);
  const recordedName = session.name?.trim();

  return (
    <Tr
      className="cursor-pointer hover:bg-hover"
      onClick={(event) => {
        // Links and buttons handle their own clicks; a modified click or a
        // text selection (copying an ID) is not a request to open the row.
        if (
          (event.target as Element).closest('a, button') ||
          event.metaKey ||
          event.ctrlKey ||
          event.shiftKey ||
          event.altKey ||
          window.getSelection()?.toString()
        ) {
          return;
        }
        navigate(sessionPath, { state: { returnTo } });
      }}
    >
      <Td className="h-[50px] pl-5">
        <div className="flex min-w-0 flex-col gap-0.5">
          <Link
            to={sessionPath}
            state={{ returnTo }}
            className={`min-w-0 truncate text-fg hover:underline ${
              recordedName ? 'text-[13px] font-medium' : 'font-mono text-xs'
            }`}
          >
            {recordedName || session.external_id}
          </Link>
          <div className="flex min-w-0 items-center gap-1.5 font-mono text-[11px] text-fg-3">
            <span title={session.id}>{shortId(session.id)}</span>
            {recordedName ? (
              <>
                <span aria-hidden="true">·</span>
                <span className="truncate">{session.external_id}</span>
              </>
            ) : null}
          </div>
        </div>
      </Td>
      <Td className="font-mono text-xs">
        {session.user_id ? (
          <button
            type="button"
            title={`Show sessions for user ${session.user_id}`}
            aria-label={`Filter by user ${session.user_id}`}
            onClick={() => onFilterUser(session.user_id!)}
            className="max-w-full truncate rounded-[3px] text-fg-2 hover:text-accent hover:underline"
          >
            {session.user_id}
          </button>
        ) : (
          <span className="text-fg-3">—</span>
        )}
      </Td>
      <Td align="right" mono className="text-xs">
        {session.trace_count ?? '—'}
      </Td>
      <Td align="right" className="pr-5 font-mono text-xs text-fg-2">
        <DateTime value={session.created_at} />
      </Td>
    </Tr>
  );
}
