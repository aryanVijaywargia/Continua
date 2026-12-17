import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { useLocation } from 'react-router-dom';
import type {
  Span,
  TimelineEvent,
  TimelineTraceStatus,
  TraceDetail,
} from '../../api/client';
import type { MobileWorkspaceTabId } from '../../components/WorkspaceShell';
import { useFailedSpanAutoSelect } from '../../hooks/useFailedSpanAutoSelect';
import { useSpanExpansion } from '../../hooks/useSpanExpansion';
import { useTraceDetailSearchParams } from '../../hooks/useTraceDetailSearchParams';
import { downloadJsonFile } from '../../utils/downloadJson';
import {
  buildBreadcrumbPath,
  buildFailureAnalysis,
  buildSpanIndex,
} from '../../utils/failureAnalysis';
import { getTraceTiming } from '../../utils/format';
import {
  buildReasoningEntries,
  buildTraceCostSeries,
} from '../../utils/reasoning';
import type { RetrySafetyAssessment } from '../../utils/retrySafety';
import {
  buildSpanTree,
  collectExpandableSpanIds,
  getAncestorIds,
} from '../../utils/spanTree';
import { serializeSpanParam } from '../../utils/traceDetailSearchParams';
import { computeOpenWaits } from '../../utils/waitStallAnalysis';
import { deriveWaterfallWindow } from '../../utils/waterfallTime';
import { useRetrySafetyAnalysis } from '../useRetrySafetyAnalysis';
import { useWaitStallAnalysis } from '../useWaitStallAnalysis';
import {
  TraceDetailWorkspaceContext,
  type PendingWorkState,
  type TimelineLoadState,
  type TraceDetailWorkspaceValue,
} from './traceDetailWorkspaceContext';

const EMPTY_RETRY_SAFETY_ASSESSMENTS = new Map<string, RetrySafetyAssessment>();

interface TraceDetailWorkspaceProviderProps {
  traceId: string;
  trace: TraceDetail;
  spans: Span[];
  events: TimelineEvent[];
  timelineStatus: TimelineTraceStatus | null;
  timelineLoad: TimelineLoadState;
  /** True once the spans query has succeeded for this trace. */
  isSpanDataReady: boolean;
  pendingWork: PendingWorkState;
  projectId: string | undefined;
  returnTo: string;
  /** The time of the last successful span fetch (see the context field). */
  nowMs: number;
  children: ReactNode;
}

/**
 * Owns the trace-detail workspace: derived analyses, URL-derived span
 * selection, and the expansion open set. The page fetches data and hands it
 * in; sections consume {@link TraceDetailWorkspaceContext} instead of prop
 * threading.
 */
export function TraceDetailWorkspaceProvider({
  traceId,
  trace,
  spans,
  events,
  timelineStatus,
  timelineLoad,
  isSpanDataReady,
  pendingWork,
  projectId,
  returnTo,
  nowMs,
  children,
}: TraceDetailWorkspaceProviderProps) {
  const location = useLocation();
  const { spanParam, setSpanParam } = useTraceDetailSearchParams();
  const [activeMobileTab, setActiveMobileTab] =
    useState<MobileWorkspaceTabId>('summary');

  const { running } = getTraceTiming(trace);
  // Without a time range no step has a start, so the fallback measures nothing.
  const traceEndMs = useMemo(
    () =>
      running
        ? nowMs
        : (deriveWaterfallWindow({
            traceStartedAt: trace.started_at,
            traceEndedAt: trace.ended_at,
            spans,
            events,
          })?.endMs ?? nowMs),
    [events, nowMs, running, spans, trace.ended_at, trace.started_at]
  );
  const spanIndex = useMemo(() => buildSpanIndex(spans), [spans]);
  const failureAnalysis = useMemo(
    () => buildFailureAnalysis(spans, events, spanIndex),
    [events, spanIndex, spans]
  );
  const spanTree = useMemo(() => buildSpanTree(spans), [spans]);
  const expandableSpanIds = useMemo(
    () => collectExpandableSpanIds(spanTree),
    [spanTree]
  );
  const reasoningEntries = useMemo(
    () => buildReasoningEntries(events, spans),
    [events, spans]
  );
  const traceCostSeries = useMemo(
    () => buildTraceCostSeries(spans, timelineStatus),
    [spans, timelineStatus]
  );
  const openWaits = useMemo(() => computeOpenWaits(events), [events]);

  const {
    expandedSpanIds,
    toggleExpandedSpan,
    revealAncestors,
    expandAll,
    collapseAll,
    setExact,
  } = useSpanExpansion(expandableSpanIds);

  // Selection derives from the URL — the single source of truth (see CONTEXT.md)
  // — but only when the param resolves to a real span. An unresolved param is
  // not a selection: it must not drive copy/export/replay or block auto-select.
  const selectedSpanId =
    spanParam !== null && spanIndex.has(spanParam) ? spanParam : null;
  const selectedSpan = selectedSpanId
    ? spanIndex.get(selectedSpanId) ?? null
    : null;

  // Clear a stale/invalid ?span= once span data has loaded, so the URL never
  // advertises a span that does not exist in this trace.
  useEffect(() => {
    if (!isSpanDataReady) {
      return;
    }
    if (spanParam !== null && !spanIndex.has(spanParam)) {
      setSpanParam(null);
    }
  }, [isSpanDataReady, spanParam, spanIndex, setSpanParam]);

  // Reveal is pure derivation from the selected span; no re-center counter.
  const revealPath = useMemo(() => {
    if (!selectedSpanId) {
      return new Set<string>();
    }
    return new Set([
      ...getAncestorIds(selectedSpanId, spanIndex),
      selectedSpanId,
    ]);
  }, [selectedSpanId, spanIndex]);

  // Expanding the selected span's ancestors is a side effect of *selection
  // change* — not of every span-data refresh. Polling rebuilds spanIndex by
  // identity each tick; without this guard the effect would re-fire and reopen
  // ancestors the operator manually collapsed. Track the last span we revealed
  // for and only act when it actually changes.
  const lastRevealedSpanId = useRef<string | null>(null);
  useEffect(() => {
    if (!selectedSpanId) {
      lastRevealedSpanId.current = null;
      return;
    }
    if (lastRevealedSpanId.current === selectedSpanId) {
      return;
    }
    lastRevealedSpanId.current = selectedSpanId;
    revealAncestors(getAncestorIds(selectedSpanId, spanIndex));
  }, [revealAncestors, selectedSpanId, spanIndex]);

  const selectSpan = useCallback(
    (spanId: string) => {
      setSpanParam(spanId);
    },
    [setSpanParam]
  );

  // A jump also opens the step's collapsed ancestors: the effect above does
  // that only when the selection changes, and the step may already be selected.
  const [revealRequest, setRevealRequest] = useState(0);
  const requestReveal = useCallback(
    (spanId: string) => {
      revealAncestors(getAncestorIds(spanId, spanIndex));
      setRevealRequest((count) => count + 1);
    },
    [revealAncestors, spanIndex]
  );

  const clearSelection = useCallback(() => {
    setSpanParam(null);
  }, [setSpanParam]);

  const selectSpanAndShowDetails = useCallback(
    (spanId: string) => {
      setSpanParam(spanId);
      setActiveMobileTab('summary');
    },
    [setSpanParam]
  );

  useFailedSpanAutoSelect({
    traceId,
    isReady: isSpanDataReady,
    traceStatus: timelineStatus,
    spanParam,
    selectedSpanId,
    primaryFailedSpanId:
      failureAnalysis.summary.primaryFailedSpan?.span_id ?? null,
    setSpanParam,
  });

  const selectedBreadcrumbPath = useMemo(
    () => buildBreadcrumbPath(selectedSpan, spanIndex),
    [selectedSpan, spanIndex]
  );

  const waitStallAssessment = useWaitStallAnalysis({
    traceStatus: timelineStatus,
    traceStartedAt: trace.started_at,
    spans,
    events,
    engineWait: trace.engine?.status === 'WAITING' ? trace.engine.wait_state : null,
    hasTimelineSnapshot: timelineLoad.hasSnapshot,
    nowMs,
  });
  const retrySafetyAnalysisRaw = useRetrySafetyAnalysis(spans, events);
  // Retry safety reads the effect events: with none loaded, it has no verdict.
  const showRetrySafety = timelineStatus === 'FAILED' && timelineLoad.hasSnapshot;
  const retrySafetyAnalysis = showRetrySafety ? retrySafetyAnalysisRaw : null;
  const visibleRetrySafetyAssessments = showRetrySafety
    ? retrySafetyAnalysisRaw.spanAssessments
    : EMPTY_RETRY_SAFETY_ASSESSMENTS;

  const buildCopyTraceUrl = useCallback(() => {
    const searchParams = serializeSpanParam(
      new URLSearchParams(location.search),
      selectedSpanId
    );
    const nextSearch = searchParams.toString();

    return new URL(
      `${location.pathname}${nextSearch ? `?${nextSearch}` : ''}`,
      window.location.origin
    ).toString();
  }, [location.pathname, location.search, selectedSpanId]);

  const exportTrace = useCallback(async () => {
    let timeline = events;
    // Until the timeline loads, `events` is empty: never export that as "no events".
    if (!timelineLoad.hasSnapshot) {
      const loaded = await timelineLoad.load();
      if ('error' in loaded) {
        return loaded.error;
      }
      timeline = loaded.events;
    }
    downloadJsonFile(`continua-trace-${traceId}.json`, {
      exported_at: new Date().toISOString(),
      trace,
      spans,
      timeline,
      selected_span_id: selectedSpanId,
    });
    return null;
  }, [events, selectedSpanId, spans, timelineLoad, trace, traceId]);

  const value = useMemo<TraceDetailWorkspaceValue>(
    () => ({
      traceId,
      trace,
      spans,
      events,
      timelineStatus,
      timelineLoad,
      pendingWork,
      projectId,
      returnTo,
      nowMs,
      traceEndMs,
      spanIndex,
      spanTree,
      expandableSpanIds,
      failureAnalysis,
      reasoningEntries,
      traceCostSeries,
      openWaits,
      waitStallAssessment,
      retrySafetyAnalysis,
      visibleRetrySafetyAssessments,
      selectedSpanId,
      selectedSpan,
      selectedBreadcrumbPath,
      revealPath,
      expandedSpanIds,
      toggleExpandedSpan,
      expandAll,
      collapseAll,
      setExact,
      revealRequest,
      selectSpan,
      requestReveal,
      clearSelection,
      selectSpanAndShowDetails,
      buildCopyTraceUrl,
      exportTrace,
      activeMobileTab,
      setActiveMobileTab,
    }),
    [
      traceId,
      trace,
      spans,
      events,
      timelineStatus,
      timelineLoad,
      pendingWork,
      projectId,
      returnTo,
      nowMs,
      traceEndMs,
      spanIndex,
      spanTree,
      expandableSpanIds,
      failureAnalysis,
      reasoningEntries,
      traceCostSeries,
      openWaits,
      waitStallAssessment,
      retrySafetyAnalysis,
      visibleRetrySafetyAssessments,
      selectedSpanId,
      selectedSpan,
      selectedBreadcrumbPath,
      revealPath,
      expandedSpanIds,
      toggleExpandedSpan,
      expandAll,
      collapseAll,
      setExact,
      revealRequest,
      selectSpan,
      requestReveal,
      clearSelection,
      selectSpanAndShowDetails,
      buildCopyTraceUrl,
      exportTrace,
      activeMobileTab,
    ]
  );

  return (
    <TraceDetailWorkspaceContext.Provider value={value}>
      {children}
    </TraceDetailWorkspaceContext.Provider>
  );
}
