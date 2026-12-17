import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { lazy, useCallback, useEffect, useMemo, useRef } from 'react';
import { Link, useLocation, useParams } from 'react-router-dom';
import { Download } from 'lucide-react';
import { CopilotButton, CopilotDock } from '../components/ai/CopilotDock';
import { useCopilotKeys } from '../components/ai/useCopilotKeys';
import { HonestyNote, TruncatedNotice } from '../components/DataState';
import { Btn } from '../components/DebuggerKit';
import { DateTime } from '../components/ui/DateTime';
import { PageHeader, PageHeaderStats } from '../components/ui/PageHeader';
import { LoadErrorState, NotFoundState } from '../components/ui/PageState';
import { StatusPill } from '../components/ui/StatusPill';
import { TabPanel, Tabs, type TabItem } from '../components/ui/Tabs';
import { SessionName } from '../components/ui/TraceName';
import {
  ApiError,
  fetchSession,
  fetchSessionNarrative,
  fetchTrace,
  fetchTraces,
  isRecordNotFoundError,
  type SessionNarrativeSummary,
  type SessionNarrativeTrace,
} from '../api/client';
import { useAIEnabled } from '../hooks/useAIEnabled';
import { useDocumentTitle } from '../hooks/useDocumentTitle';
import { DEFAULT_PAGE_SIZE, getLastValidOffset } from '../utils/pagination';
import { buildProjectPath } from '../utils/projectSearchParams';
import { buildCanonicalQueryString, type TraceStatusFilter } from '../utils/tracesSearchParams';
import {
  formatCost,
  formatDerivedDuration,
  formatTokens,
  recordedName,
  sessionLabel,
  traceLabel,
} from '../utils/format';
import {
  buildCompareSearchParams,
  isTerminalTraceStatus,
  toCompareSelectedTrace,
} from './sessionCompareUtils';
import { downloadJsonFile } from '../utils/downloadJson';
import { SessionCompareBar } from './session/SessionCompareBar';
import { SessionSummaryPanel } from './session/SessionSummaryPanel';
import { SessionThread, type SessionTurn } from './session/SessionThread';
import { SessionTracesTable } from './session/SessionTracesTable';
import { isUsageUnverified } from './session/sessionDisplay';
import { getSessionTimeRange, sumAgentTimeMs } from './session/sessionTurns';
import {
  serializeSessionDetailSearchParams,
  useSessionDetailSearchParams,
  type SessionDetailView,
} from './session/useSessionDetailSearchParams';

// Only a server with the AI features needs the panel and its Markdown parser.
const CopilotPanel = lazy(async () => ({
  default: (await import('../components/ai/CopilotPanel')).CopilotPanel,
}));

const VIEW_TABS_ID = 'session-view';
const VIEW_TABS: ReadonlyArray<TabItem<SessionDetailView>> = [
  { id: 'thread', label: 'Thread' },
  { id: 'timeline', label: 'Timeline' },
];

function getSessionsReturnToDestination(state: unknown): string {
  if (
    typeof state !== 'object' ||
    state === null ||
    !('returnTo' in state) ||
    typeof state.returnTo !== 'string'
  ) {
    return '/sessions';
  }

  const { returnTo } = state;
  return returnTo === '/sessions' || returnTo.startsWith('/sessions?')
    ? returnTo
    : '/sessions';
}

function queryErrorMessage(error: unknown): string {
  return error instanceof Error ? error.message : 'Unknown error';
}

type HeaderCompareTarget =
  | { kind: 'link'; baselineId: string; candidateId: string; title: string }
  | { kind: 'disabled'; reason: string };

/**
 * The Compare action. It opens the selected pair when one is ready,
 * otherwise the two most recent finished traces. It states why it is off.
 */
function resolveHeaderCompareTarget({
  canOpenSelectedPair,
  narrativeLoaded,
  narrativeTraces,
  selectedBaselineId,
  selectedCandidateId,
  totalTraceCount,
}: {
  canOpenSelectedPair: boolean;
  narrativeLoaded: boolean;
  narrativeTraces: SessionNarrativeTrace[];
  selectedBaselineId?: string;
  selectedCandidateId?: string;
  totalTraceCount: number;
}): HeaderCompareTarget {
  if (canOpenSelectedPair && selectedBaselineId && selectedCandidateId) {
    return {
      kind: 'link',
      baselineId: selectedBaselineId,
      candidateId: selectedCandidateId,
      title: 'Compare the selected baseline and candidate traces',
    };
  }
  if (!narrativeLoaded) {
    return { kind: 'disabled', reason: 'Loading session traces' };
  }
  if (totalTraceCount < 2) {
    return {
      kind: 'disabled',
      reason:
        totalTraceCount === 1
          ? 'Needs two traces — this session has one'
          : 'Needs two traces — this session has none',
    };
  }
  const finished = narrativeTraces.filter((trace) => isTerminalTraceStatus(trace.status));
  if (finished.length < 2) {
    return { kind: 'disabled', reason: 'Needs two finished traces' };
  }
  const baseline = finished[finished.length - 2];
  const candidate = finished[finished.length - 1];
  return {
    kind: 'link',
    baselineId: baseline.id,
    candidateId: candidate.id,
    title:
      'Compare the two most recent finished traces: ' +
      `${traceLabel(baseline.name)} → ${traceLabel(candidate.name)}`,
  };
}

const LAST_TURN_PILLS: Record<SessionNarrativeTrace['status'], string> = {
  COMPLETED: 'Last turn OK',
  FAILED: 'Last turn failed',
  RUNNING: 'Last turn running',
};

/** The questions that the copilot offers for a session with these turns. */
function copilotStarters(summary: SessionNarrativeSummary | undefined): string[] {
  return [
    ...(summary?.failed_trace_count ? ['Why did turns of this session fail?'] : []),
    'What happened in this session?',
    'Which turn took the longest, and why?',
  ];
}

const STATUS_FILTERS: ReadonlyArray<{
  id: TraceStatusFilter | undefined;
  label: string;
  count: (summary: SessionNarrativeSummary) => number;
}> = [
  { id: undefined, label: 'All', count: (summary) => summary.total_trace_count },
  { id: 'completed', label: 'OK', count: (summary) => summary.completed_trace_count },
  { id: 'failed', label: 'Failed', count: (summary) => summary.failed_trace_count },
  { id: 'running', label: 'Running', count: (summary) => summary.running_trace_count },
];

export function SessionDetailPage() {
  const { id } = useParams<{ id: string }>();

  if (!id) {
    return (
      <div className="flex min-h-full items-center justify-center">
        <div className="text-err">Session ID is required</div>
      </div>
    );
  }

  return <SessionDetailContent sessionId={id} />;
}

function SessionDetailContent({ sessionId }: { sessionId: string }) {
  const location = useLocation();
  const {
    filters,
    view,
    compare,
    copilotOpen: copilotRequested,
    setFilters,
    setView,
    setCopilotOpen,
    assignCompareRole,
    setComparePair,
    clearCompareRole,
    clearCompare,
    swapCompare,
  } = useSessionDetailSearchParams();
  const returnTo = getSessionsReturnToDestination(location.state);
  const currentSessionDetailSearch = serializeSessionDetailSearchParams(
    filters,
    view,
    compare,
    copilotRequested
  ).toString();
  const currentSessionDetailUrl = `${location.pathname}${currentSessionDetailSearch ? `?${currentSessionDetailSearch}` : ''}`;
  const projectQueryKey = filters.project_id ?? null;

  const sessionQuery = useQuery({
    queryKey: ['session', sessionId, projectQueryKey],
    queryFn: () => fetchSession(sessionId, filters.project_id),
  });
  useDocumentTitle(
    sessionQuery.data
      ? `${sessionLabel(sessionQuery.data.name, sessionQuery.data.external_id)} · Session`
      : 'Session'
  );
  const copilotEnabled = useAIEnabled() && sessionQuery.data !== undefined;
  const copilotOpen = copilotEnabled && copilotRequested;
  const copilotKeys = useCopilotKeys(copilotEnabled, copilotOpen, setCopilotOpen);
  const copilotDrafts = useRef(new Map<string, string>());
  const openRecord = useMemo(() => ({ id: sessionId }), [sessionId]);
  const narrativeQuery = useQuery({
    queryKey: ['session-narrative', sessionId, projectQueryKey],
    queryFn: () => fetchSessionNarrative(sessionId, filters.project_id),
    refetchInterval: (query) =>
      (query.state.data?.summary.running_trace_count ?? 0) > 0 ? 30_000 : false,
  });
  const narrativeTruncated = narrativeQuery.data?.summary.truncated ?? false;

  const traceQueryParams = {
    project_id: filters.project_id,
    session_id: sessionId,
    limit: filters.limit,
    offset: filters.offset,
    sort_by: filters.sort_by,
    sort_dir: filters.sort_dir,
    status: filters.status,
  };
  const tracesQuery = useQuery({
    queryKey: ['session-traces', sessionId, buildCanonicalQueryString(traceQueryParams)],
    queryFn: () => fetchTraces(traceQueryParams),
    placeholderData: keepPreviousData,
  });
  const traces = tracesQuery.data?.traces ?? [];
  const total = tracesQuery.data?.total ?? 0;

  // The narrative holds only the oldest traces of a long session; the newest
  // trace gives the true last activity and last-turn status. The polled
  // narrative counts move when a trace starts or ends, which refetches it.
  const latestTraceParams = {
    project_id: filters.project_id,
    session_id: sessionId,
    sort_by: 'started_at' as const,
    sort_dir: 'desc' as const,
    limit: 1,
  };
  const latestTraceQuery = useQuery({
    queryKey: [
      'session-traces',
      sessionId,
      buildCanonicalQueryString(latestTraceParams),
      narrativeQuery.data?.summary.total_trace_count,
      narrativeQuery.data?.summary.running_trace_count,
    ],
    queryFn: () => fetchTraces(latestTraceParams),
    enabled: narrativeTruncated,
    placeholderData: keepPreviousData,
  });
  const latestTrace = narrativeTruncated ? latestTraceQuery.data?.traces[0] : undefined;

  const selectedBaselineListed =
    narrativeQuery.data?.traces.find((trace) => trace.id === compare.baseline_trace_id) ??
    traces.find((trace) => trace.id === compare.baseline_trace_id);
  const selectedCandidateListed =
    narrativeQuery.data?.traces.find((trace) => trace.id === compare.candidate_trace_id) ??
    traces.find((trace) => trace.id === compare.candidate_trace_id);

  const baselineLookupQuery = useQuery({
    queryKey: ['trace', compare.baseline_trace_id, projectQueryKey],
    queryFn: () => fetchTrace(compare.baseline_trace_id!, filters.project_id),
    enabled: Boolean(compare.baseline_trace_id && !selectedBaselineListed),
  });
  const candidateLookupQuery = useQuery({
    queryKey: ['trace', compare.candidate_trace_id, projectQueryKey],
    queryFn: () => fetchTrace(compare.candidate_trace_id!, filters.project_id),
    enabled: Boolean(compare.candidate_trace_id && !selectedCandidateListed),
  });

  useEffect(() => {
    if (!compare.baseline_trace_id || selectedBaselineListed) {
      return;
    }

    if (baselineLookupQuery.data && baselineLookupQuery.data.session_id !== sessionId) {
      clearCompareRole('baseline', 'replace');
      return;
    }

    if (
      baselineLookupQuery.error instanceof ApiError &&
      baselineLookupQuery.error.status === 404
    ) {
      clearCompareRole('baseline', 'replace');
    }
  }, [
    baselineLookupQuery.data,
    baselineLookupQuery.error,
    clearCompareRole,
    compare.baseline_trace_id,
    selectedBaselineListed,
    sessionId,
  ]);

  useEffect(() => {
    if (!compare.candidate_trace_id || selectedCandidateListed) {
      return;
    }

    if (candidateLookupQuery.data && candidateLookupQuery.data.session_id !== sessionId) {
      clearCompareRole('candidate', 'replace');
      return;
    }

    if (
      candidateLookupQuery.error instanceof ApiError &&
      candidateLookupQuery.error.status === 404
    ) {
      clearCompareRole('candidate', 'replace');
    }
  }, [
    candidateLookupQuery.data,
    candidateLookupQuery.error,
    clearCompareRole,
    compare.candidate_trace_id,
    selectedCandidateListed,
    sessionId,
  ]);

  const selectedBaselineTrace =
    selectedBaselineListed ??
    (baselineLookupQuery.data?.session_id === sessionId ? baselineLookupQuery.data : undefined);
  const selectedCandidateTrace =
    selectedCandidateListed ??
    (candidateLookupQuery.data?.session_id === sessionId ? candidateLookupQuery.data : undefined);
  const selectedBaseline = selectedBaselineTrace
    ? toCompareSelectedTrace(selectedBaselineTrace)
    : undefined;
  const selectedCandidate = selectedCandidateTrace
    ? toCompareSelectedTrace(selectedCandidateTrace)
    : undefined;

  const isBaselineLookupPending =
    Boolean(compare.baseline_trace_id && !selectedBaselineListed) && baselineLookupQuery.isPending;
  const isCandidateLookupPending =
    Boolean(compare.candidate_trace_id && !selectedCandidateListed) &&
    candidateLookupQuery.isPending;
  const compareSelectionVisible = Boolean(compare.baseline_trace_id || compare.candidate_trace_id);
  const canOpenComparison =
    selectedBaseline !== undefined &&
    selectedCandidate !== undefined &&
    !isBaselineLookupPending &&
    !isCandidateLookupPending &&
    isTerminalTraceStatus(selectedBaseline.status) &&
    isTerminalTraceStatus(selectedCandidate.status);

  const handleExportSession = useCallback(() => {
    downloadJsonFile(`continua-session-${sessionId}.json`, {
      exported_at: new Date().toISOString(),
      source: currentSessionDetailUrl,
      session: sessionQuery.data ?? null,
      narrative: narrativeQuery.data ?? null,
      traces: tracesQuery.data?.traces ?? [],
      trace_page: {
        total: tracesQuery.data?.total ?? 0,
        limit: filters.limit,
        offset: filters.offset,
        sort_by: filters.sort_by,
        sort_dir: filters.sort_dir,
        status: filters.status,
      },
      compare,
    });
  }, [
    compare,
    currentSessionDetailUrl,
    filters.limit,
    filters.offset,
    filters.sort_by,
    filters.sort_dir,
    filters.status,
    narrativeQuery.data,
    sessionId,
    sessionQuery.data,
    tracesQuery.data,
  ]);

  useEffect(() => {
    if (traces.length !== 0 || total === 0 || filters.offset === 0) {
      return;
    }

    const lastValidOffset = getLastValidOffset(total, filters.limit ?? DEFAULT_PAGE_SIZE);
    if (lastValidOffset !== filters.offset) {
      setFilters({ offset: lastValidOffset }, 'replace');
    }
  }, [filters.limit, filters.offset, setFilters, total, traces.length]);

  if (sessionQuery.isLoading) {
    return (
      <div className="flex min-h-full items-center justify-center">
        <div className="text-fg-3">Loading session...</div>
      </div>
    );
  }

  // A refetch that fails after the page loaded keeps the loaded page.
  if (!sessionQuery.data && sessionQuery.error) {
    if (isRecordNotFoundError(sessionQuery.error)) {
      return (
        <NotFoundState
          title="Session not found"
          description="This session does not exist in this project, or it was removed."
          linkLabel="Go to Sessions"
          linkTo={buildProjectPath('/sessions', filters.project_id)}
        />
      );
    }
    return (
      <LoadErrorState
        retrying={sessionQuery.isFetching}
        onRetry={() => {
          void sessionQuery.refetch();
          void narrativeQuery.refetch();
          void tracesQuery.refetch();
        }}
      >
        Error loading session: {queryErrorMessage(sessionQuery.error)}
      </LoadErrorState>
    );
  }

  if (!sessionQuery.data) {
    return (
      <div className="flex min-h-full items-center justify-center">
        <div className="text-fg-3">Session not found</div>
      </div>
    );
  }

  const session = sessionQuery.data;
  const narrative = narrativeQuery.data;
  const summary = narrative?.summary;
  const narrativeTraces = [...(narrative?.traces ?? [])].sort(
    (a, b) => new Date(a.started_at).getTime() - new Date(b.started_at).getTime()
  );
  const turns: SessionTurn[] = narrativeTraces.map((trace, index) => ({ turn: index + 1, trace }));
  const statusFilter = filters.status?.toUpperCase();
  const visibleTurns = statusFilter
    ? turns.filter((turn) => turn.trace.status === statusFilter)
    : turns;
  const totalTraceCount = summary?.total_trace_count ?? session.trace_count ?? total;
  const range = getSessionTimeRange(narrativeTraces, latestTrace);
  const lastTurnStatus = (latestTrace ?? narrativeTraces.at(-1))?.status;
  const agentTimeMs = sumAgentTimeMs(narrativeTraces);
  const usageUnverified = isUsageUnverified([
    summary?.total_tokens_in,
    summary?.total_tokens_out,
    summary?.total_cost_usd,
  ]);
  const usageTitle = 'Token and cost fields read 0 or are missing, so no usage is shown.';
  const headerCompare = resolveHeaderCompareTarget({
    canOpenSelectedPair: canOpenComparison,
    narrativeLoaded: Boolean(narrative),
    narrativeTraces,
    selectedBaselineId: selectedBaseline?.id,
    selectedCandidateId: selectedCandidate?.id,
    totalTraceCount,
  });
  const headerCompareSearch =
    headerCompare.kind === 'link'
      ? buildCompareSearchParams(
          filters.project_id,
          headerCompare.baselineId,
          headerCompare.candidateId
        ).toString()
      : '';
  const externalId = recordedName(session.external_id);

  // On a narrow page the copilot takes the place of the session, as on a trace.
  return (
    <div className="relative flex min-h-0 flex-1">
      <div className={`flex min-w-0 flex-1 flex-col ${copilotOpen ? 'max-md:hidden' : ''}`}>
        <PageHeader
          breadcrumbs={[
            { label: 'Sessions', to: returnTo },
            { label: <SessionName externalId={session.external_id} />, mono: Boolean(externalId) },
          ]}
          actions={
            <>
              {copilotEnabled ? (
                <CopilotButton
                  buttonRef={copilotKeys.buttonRef}
                  isOpen={copilotOpen}
                  subject="session"
                  onToggle={() => setCopilotOpen(!copilotOpen)}
                />
              ) : null}
              <Btn kind="secondary" leadingIcon={Download} size="sm" onClick={handleExportSession}>
                Export
              </Btn>
            </>
          }
          status={
            lastTurnStatus ? (
              <StatusPill boxed label={LAST_TURN_PILLS[lastTurnStatus]} status={lastTurnStatus} />
            ) : null
          }
          title={
            recordedName(session.name) || !externalId ? (
              <SessionName name={session.name} externalId={session.external_id} />
            ) : (
              <span className="font-mono text-lg font-medium">{externalId}</span>
            )
          }
          description={
            <span className="flex flex-wrap items-center gap-x-1.5 text-[13px]">
              {session.user_id ? (
                <>
                  <span>
                    User <span className="font-mono">{session.user_id}</span>
                  </span>
                  <span aria-hidden="true">·</span>
                </>
              ) : null}
              {range ? (
                <span>
                  <DateTime value={range.startedAt} /> to <DateTime value={range.lastActivityAt} />
                </span>
              ) : (
                <span>{narrative ? 'No turns yet' : 'Loading turns…'}</span>
              )}
            </span>
          }
        >
          <PageHeaderStats
            items={[
              {
                label: 'Turns',
                value: (
                  <>
                    {totalTraceCount}
                    {summary && summary.failed_trace_count > 0 ? (
                      <span className="text-err"> · {summary.failed_trace_count} failed</span>
                    ) : null}
                    {summary && summary.running_trace_count > 0 ? (
                      <span className="text-accent"> · {summary.running_trace_count} running</span>
                    ) : null}
                  </>
                ),
              },
              {
                label: 'Elapsed',
                value: formatDerivedDuration(
                  range ? Date.parse(range.lastActivityAt) - Date.parse(range.startedAt) : null
                ),
              },
              {
                label: 'Agent time',
                value: (
                  <span
                    title={
                      summary?.truncated
                        ? `Summed over the first ${summary.returned_trace_count} of ${summary.total_trace_count} turns.`
                        : 'Summed run time of the finished turns.'
                    }
                  >
                    {formatDerivedDuration(agentTimeMs)}
                    {summary?.truncated ? (
                      <span className="text-fg-3"> · first {summary.returned_trace_count}</span>
                    ) : null}
                  </span>
                ),
              },
              {
                label: 'Tokens',
                value: usageUnverified ? (
                  <span title={usageTitle}>—</span>
                ) : (
                  formatTokens((summary?.total_tokens_in ?? 0) + (summary?.total_tokens_out ?? 0))
                ),
              },
              {
                label: 'Cost',
                value: usageUnverified ? (
                  <span title={usageTitle}>—</span>
                ) : (
                  formatCost(summary?.total_cost_usd)
                ),
              },
            ]}
          />
        </PageHeader>

        <div className="flex flex-wrap items-end justify-between gap-x-4 border-b border-line px-3.5">
          <div className="flex flex-wrap items-end gap-x-0.5">
            <Tabs
              idPrefix={VIEW_TABS_ID}
              label="Session views"
              tabs={VIEW_TABS}
              value={view}
              onChange={setView}
            />
            {headerCompare.kind === 'link' ? (
              <Link
                to={`/sessions/${sessionId}/compare${headerCompareSearch ? `?${headerCompareSearch}` : ''}`}
                state={{ returnTo: currentSessionDetailUrl }}
                title={headerCompare.title}
                className="border-b-2 border-transparent px-2 pb-2 pt-2.5 text-[13px] text-fg-2 hover:text-fg"
              >
                Compare
              </Link>
            ) : (
              <span className="flex items-baseline gap-2">
                <button
                  type="button"
                  disabled
                  title={headerCompare.reason}
                  className="cursor-not-allowed border-b-2 border-transparent px-2 pb-2 pt-2.5 text-[13px] text-fg-3"
                >
                  Compare
                </button>
                <span className="text-[11px] text-fg-3">{headerCompare.reason}</span>
              </span>
            )}
          </div>
          {summary ? (
            <div
              role="group"
              aria-label="Filter turns by status"
              className="my-1.5 flex overflow-hidden rounded-[3px] border border-line-strong text-xs"
            >
              {STATUS_FILTERS.filter(
                (option) =>
                  option.id !== 'running' ||
                  summary.running_trace_count > 0 ||
                  filters.status === 'running'
              ).map((option) => {
                const active = filters.status === option.id;
                return (
                  <button
                    key={option.label}
                    type="button"
                    aria-pressed={active}
                    onClick={() => setFilters({ status: option.id })}
                    className={`border-l border-line-strong px-2.5 py-1 first:border-l-0 ${
                      active ? 'bg-sel font-semibold text-fg' : 'text-fg-2 hover:bg-hover'
                    }`}
                  >
                    {option.label}{' '}
                    <span className="ml-0.5 font-mono text-[11px] font-normal text-fg-3">
                      {option.count(summary)}
                    </span>
                  </button>
                );
              })}
            </div>
          ) : null}
        </div>

        {compareSelectionVisible ? (
          <SessionCompareBar
            baseline={selectedBaseline}
            candidate={selectedCandidate}
            canOpenComparison={canOpenComparison}
            clearCompare={clearCompare}
            currentSessionDetailUrl={currentSessionDetailUrl}
            isBaselineLookupPending={isBaselineLookupPending}
            isCandidateLookupPending={isCandidateLookupPending}
            projectId={filters.project_id}
            sessionId={sessionId}
            swapCompare={swapCompare}
          />
        ) : null}

        <div className={`flex flex-1 flex-col ${copilotOpen ? '2xl:flex-row' : 'lg:flex-row'}`}>
          <TabPanel
            id={view}
            idPrefix={VIEW_TABS_ID}
            className={`min-w-0 flex-1 ${view === 'thread' ? 'px-5 pb-7 pt-4' : 'pt-0'}`}
          >
            {narrativeQuery.error ? (
              <div
                className={`mb-3 rounded-[3px] border border-err-line bg-err-bg px-3 py-2 text-sm text-err ${
                  view === 'thread' ? '' : 'mx-5 mt-4'
                }`}
              >
                Error loading narrative: {queryErrorMessage(narrativeQuery.error)}
              </div>
            ) : null}

            {view === 'thread' ? (
              <section aria-label="Conversation thread">
                {summary?.truncated ? (
                  <p className="mb-3">
                    <TruncatedNotice>
                      Showing the first {summary.returned_trace_count} of {summary.total_trace_count}{' '}
                      turns. The Timeline lists every trace.
                    </TruncatedNotice>
                  </p>
                ) : null}
                {narrativeQuery.isPending && !narrative ? (
                  <div className="app-empty-state">Loading session thread...</div>
                ) : visibleTurns.length === 0 ? (
                  <div className="app-empty-state">
                    {turns.length === 0 ? 'No turns in this session yet.' : 'No turns match this filter.'}
                  </div>
                ) : (
                  <SessionThread
                    allTurns={turns}
                    assignCompareRole={assignCompareRole}
                    compare={compare}
                    projectId={filters.project_id}
                    returnTo={currentSessionDetailUrl}
                    setComparePair={setComparePair}
                    turns={visibleTurns}
                  />
                )}
                {narrative ? <LineageNote summary={narrative.summary} /> : null}
              </section>
            ) : (
              <SessionTracesTable
                assignCompareRole={assignCompareRole}
                compare={compare}
                error={tracesQuery.error}
                filters={filters}
                isPending={tracesQuery.isPending && !tracesQuery.data}
                returnTo={currentSessionDetailUrl}
                setFilters={setFilters}
                total={total}
                traces={traces}
              />
            )}
          </TabPanel>

          <SessionSummaryPanel
            range={range}
            session={session}
            stacked={copilotOpen}
            totalTraceCount={totalTraceCount}
            traces={narrativeTraces}
          />
        </div>
      </div>

      {copilotOpen ? (
        <CopilotDock key={sessionId} onClose={() => setCopilotOpen(false)}>
          <CopilotPanel
            initialDraft={copilotDrafts.current.get(sessionId)}
            openRecord={openRecord}
            projectId={filters.project_id}
            scope={{ kind: 'session', id: sessionId }}
            starters={copilotStarters(summary)}
            onClose={() => setCopilotOpen(false)}
            onDraftChange={(draft) => copilotDrafts.current.set(sessionId, draft)}
          />
        </CopilotDock>
      ) : null}
    </div>
  );
}

function LineageNote({ summary }: { summary: SessionNarrativeSummary }) {
  if (summary.total_trace_count <= 1) {
    return null;
  }

  return (
    <HonestyNote className="mt-6" kind={summary.inferred_link_count > 0 ? 'derived' : 'recorded'}>
      {summary.explicit_link_count} explicit {summary.explicit_link_count === 1 ? 'link' : 'links'}{' '}
      recorded · {summary.inferred_link_count} inferred from timing ·{' '}
      {summary.unlinked_trace_count} unlinked
    </HonestyNote>
  );
}
