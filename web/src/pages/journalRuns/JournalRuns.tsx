import { useRef } from 'react';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { useLocation, useNavigate, type To } from 'react-router-dom';
import { ArrowUpRight, FilterX, Workflow } from 'lucide-react';
import { fetchRuns } from '../../api/client';
import { Btn } from '../../components/DebuggerKit';
import { PaginationControls } from '../../components/PaginationControls';
import { PageHeader } from '../../components/ui/PageHeader';
import { LoadErrorState } from '../../components/ui/PageState';
import { TabPanel, Tabs } from '../../components/ui/Tabs';
import { normalizeUiPageSize } from '../../utils/pagination';
import { getProjectIdFromSearchParams } from '../../utils/projectSearchParams';
import { EmptyRunsState } from '../engineRuns/EmptyRunsState';
import { ENGINE_RUNS_POLL_MS } from '../engineRuns/engineRunsView';
import { queryErrorMessage } from '../traceDetail/queryError';
import { JournalRunPanel } from './JournalRunPanel';
import { JournalRunsTable } from './JournalRunsTable';
import { RUN_TABS, type RunsTab } from './journalRunsView';

const RUNS_GUIDE_URL = 'https://www.continua.in/docs/debugger/engine-runs';

/**
 * The runs of the journal (engine v2), newest first, and the selected run with its steps.
 * The URL keeps the status tab, the page, and the selected run. The page only reads, so
 * opening it does not start the engine.
 */
export function JournalRuns() {
  const location = useLocation();
  const navigate = useNavigate();
  const listRef = useRef<HTMLDivElement>(null);
  const selectedLinkRef = useRef<HTMLAnchorElement>(null);
  const searchParams = new URLSearchParams(location.search);
  const projectId = getProjectIdFromSearchParams(searchParams);
  const tab = RUN_TABS.find(({ id }) => id === searchParams.get('status')) ?? RUN_TABS[0];
  const status = tab.id === 'all' ? undefined : tab.id;
  const offset = Math.max(0, Number.parseInt(searchParams.get('offset') ?? '', 10) || 0);
  const limit = normalizeUiPageSize(searchParams.get('limit') ?? undefined);
  const selectedRunId = searchParams.get('run') ?? undefined;

  const runsQuery = useQuery({
    queryKey: ['journal-runs', projectId ?? null, status ?? null, offset, limit],
    queryFn: () => fetchRuns({ status, limit, offset }),
    placeholderData: keepPreviousData,
    refetchInterval: ENGINE_RUNS_POLL_MS,
  });
  const runs = runsQuery.data?.runs ?? [];
  const total = runsQuery.data?.total ?? 0;

  /** This page with some URL values changed; undefined removes one. */
  const pageWith = (changes: Record<string, string | undefined>): To => {
    const next = new URLSearchParams(location.search);
    for (const [key, value] of Object.entries(changes)) {
      if (value === undefined) {
        next.delete(key);
      } else {
        next.set(key, value);
      }
    }
    return { pathname: location.pathname, search: next.toString() };
  };
  const selectTab = (id: RunsTab) =>
    navigate(pageWith({ status: id === 'all' ? undefined : id, offset: undefined }));

  return (
    <div className="flex min-h-0 flex-1 flex-col xl:flex-row">
      <div ref={listRef} className="flex min-w-0 flex-1 flex-col">
        <PageHeader
          bordered={false}
          description={`Preview. Runs refresh every ${ENGINE_RUNS_POLL_MS / 1000}s.`}
          title="Engine runs"
        />
        <Tabs
          className="border-b border-line px-3.5"
          idPrefix="journal-runs"
          label="Run status"
          tabs={RUN_TABS.map((item) => ({
            ...item,
            // Each request counts one status only, so the other tabs show no count.
            count:
              item.id === tab.id && !runsQuery.isPlaceholderData ? runsQuery.data?.total : undefined,
          }))}
          value={tab.id}
          onChange={selectTab}
        />
        {runsQuery.error ? (
          <LoadErrorState
            className="px-5 py-3"
            retrying={runsQuery.isFetching}
            onRetry={() => void runsQuery.refetch()}
          >
            Could not load the runs: {queryErrorMessage(runsQuery.error)}
          </LoadErrorState>
        ) : null}

        <TabPanel className="flex min-h-0 flex-1 flex-col" id={tab.id} idPrefix="journal-runs">
          {runsQuery.isPending ? (
            <p className="px-5 py-10 text-center text-[13px] text-fg-3">Loading engine runs...</p>
          ) : !runsQuery.data ? null : total === 0 ? (
            status ? (
              <EmptyRunsState
                state="filter-no-matches"
                icon={FilterX}
                title="No runs match this filter"
                body={`No run of this project has the status "${tab.label}".`}
              >
                <Btn kind="secondary" size="sm" onClick={() => selectTab('all')}>
                  Clear filter
                </Btn>
              </EmptyRunsState>
            ) : (
              <EmptyRunsState
                state="empty-project"
                icon={Workflow}
                title="No engine runs in this project"
                body="A run appears here when an agent or a program makes its calls through Continua. Workflows written in Go are not on this page: they need a server that stores its data in Postgres (DATABASE_URL)."
              >
                <a
                  className="inline-flex items-center gap-1 text-xs font-medium text-accent hover:underline"
                  href={RUNS_GUIDE_URL}
                  rel="noreferrer"
                  target="_blank"
                >
                  Read about engine runs
                  <ArrowUpRight aria-hidden="true" className="h-3 w-3" />
                </a>
              </EmptyRunsState>
            )
          ) : (
            <>
              <JournalRunsTable
                nowMs={runsQuery.dataUpdatedAt}
                runs={runs}
                selectTo={(runId) => pageWith({ run: runId })}
                selectedLinkRef={selectedLinkRef}
                selectedRunId={selectedRunId}
                onSelect={(runId) => navigate(pageWith({ run: runId }))}
              />
              <div className="px-5 py-2">
                <PaginationControls
                  currentItemCount={runs.length}
                  offset={offset}
                  pageSize={limit}
                  total={total}
                  onOffsetChange={(next) => navigate(pageWith({ offset: String(next) }))}
                  onPageSizeChange={(next) =>
                    navigate(pageWith({ limit: String(next), offset: undefined }))
                  }
                  onRepairOffset={(next) =>
                    navigate(pageWith({ offset: String(next) }), { replace: true })
                  }
                />
              </div>
            </>
          )}
        </TabPanel>
      </div>

      {selectedRunId ? (
        <JournalRunPanel
          key={selectedRunId}
          listReady={!runsQuery.isPending}
          projectId={projectId}
          returnTo={`${location.pathname}${location.search}`}
          runId={selectedRunId}
          runTo={(runId) => pageWith({ run: runId })}
          onClose={() => {
            // The Close button goes away with the panel, so the focus returns to the row, or
            // to the tab when the list does not show the run.
            const target =
              selectedLinkRef.current ??
              listRef.current?.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]');
            target?.focus();
            navigate(pageWith({ run: undefined }));
          }}
        />
      ) : null}
    </div>
  );
}
