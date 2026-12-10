import { keepPreviousData, useQueries, useQuery } from '@tanstack/react-query';
import { useMemo, useState, type ReactNode } from 'react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { ArrowUpRight, FilterX, Plus, RefreshCw, Workflow, type LucideIcon } from 'lucide-react';
import {
  ApiError,
  fetchEngineHealth,
  fetchEngineRunTotal,
  fetchTraces,
  isAuthError,
  type Trace,
} from '../api/client';
import { AuthErrorBanner } from '../components/AuthErrorBanner';
import { ReadOnlyBadge } from '../components/DataState';
import { Btn } from '../components/DebuggerKit';
import { PaginationControls } from '../components/PaginationControls';
import { EngineStatusPill } from '../components/ui/EngineStatusPill';
import { PageHeader } from '../components/ui/PageHeader';
import { TabPanel, Tabs } from '../components/ui/Tabs';
import { describeEngineStatus } from '../components/ui/engineStatus';
import { useRuntimeAuth } from '../auth/runtime';
import { DEFAULT_PAGE_SIZE } from '../utils/pagination';
import { buildProjectPath, getProjectIdFromSearchParams } from '../utils/projectSearchParams';
import {
  ENGINE_RUN_STATUS_FILTER_VALUES,
  formatEngineRunStatusLabel,
  type EngineRunStatusFilter,
} from '../utils/tracesSearchParams';
import { EngineRunPanel } from './engineRuns/EngineRunPanel';
import { EngineRunsTable } from './engineRuns/EngineRunsTable';
import { StartEngineRunDialog } from './engineRuns/StartEngineRunDialog';
import {
  ENGINE_RUNS_POLL_MS,
  engineRunsTabs,
  plural,
  type EngineRunsTab,
} from './engineRuns/engineRunsView';
import { queryErrorMessage } from './traceDetail/queryError';

const EMPTY_TRACES: Trace[] = [];
const ENGINE_GUIDE_URL = 'https://www.continua.in/docs/concepts/engine-foundation';
const STATUS_PARAM = 'engine_run_status';
const SELECTED_TRACE_PARAM = 'trace';
const COUNT_TONE_CLASS: Partial<Record<EngineRunStatusFilter, string>> = {
  waiting: 'text-warn',
  quarantined: 'text-warn',
  failed: 'text-err',
};

function parseStatusFilter(value: string | null): EngineRunStatusFilter | undefined {
  return ENGINE_RUN_STATUS_FILTER_VALUES.find((status) => status === value);
}

/**
 * Names why a status filter returned nothing. The unfiltered total comes
 * from the All tab count, so the page only claims the project has runs when
 * it does.
 */
function describeFilterNoMatches(status: string, unfilteredTotal: number | undefined): string {
  if (unfilteredTotal === undefined) {
    return `No engine runs are ${status} right now.`;
  }
  if (unfilteredTotal === 0) {
    return `This project has no engine runs yet, so none are ${status}.`;
  }
  return `This project has engine runs, but none are ${status} right now.`;
}

function EmptyRunsState({
  body,
  children,
  icon: Icon,
  state,
  title,
}: {
  body: string;
  children?: ReactNode;
  icon: LucideIcon;
  state: 'empty-project' | 'filter-no-matches';
  title: string;
}) {
  return (
    <section
      data-state={state}
      className="flex flex-col items-center gap-2.5 px-6 py-14 text-center"
    >
      <span className="inline-flex h-[38px] w-[38px] items-center justify-center rounded-full bg-code text-fg-2">
        <Icon aria-hidden="true" className="h-[19px] w-[19px]" strokeWidth={1.5} />
      </span>
      <h2 className="font-condensed text-base font-semibold text-fg">{title}</h2>
      <p className="max-w-[430px] text-[13px] leading-[1.6] text-fg-2">{body}</p>
      {children ? (
        <div className="mt-0.5 flex flex-wrap items-center justify-center gap-3">{children}</div>
      ) : null}
    </section>
  );
}

function StartRunButton({ onClick }: { onClick: () => void }) {
  return (
    <button
      type="button"
      className="inline-flex items-center gap-1.5 rounded-[3px] bg-fg px-3 py-1.5 text-[13px] font-medium text-ground hover:opacity-90"
      onClick={onClick}
    >
      <Plus aria-hidden="true" className="h-4 w-4" strokeWidth={1.5} />
      Start run
    </button>
  );
}

/** "● Engine healthy  2 workers · lag 0", linking to Engine health. The shell polls the same query. */
function EngineHealthLink({ projectId }: { projectId?: string }) {
  const healthQuery = useQuery({
    queryKey: ['engine-health', projectId ?? null],
    queryFn: fetchEngineHealth,
  });
  const status = describeEngineStatus(healthQuery.data, healthQuery.error);
  const activeWorkers = healthQuery.data?.workers.filter((worker) => worker.status === 'active');
  const detail = [
    activeWorkers ? plural(activeWorkers.length, 'worker', 'workers') : undefined,
    status.detail,
  ]
    .filter(Boolean)
    .join(' · ');

  return (
    <Link
      to={buildProjectPath('/tools/engine-health', projectId)}
      className="inline-flex max-w-full items-center rounded-[3px] border border-line-strong py-[5px] pl-1 pr-2.5 text-xs text-fg hover:bg-hover"
    >
      <EngineStatusPill status={{ ...status, detail: detail || undefined }} />
    </Link>
  );
}

export function EngineRunsPage() {
  const location = useLocation();
  const navigate = useNavigate();
  const isPublicDemo = useRuntimeAuth().public_demo_enabled === true;
  const searchParams = new URLSearchParams(location.search);
  const projectId = getProjectIdFromSearchParams(searchParams);
  const engineRunStatus = parseStatusFilter(searchParams.get(STATUS_PARAM));
  const selectedTraceId = searchParams.get(SELECTED_TRACE_PARAM) ?? undefined;
  const [offset, setOffset] = useState(0);
  const [pageSize, setPageSize] = useState<number>(DEFAULT_PAGE_SIZE);
  const [dialogOpen, setDialogOpen] = useState(false);
  const refetchInterval: number | false = isPublicDemo ? false : ENGINE_RUNS_POLL_MS;

  const runsQuery = useQuery({
    queryKey: ['engine-runs', projectId ?? null, engineRunStatus ?? null, offset, pageSize],
    queryFn: () =>
      fetchTraces({
        engine_only: true,
        limit: pageSize,
        offset,
        ...(engineRunStatus ? { engine_run_status: engineRunStatus } : {}),
      }),
    placeholderData: keepPreviousData,
    refetchInterval,
  });
  const countQueries = useQueries({
    queries: [undefined, ...ENGINE_RUN_STATUS_FILTER_VALUES].map((status) => ({
      queryKey: ['engine-runs', projectId ?? null, 'count', status ?? 'all'],
      queryFn: () => fetchEngineRunTotal(status),
      refetchInterval,
    })),
  });
  const allCount = countQueries[0].data;
  const statusCounts: Partial<Record<EngineRunStatusFilter, number>> = Object.fromEntries(
    ENGINE_RUN_STATUS_FILTER_VALUES.map((status, index) => [status, countQueries[index + 1].data])
  );
  const traces = runsQuery.data?.traces ?? EMPTY_TRACES;
  const total = runsQuery.data?.total ?? 0;
  const returnTo = `${location.pathname}${location.search}`;
  const definitionVersions = useMemo(() => {
    const versions = new Map<string, Set<string>>();
    for (const trace of traces) {
      const name = trace.engine?.definition_name;
      const version = trace.engine?.definition_version;
      if (!name || !version) {
        continue;
      }
      const set = versions.get(name) ?? new Set<string>();
      set.add(version);
      versions.set(name, set);
    }
    return versions;
  }, [traces]);

  const searchWith = (edit: (params: URLSearchParams) => void): string => {
    const next = new URLSearchParams(location.search);
    edit(next);
    return next.toString();
  };
  const selectTo = (traceId: string) => ({
    pathname: location.pathname,
    search: searchWith((params) => params.set(SELECTED_TRACE_PARAM, traceId)),
  });
  const setStatusFilter = (value: EngineRunStatusFilter | undefined) => {
    setOffset(0);
    navigate({
      pathname: location.pathname,
      search: searchWith((params) => {
        if (value) {
          params.set(STATUS_PARAM, value);
        } else {
          params.delete(STATUS_PARAM);
        }
        params.delete('offset');
      }),
    });
  };
  const statusLabel = engineRunStatus ? formatEngineRunStatusLabel(engineRunStatus) : null;
  const tabs = engineRunsTabs(statusCounts, engineRunStatus).map((id) => {
    const count = id === 'all' ? allCount : statusCounts[id];
    return {
      id,
      label: id === 'all' ? 'All' : formatEngineRunStatusLabel(id),
      count,
      countClassName: id !== 'all' && (count ?? 0) > 0 ? COUNT_TONE_CLASS[id] : undefined,
    };
  });
  const selectedTab: EngineRunsTab = engineRunStatus ?? 'all';

  return (
    <div className="flex min-h-0 flex-1 flex-col xl:flex-row">
      <div className="flex min-w-0 flex-1 flex-col">
        <PageHeader
          bordered={false}
          actions={
            isPublicDemo ? (
              <ReadOnlyBadge />
            ) : (
              <>
                <EngineHealthLink projectId={projectId} />
                <StartRunButton onClick={() => setDialogOpen(true)} />
              </>
            )
          }
          description={
            isPublicDemo
              ? 'Preview. Read-only captured runs.'
              : `Preview. Runs refresh every ${ENGINE_RUNS_POLL_MS / 1000}s.`
          }
          title="Engine runs"
        />

        <Tabs
          className="border-b border-line px-3.5"
          idPrefix="engine-runs"
          label="Run status"
          tabs={tabs}
          value={selectedTab}
          onChange={(id) => setStatusFilter(id === 'all' ? undefined : id)}
        />

        {runsQuery.error ? (
          isAuthError(runsQuery.error) ? (
            <AuthErrorBanner message={queryErrorMessage(runsQuery.error)} />
          ) : (
            <div
              role="alert"
              className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-err-line bg-err-bg px-5 py-2.5 text-[13px] text-err"
            >
              <span className="font-medium">Could not load engine runs</span>
              <span className="font-mono text-[11px]">
                GET /api/traces ·{' '}
                {runsQuery.error instanceof ApiError ? runsQuery.error.status : 'no response'} ·{' '}
                {queryErrorMessage(runsQuery.error)}
              </span>
              <Btn
                className="ml-auto"
                kind="secondary"
                leadingIcon={RefreshCw}
                size="sm"
                onClick={() => void runsQuery.refetch()}
              >
                Retry
              </Btn>
            </div>
          )
        ) : null}

        <TabPanel className="flex min-h-0 flex-1 flex-col" id={selectedTab} idPrefix="engine-runs">
          {runsQuery.isPending && !runsQuery.data ? (
            <p className="px-5 py-10 text-center text-[13px] text-fg-3">Loading engine runs...</p>
          ) : runsQuery.error && !runsQuery.data ? (
            <p className="px-5 py-10 text-center text-[13px] text-fg-3">
              Retry the request to continue.
            </p>
          ) : traces.length === 0 ? (
            engineRunStatus && statusLabel ? (
              <EmptyRunsState
                state="filter-no-matches"
                icon={FilterX}
                title="No runs match this filter"
                body={describeFilterNoMatches(statusLabel.toLowerCase(), allCount)}
              >
                <Btn kind="secondary" size="sm" onClick={() => setStatusFilter(undefined)}>
                  Clear filter
                </Btn>
              </EmptyRunsState>
            ) : (
              <EmptyRunsState
                state="empty-project"
                icon={Workflow}
                title="No engine runs in this project"
                body={
                  isPublicDemo
                    ? 'No captured engine runs are available in this demo.'
                    : 'Nothing has been recorded yet. Durable workflows are authored in Go and appear here once a worker executes them. No filter is applied.'
                }
              >
                <a
                  className="inline-flex items-center gap-1 text-xs font-medium text-accent hover:underline"
                  href={ENGINE_GUIDE_URL}
                  rel="noreferrer"
                  target="_blank"
                >
                  Read the engine guide
                  <ArrowUpRight aria-hidden="true" className="h-3 w-3" />
                </a>
                {!isPublicDemo ? <StartRunButton onClick={() => setDialogOpen(true)} /> : null}
              </EmptyRunsState>
            )
          ) : (
            <>
              <EngineRunsTable
                selectedTraceId={selectedTraceId}
                selectTo={selectTo}
                traces={traces}
                onSelect={(traceId) => navigate(selectTo(traceId))}
              />
              <div className="px-5 py-2">
                <PaginationControls
                  currentItemCount={traces.length}
                  offset={offset}
                  pageSize={pageSize}
                  total={total}
                  onOffsetChange={setOffset}
                  onPageSizeChange={(nextPageSize) => {
                    setPageSize(nextPageSize);
                    setOffset(0);
                  }}
                />
              </div>
            </>
          )}
        </TabPanel>
      </div>

      {selectedTraceId ? (
        <EngineRunPanel
          projectId={projectId}
          readOnly={isPublicDemo}
          returnTo={returnTo}
          row={traces.find((trace) => trace.id === selectedTraceId)}
          traceId={selectedTraceId}
          onClose={() =>
            navigate({
              pathname: location.pathname,
              search: searchWith((params) => params.delete(SELECTED_TRACE_PARAM)),
            })
          }
        />
      ) : null}

      {dialogOpen && !isPublicDemo ? (
        <StartEngineRunDialog
          definitionVersions={definitionVersions}
          projectId={projectId}
          onClose={() => setDialogOpen(false)}
          onSuccess={(traceId) => {
            setDialogOpen(false);
            navigate(buildProjectPath(`/traces/${traceId}`, projectId), {
              state: { returnTo },
            });
          }}
        />
      ) : null}
    </div>
  );
}
