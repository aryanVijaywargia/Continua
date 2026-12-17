import { createContext, useContext } from 'react';
import type {
  EnginePendingWorkResponse,
  Span,
  TimelineEvent,
  TimelineTraceStatus,
  TraceDetail,
} from '../../api/client';
import type { MobileWorkspaceTabId } from '../../components/WorkspaceShell';
import type {
  BreadcrumbSegment,
  FailureAnalysis,
} from '../../utils/failureAnalysis';
import type { DecisionTraceEntry, TraceCostSeries } from '../../utils/reasoning';
import type { RetrySafetyAssessment } from '../../utils/retrySafety';
import type { SpanTreeNode } from '../../utils/spanTree';
import type { OpenWait, WaitStallAssessment } from '../../utils/waitStallAnalysis';
import type { RetrySafetyAnalysis } from '../useRetrySafetyAnalysis';

/** Pending-work query state, fetched once by the page and shared here. */
export interface PendingWorkState {
  data: EnginePendingWorkResponse | undefined;
  isLoading: boolean;
  isError: boolean;
  errorMessage: string;
}

/** Timeline request state, fetched once by the page and shared here. */
export interface TimelineLoadState {
  /**
   * False until the full timeline has loaded. Until then `events` is empty,
   * but that does not mean the trace has no events.
   */
  hasSnapshot: boolean;
  /** Why the timeline did not load, or why the last refresh of loaded events failed. */
  error: string | null;
  /** Loads the full timeline again. */
  retry: () => void;
  /**
   * Waits for the full timeline: the load in progress, or a new load. Resolves
   * with the events, or with the error when the load fails.
   */
  load: () => Promise<{ events: TimelineEvent[] } | { error: string }>;
}

/**
 * The one provider seam for the trace-detail workspace: loaded trace data,
 * the analyses derived from it, URL-derived span selection, the
 * expansion-reducer-owned open set, and the workspace actions. Sections read
 * from this context instead of having a dozen props threaded through
 * intermediate components. The URL stays the single source of truth for
 * selection — `selectedSpanId`/`selectedSpan` are derived values, never a
 * second copy of state (see CONTEXT.md "Selected span").
 */
export interface TraceDetailWorkspaceValue {
  // Loaded data (the page owns fetching; the provider owns everything derived).
  traceId: string;
  trace: TraceDetail;
  spans: Span[];
  events: TimelineEvent[];
  timelineStatus: TimelineTraceStatus | null;
  timelineLoad: TimelineLoadState;
  pendingWork: PendingWorkState;

  // Navigation context shared across the page's sections.
  projectId: string | undefined;
  returnTo: string;

  /**
   * The time a running trace and its running steps are measured up to: the
   * last successful span fetch. Every poll moves it, also when the poll
   * returns equal spans; a finished trace does not poll, so it stays.
   */
  nowMs: number;
  /**
   * Where the trace's time range ends, and the time its open steps are
   * measured up to. A running trace ends at `nowMs`. A finished trace ends at
   * its recorded end, else at its last span or event time; never at the clock.
   */
  traceEndMs: number;

  // Derived indices and analyses.
  spanIndex: ReadonlyMap<string, Span>;
  spanTree: SpanTreeNode[];
  expandableSpanIds: ReadonlySet<string>;
  failureAnalysis: FailureAnalysis;
  reasoningEntries: DecisionTraceEntry[];
  traceCostSeries: TraceCostSeries | null;
  openWaits: OpenWait[];
  waitStallAssessment: WaitStallAssessment | null;
  /**
   * Non-null only while the trace is FAILED (retry safety is failure-scoped)
   * and its events are loaded (the verdict reads the effect events).
   */
  retrySafetyAnalysis: RetrySafetyAnalysis | null;
  visibleRetrySafetyAssessments: ReadonlyMap<string, RetrySafetyAssessment>;

  // Selection, derived from the `span` URL param.
  selectedSpanId: string | null;
  selectedSpan: Span | null;
  selectedBreadcrumbPath: BreadcrumbSegment[];
  /** Pure derivation: ancestors(selected) ∪ {selected}. See CONTEXT.md "Reveal". */
  revealPath: ReadonlySet<string>;

  // Expansion, owned by the pure expansionReducer via useSpanExpansion.
  expandedSpanIds: ReadonlySet<string>;
  toggleExpandedSpan: (spanId: string) => void;
  expandAll: () => void;
  collapseAll: () => void;
  setExact: (expanded: ReadonlySet<string>) => void;

  /**
   * Counts reveal requests. A jump command (Jump to failure, Open step) adds
   * one, so the step lists scroll to the selected step even when it was
   * already selected (#657). Selecting a step in a list adds none.
   */
  revealRequest: number;

  // Actions.
  selectSpan: (spanId: string) => void;
  /**
   * Opens the collapsed ancestors of the step and scrolls the step lists to the
   * selected step once more (see revealRequest).
   */
  requestReveal: (spanId: string) => void;
  /** Removes the `span` URL param, so no step is selected. */
  clearSelection: () => void;
  /** Selects and, on mobile, switches the workspace to the summary tab. */
  selectSpanAndShowDetails: (spanId: string) => void;
  buildCopyTraceUrl: () => string;
  /**
   * Writes the trace JSON file. When the timeline is not loaded, it waits for
   * the load first. If the load fails, it writes no file and resolves with the
   * error; else it resolves with null.
   */
  exportTrace: () => Promise<string | null>;

  // Mobile workspace tab.
  activeMobileTab: MobileWorkspaceTabId;
  setActiveMobileTab: (tab: MobileWorkspaceTabId) => void;
}

export const TraceDetailWorkspaceContext =
  createContext<TraceDetailWorkspaceValue | null>(null);

export function useTraceDetailWorkspace(): TraceDetailWorkspaceValue {
  const context = useContext(TraceDetailWorkspaceContext);
  if (!context) {
    throw new Error(
      'useTraceDetailWorkspace must be used within a TraceDetailWorkspaceProvider'
    );
  }

  return context;
}
