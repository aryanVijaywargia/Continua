import {
  lazy,
  Suspense,
  useEffect,
  useMemo,
  useRef,
  useState,
  type RefObject,
} from 'react';
import { useLocation, useParams } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  fetchSpans,
  fetchTrace,
  isRecordNotFoundError,
  type Span,
  type Trace,
} from '../api/client';
import { SegmentedToggle } from '../components/trace/SegmentedToggle';
import { useStepDurations } from '../components/trace/useStepDurations';
import { ReasoningTab } from '../components/ReasoningTab';
import { Btn } from '../components/DebuggerKit';
import { ErrorBoundary } from '../components/ui/ErrorBoundary';
import { LoadErrorState, NotFoundState } from '../components/ui/PageState';
import { TabPanel } from '../components/ui/Tabs';
import { useAIEnabled } from '../hooks/useAIEnabled';
import { useDocumentTitle } from '../hooks/useDocumentTitle';
import { useMediaQuery } from '../hooks/useMediaQuery';
import { useTraceDetailSectionParams } from '../hooks/useTraceDetailSearchParams';
import { getTraceTiming, traceLabel } from '../utils/format';
import { buildTraceLineageChain, getReturnToDestination } from '../utils/traceLineage';
import { buildProjectPath, getProjectIdFromSearchParams } from '../utils/projectSearchParams';
import {
  RUNNING_SPANS_REFRESH_INTERVAL_MS,
  useTraceTimeline,
} from './useTraceTimeline';
import { useEnginePendingWork } from './useEnginePendingWork';
import { InDoubtNotice } from './journalRuns/InDoubtNotice';
import { isStepUnsettled } from './journalRuns/journalRunsView';
import { useJournalRun } from './journalRuns/useJournalRun';
import {
  DefinitionVersionMismatchBanner,
  TraceDetailEmptyState,
  TraceDetailTabs,
  TRACE_SECTION_TABS_ID,
  TraceSectionSurface,
} from './traceDetail/TraceDetailChrome';
import { TraceDetailHeader } from './traceDetail/TraceDetailHeader';
import { TraceDetailWorkspaceProvider } from './traceDetail/TraceDetailWorkspaceProvider';
import { TraceContextDrawer, TraceContextSheet } from './traceDetail/TraceContextPanels';
import { TraceEngineSection } from './traceDetail/TraceEngineSection';
import { TraceExecutionView } from './traceDetail/TraceExecutionView';
import { TraceFailureBanner } from './traceDetail/TraceFailureBanner';
import { TraceLineageCard } from './traceDetail/TraceLineagePanels';
import { TraceLogsSection } from './traceDetail/TraceLogsSection';
import { TraceMetricsSection } from './traceDetail/TraceMetricsSection';
import { TraceReplaySection } from './traceDetail/TraceReplaySection';
import { TraceTimelineSection } from './traceDetail/TraceTimelineSection';
import { MobileStepList } from './traceDetail/MobileStepList';
import { TraceInspector } from './traceDetail/TraceInspector';
import { TraceStatePanels } from './traceDetail/TraceStatePanels';
import { TimelineNotLoaded } from './traceDetail/TimelineNotLoaded';
import {
  fetchDirectChildTraces,
  fetchTraceLineageAncestors,
} from './traceDetail/lineageQueries';
import { queryErrorMessage } from './traceDetail/queryError';
import {
  useTraceDetailWorkspace,
  type PendingWorkState,
  type TimelineLoadState,
} from './traceDetail/traceDetailWorkspaceContext';

// Only a server with the AI features needs the panel and its Markdown parser.
const TraceCopilotPanel = lazy(async () => ({
  default: (await import('./traceDetail/TraceCopilotPanel')).TraceCopilotPanel,
}));

const EMPTY_SPANS: Span[] = [];
const EMPTY_TRACES: Trace[] = [];
const DESKTOP_MEDIA_QUERY = '(min-width: 1024px)';
const MEDIUM_MEDIA_QUERY = '(min-width: 768px)';
// Below this width the open copilot leaves no room for the inspector beside the step list, or
// covers it, so the inspector goes under the list.
const COPILOT_STACK_MEDIA_QUERY = '(max-width: 1535.98px)';

function isReplayPreviewEnabled(): boolean {
  return import.meta.env.VITE_CONTINUA_REPLAY_PREVIEW === '1';
}

export function TraceDetailPage() {
  const { id } = useParams<{ id: string }>();

  if (!id) {
    return <TraceDetailEmptyState>Trace ID is required.</TraceDetailEmptyState>;
  }

  return (
    <TraceDetailContent
      key={id}
      traceId={id}
    />
  );
}

interface TraceDetailContentProps {
  traceId: string;
}

/**
 * Data-fetching orchestration: queries, the polling timeline, and the
 * workspace provider. Layout and section switching live in
 * {@link TraceDetailBody} beneath the provider.
 */
function TraceDetailContent({ traceId }: TraceDetailContentProps) {
  const location = useLocation();
  const currentProjectId = getProjectIdFromSearchParams(
    new URLSearchParams(location.search)
  );
  const projectQueryKey = currentProjectId ?? null;
  const traceQuery = useQuery({
    queryKey: ['trace', traceId, projectQueryKey],
    queryFn: () => fetchTrace(traceId, currentProjectId),
  });
  const timeline = useTraceTimeline(traceId, currentProjectId);
  const liveTraceStatus = timeline.traceStatus ?? traceQuery.data?.status ?? null;
  const spansQuery = useQuery({
    queryKey: ['spans', traceId, projectQueryKey],
    queryFn: () => fetchSpans(traceId, currentProjectId),
    // The timeline poll refreshes the list when it sees new events.
    refetchInterval:
      liveTraceStatus === 'RUNNING' ? RUNNING_SPANS_REFRESH_INTERVAL_MS : false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  const trace = traceQuery.data ?? null;
  useDocumentTitle(trace ? `${traceLabel(trace.name)} · Trace` : 'Trace');

  // A finished trace does not poll, but a late result can still end a step of its run.
  // The run polls for that, and a change there loads the trace again.
  const queryClient = useQueryClient();
  const unsettledSteps = useJournalRun(trace?.run_id)
    .data?.steps.filter(isStepUnsettled)
    .map((step) => step.seq)
    .join();
  const seenUnsettledSteps = useRef(unsettledSteps);
  const { isLive: isTimelineLive, refetch: refetchTimeline } = timeline;
  useEffect(() => {
    const seen = seenUnsettledSteps.current;
    seenUnsettledSteps.current = unsettledSteps;
    if (seen === undefined || seen === unsettledSteps) {
      return;
    }
    void queryClient.invalidateQueries({ queryKey: ['trace', traceId, projectQueryKey] });
    void queryClient.invalidateQueries({ queryKey: ['spans', traceId, projectQueryKey] });
    if (!isTimelineLive) {
      void refetchTimeline();
    }
  }, [isTimelineLive, projectQueryKey, queryClient, refetchTimeline, traceId, unsettledSteps]);

  const lineageAncestorsQuery = useQuery({
    queryKey: [
      'trace-lineage-ancestors',
      traceId,
      projectQueryKey,
      trace?.engine?.run_id ?? null,
      trace?.engine?.parent_run_id ?? null,
    ],
    queryFn: () => fetchTraceLineageAncestors(trace!, currentProjectId),
    enabled: Boolean(trace?.engine?.parent_run_id),
  });
  const childTracesQuery = useQuery({
    queryKey: [
      'trace-lineage-children',
      traceId,
      projectQueryKey,
      trace?.engine?.run_id ?? null,
    ],
    queryFn: () => fetchDirectChildTraces(trace!.engine!.run_id, currentProjectId),
    enabled: Boolean(trace?.engine?.run_id),
  });
  const pendingWorkQuery = useEnginePendingWork(
    trace?.engine?.run_id,
    trace?.engine?.status
  );
  const lineageAncestors = lineageAncestorsQuery.data ?? EMPTY_TRACES;
  const lineageChain = useMemo(
    () => buildTraceLineageChain(trace, lineageAncestors),
    [lineageAncestors, trace]
  );
  const childTraces = childTracesQuery.data ?? EMPTY_TRACES;
  const spans = spansQuery.data?.spans ?? EMPTY_SPANS;
  const timelineStatus = trace ? timeline.traceStatus ?? trace.status : timeline.traceStatus;
  const returnTo = getReturnToDestination(location.state);

  const pendingWork = useMemo<PendingWorkState>(
    () => ({
      data: pendingWorkQuery.data,
      isLoading: pendingWorkQuery.isLoading,
      isError: pendingWorkQuery.isError,
      errorMessage: queryErrorMessage(pendingWorkQuery.error),
    }),
    [
      pendingWorkQuery.data,
      pendingWorkQuery.error,
      pendingWorkQuery.isError,
      pendingWorkQuery.isLoading,
    ]
  );

  const timelineLoad = useMemo<TimelineLoadState>(
    () => ({
      hasSnapshot: timeline.hasSnapshot,
      error: timeline.error,
      retry: () => void refetchTimeline(),
      load: async () => {
        // With no timeline loaded, a refetch joins the load in progress.
        const result = await refetchTimeline();
        return result.data
          ? { events: result.data.events }
          : { error: queryErrorMessage(result.error) };
      },
    }),
    [refetchTimeline, timeline.error, timeline.hasSnapshot]
  );

  if (traceQuery.isLoading || spansQuery.isLoading) {
    return <TraceDetailEmptyState>Loading trace...</TraceDetailEmptyState>;
  }

  const retryLoad = () => {
    void traceQuery.refetch();
    void spansQuery.refetch();
    void timeline.refetch();
  };

  // A refetch that fails after the page loaded keeps the loaded page.
  if (!trace && traceQuery.error) {
    if (isRecordNotFoundError(traceQuery.error)) {
      return (
        <NotFoundState
          title="Trace not found"
          description="This trace does not exist in this project, or it was removed."
          linkLabel="Go to Traces"
          linkTo={buildProjectPath('/traces', currentProjectId)}
        />
      );
    }
    return (
      <LoadErrorState retrying={traceQuery.isFetching} onRetry={retryLoad}>
        Error loading trace: {queryErrorMessage(traceQuery.error)}
      </LoadErrorState>
    );
  }

  if (!spansQuery.data && spansQuery.error) {
    return (
      <LoadErrorState retrying={spansQuery.isFetching} onRetry={retryLoad}>
        Error loading spans: {queryErrorMessage(spansQuery.error)}
      </LoadErrorState>
    );
  }

  if (!trace) {
    return <TraceDetailEmptyState>Trace not found.</TraceDetailEmptyState>;
  }

  return (
    <TraceDetailWorkspaceProvider
      traceId={traceId}
      trace={trace}
      spans={spans}
      events={timeline.events}
      timelineStatus={timelineStatus}
      timelineLoad={timelineLoad}
      isSpanDataReady={spansQuery.isSuccess}
      pendingWork={pendingWork}
      projectId={currentProjectId}
      returnTo={returnTo}
      nowMs={spansQuery.dataUpdatedAt || Date.now()}
    >
      <TraceDetailBody
        childTraces={childTraces}
        childTracesLoading={childTracesQuery.isLoading}
        hasChildTracesError={childTracesQuery.isError}
        lineageChain={lineageChain}
        lineageLoading={lineageAncestorsQuery.isLoading}
      />
    </TraceDetailWorkspaceProvider>
  );
}

const EVENTS_VIEW_OPTIONS = [
  ['timeline', 'Timeline view'],
  ['logs', 'Logs and errors'],
] as const;

/**
 * Layout and section switching for a loaded trace. The active section and the
 * events view live in the URL (`tab=events`, `events_view=logs`). Owns only
 * page-local UI state (narrow step view, trace-context overlay); everything
 * else comes from the workspace context.
 */
function TraceDetailBody({
  childTraces,
  childTracesLoading,
  hasChildTracesError,
  lineageChain,
  lineageLoading,
}: {
  childTraces: Trace[];
  childTracesLoading: boolean;
  hasChildTracesError: boolean;
  lineageChain: Trace[];
  lineageLoading: boolean;
}) {
  const {
    events,
    projectId,
    reasoningEntries,
    requestReveal,
    returnTo,
    selectSpan,
    selectedSpanId,
    spans,
    timelineLoad,
    timelineStatus,
    trace,
    traceEndMs,
  } = useTraceDetailWorkspace();
  const isDesktop = useMediaQuery(DESKTOP_MEDIA_QUERY);
  const isMediumUp = useMediaQuery(MEDIUM_MEDIA_QUERY);
  const isNarrow = !isMediumUp;
  const copilotStacks = useMediaQuery(COPILOT_STACK_MEDIA_QUERY);
  const {
    section,
    eventsView,
    copilotOpen: copilotRequested,
    setCopilotOpen,
    setSection: setActiveSection,
    setEventsView,
    showSpanInExecution,
  } = useTraceDetailSectionParams();
  const location = useLocation();
  // A link to one step of a run asks for the step itself, not the step list.
  const [isNarrowStepOpen, setIsNarrowStepOpen] = useState(
    Boolean((location.state as { openStep?: boolean } | null)?.openStep)
  );
  const runQuery = useJournalRun(trace.run_id);
  const [isTraceContextOpen, setIsTraceContextOpen] = useState(false);
  const aiEnabled = useAIEnabled();
  const copilotOpen = aiEnabled && copilotRequested;
  const copilotKeys = useCopilotKeys(aiEnabled, copilotOpen, setCopilotOpen);
  const copilotDrafts = useRef(new Map<string, string>());
  const stepHeadingRef = useRef<HTMLHeadingElement>(null);
  const replayPreviewEnabled = isReplayPreviewEnabled();
  // A step left open in a finished trace ends with the trace, not at the clock (#669).
  const durations = useStepDurations(spans, traceEndMs, getTraceTiming(trace).running);
  // A tab this trace does not have shows Execution; the URL stays as it is.
  const activeSection =
    (section === 'engine' && !trace.engine) || (section === 'replay' && !replayPreviewEnabled)
      ? 'execution'
      : section;

  // Shows the step from any tab: Execution and the step in one URL write, and
  // on a narrow layout the step itself, not the step list.
  // A jump is a command: it scrolls to the step also when it is already
  // selected (#657).
  const jumpToSpan = (spanId: string) => {
    showSpanInExecution(spanId, { closeCopilot: isNarrow });
    requestReveal(spanId);
    setIsNarrowStepOpen(true);
  };

  const openStepFromCopilot = (spanId: string) => {
    if (isNarrow) {
      copilotKeys.returnFocusTo.current = stepHeadingRef;
    }
    jumpToSpan(spanId);
  };

  const executionTable = <TraceExecutionView durations={durations} />;

  const executionContent = isNarrow ? (
    isNarrowStepOpen && selectedSpanId ? (
      <TraceInspector
        durations={durations}
        headingRef={stepHeadingRef}
        onBack={() => setIsNarrowStepOpen(false)}
      />
    ) : (
      <MobileStepList
        durations={durations}
        onOpenStep={(spanId) => {
          selectSpan(spanId);
          setIsNarrowStepOpen(true);
        }}
      />
    )
  ) : isDesktop && !(copilotOpen && copilotStacks) ? (
    <div className="grid min-h-0 flex-1 grid-cols-[minmax(0,1fr)_minmax(22rem,25rem)]">
      <div className="min-h-0 min-w-0">{executionTable}</div>
      <div className="min-h-0 border-l border-line">
        <TraceInspector durations={durations} />
      </div>
    </div>
  ) : (
    <div className="grid min-h-0 flex-1 grid-rows-[minmax(18rem,1fr)_minmax(20rem,1fr)]">
      <div className="min-h-0 min-w-0">{executionTable}</div>
      <div className="min-h-0 border-t border-line">
        <TraceInspector durations={durations} />
      </div>
    </div>
  );

  const eventsViewToggle = (
    <div className="border-b border-line px-4 py-2 md:px-5">
      <SegmentedToggle
        label="Events view"
        options={EVENTS_VIEW_OPTIONS}
        value={eventsView}
        onChange={setEventsView}
      />
    </div>
  );

  const sectionContent =
    activeSection === 'events' ? (
      <div className="flex min-h-0 flex-1 flex-col">
        {eventsViewToggle}
        {eventsView === 'timeline' ? (
          <TraceSectionSurface
            flush
            title="Timeline"
            description="Chronological trace events. Select a step name to open the step."
          >
            <TraceTimelineSection onOpenStep={jumpToSpan} />
          </TraceSectionSurface>
        ) : (
          <TraceSectionSurface
            flush
            title="Logs"
            description="Explicit logs, errors, exceptions, decisions, effects, and waits recorded by the trace."
          >
            <TraceLogsSection onOpenStep={jumpToSpan} />
          </TraceSectionSurface>
        )}
      </div>
    ) : activeSection === 'metrics' ? (
      <TraceSectionSurface
        title="Metrics"
        description="Trace state, lineage, reasoning, and aggregate latency, token, cost, and state-change signals."
      >
        <div className="grid gap-4">
          <TraceStatePanels onSelectSpan={jumpToSpan} />
          <TraceLineageCard
            childTraces={childTraces}
            childTracesLoading={childTracesLoading}
            hasChildTracesError={hasChildTracesError}
            lineageChain={lineageChain}
            lineageLoading={lineageLoading}
            projectId={projectId}
            returnTo={returnTo}
            showLineageSummary
            showEmptyChildren={Boolean(trace.engine?.parent_run_id)}
            trace={trace}
          />
          <TraceMetricsSection durations={durations} />
          <ReasoningTab
            entries={reasoningEntries}
            notLoaded={timelineLoad.hasSnapshot ? null : <TimelineNotLoaded className="p-4" />}
            onSelectSpan={jumpToSpan}
          />
        </div>
      </TraceSectionSurface>
    ) : activeSection === 'engine' ? (
      <TraceSectionSurface
        flush
        title="Engine state"
        description="Current engine projection, wait state, and queued work for this trace."
      >
        <TraceEngineSection />
      </TraceSectionSurface>
    ) : activeSection === 'replay' && replayPreviewEnabled ? (
      <TraceSectionSurface
        flush
        title="Replay"
        description="Replay readiness and export actions for this trace."
      >
        <TraceReplaySection />
      </TraceSectionSurface>
    ) : (
      executionContent
    );

  // From md up the shell has no top bar, so the page takes the viewport height:
  // the header and tabs stay put while the step list, the inspector, and the
  // other sections scroll in their own panes. 100dvh follows a touch browser's
  // collapsing address bar; 100vh is the fallback. Below 40rem the page
  // scrolls, so the step list keeps about 10 rows. Narrow layouts scroll the page.
  return (
    <div
      className={`relative flex ${
        isMediumUp ? 'h-screen min-h-[40rem] supports-[height:100dvh]:h-dvh' : 'min-h-0 flex-1'
      }`}
    >
      <div
        className={`min-h-0 min-w-0 flex-1 flex-col ${copilotOpen && isNarrow ? 'hidden' : 'flex'}`}
      >
        <TraceDetailHeader
          copilot={
            aiEnabled
              ? {
                  buttonRef: copilotKeys.buttonRef,
                  isOpen: copilotOpen,
                  onToggle: () => setCopilotOpen(!copilotOpen),
                }
              : undefined
          }
          isDesktop={isDesktop}
          isNarrow={isNarrow}
          isTraceContextOpen={isTraceContextOpen}
          lineageChain={lineageChain}
          lineageLoading={lineageLoading}
          onShowReplay={() => setActiveSection('replay')}
          onToggleTraceContext={() => setIsTraceContextOpen((open) => !open)}
          replayPreviewEnabled={replayPreviewEnabled}
        />

        {timelineStatus === 'FAILED' ? <TraceFailureBanner onJumpToSpan={jumpToSpan} /> : null}
        {runQuery.data ? (
          <InDoubtNotice
            className="border-b px-5"
            steps={runQuery.data.steps}
            onOpenStep={jumpToSpan}
          />
        ) : runQuery.errorUpdateCount > 0 ? (
          // Not isError: a new try clears it, and this line would come and go. The button is
          // not disabled during a try, because that takes its focus away.
          <LoadErrorState className="px-5 py-2.5" onRetry={() => void runQuery.refetch()}>
            Could not load the run of this trace. A step in doubt is not marked.
          </LoadErrorState>
        ) : null}

        <TraceDetailTabs
          activeSection={activeSection}
          eventCount={timelineLoad.hasSnapshot ? events.length : undefined}
          hasEngine={Boolean(trace.engine)}
          isNarrow={isNarrow}
          onChange={setActiveSection}
          replayPreviewEnabled={replayPreviewEnabled}
        />

        {trace.engine?.failure?.error_code === 'definition_version_mismatch' ? (
          <DefinitionVersionMismatchBanner />
        ) : null}
        <TabPanel
          className="flex min-h-0 flex-1 flex-col"
          id={activeSection}
          idPrefix={TRACE_SECTION_TABS_ID}
        >
          {sectionContent}
        </TabPanel>
      </div>

      {copilotOpen ? (
        <ErrorBoundary
          key={trace.id}
          fallback={<CopilotLoadError onClose={() => setCopilotOpen(false)} />}
        >
          <Suspense fallback={null}>
            <TraceCopilotPanel
              initialDraft={copilotDrafts.current.get(trace.id)}
              onClose={() => setCopilotOpen(false)}
              onDraftChange={(draft) => copilotDrafts.current.set(trace.id, draft)}
              onOpenStep={openStepFromCopilot}
            />
          </Suspense>
        </ErrorBoundary>
      ) : null}

      {isMediumUp && isTraceContextOpen ? (
        <TraceContextDrawer
          childTraces={childTraces}
          childTracesLoading={childTracesLoading}
          hasLineageError={hasChildTracesError}
          onClose={() => setIsTraceContextOpen(false)}
        />
      ) : null}

      {!isMediumUp && isTraceContextOpen ? (
        <TraceContextSheet
          childTraces={childTraces}
          childTracesLoading={childTracesLoading}
          hasLineageError={hasChildTracesError}
          onClose={() => setIsTraceContextOpen(false)}
        />
      ) : null}
    </div>
  );
}

/**
 * Cmd+I (Ctrl+I) opens and closes the copilot. When it closes, the focus goes to
 * returnFocusTo, which is the button unless the close names another element.
 */
function useCopilotKeys(enabled: boolean, isOpen: boolean, setOpen: (open: boolean) => void) {
  const buttonRef = useRef<HTMLButtonElement>(null);
  const returnFocusTo = useRef<RefObject<HTMLElement>>(buttonRef);
  const wasOpen = useRef(isOpen);

  useEffect(() => {
    if (wasOpen.current && !isOpen) {
      returnFocusTo.current.current?.focus({ preventScroll: true });
      returnFocusTo.current = buttonRef;
    }
    wasOpen.current = isOpen;
  }, [isOpen]);

  useEffect(() => {
    if (!enabled) {
      return;
    }
    const onKeyDown = (event: KeyboardEvent) => {
      const pressed =
        (event.metaKey || event.ctrlKey) &&
        !event.shiftKey &&
        !event.altKey &&
        event.key.toLowerCase() === 'i';
      // A dialog, such as the command palette, has the keyboard while it is open.
      if (pressed && !document.querySelector('[aria-modal="true"]')) {
        event.preventDefault();
        setOpen(!isOpen);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [enabled, isOpen, setOpen]);

  return { buttonRef, returnFocusTo };
}

/** Takes the place of the panel when its code did not load, such as after an upgrade of the server. */
function CopilotLoadError({ onClose }: { onClose: () => void }) {
  return (
    <aside
      aria-label="Copilot"
      className="flex w-full flex-col items-start gap-3 p-4 text-xs text-err md:w-[25rem] md:shrink-0 md:border-l md:border-line-strong"
    >
      <p role="alert" className="m-0">
        The copilot stopped because of an error. Load the page again.
      </p>
      <Btn kind="secondary" size="sm" type="button" onClick={onClose}>
        Close
      </Btn>
    </aside>
  );
}
