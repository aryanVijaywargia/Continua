import { useMemo, type ReactNode } from 'react';
import { useLocation, useSearchParams } from 'react-router-dom';
import type { Span } from '../../api/client';
import { ExecutionWaterfall } from '../../components/ExecutionWaterfall';
import { SpanTree } from '../../components/SpanTree';
import {
  filterStepRows,
  hasStepFilters,
  listSpanKinds,
  NO_STEP_FILTERS,
  parseStepFilters,
  serializeStepFilters,
  type StepFilters,
} from '../../components/trace/stepFilters';
import { SegmentedToggle } from '../../components/trace/SegmentedToggle';
import { spanKindBarColor } from '../../components/trace/traceSteps';
import type { StepDurations } from '../../components/trace/useStepDurations';
import { getTraceTiming } from '../../utils/format';
import { deriveVisibleRows, flattenPreorder } from '../../utils/spanTree';
import { useTraceDetailWorkspace } from './traceDetailWorkspaceContext';

type ExecutionViewMode = 'waterfall' | 'tree';
const VIEW_OPTIONS = [
  ['waterfall', 'Waterfall'],
  ['tree', 'Tree'],
] as const;

const KIND_LABELS: Record<Span['kind'], string> = {
  LLM: 'LLM',
  TOOL: 'Tool',
  AGENT: 'Agent',
  CHAIN: 'Chain',
  RETRIEVAL: 'Retrieval',
  EMBEDDING: 'Embedding',
  GENERATION: 'Generation',
  EVALUATOR: 'Evaluator',
  GUARDRAIL: 'Guardrail',
  CUSTOM: 'Custom',
};

function Swatch({ color }: { color: string }) {
  return <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-[2px]" style={{ background: color }} />;
}

function ToggleButton({
  children,
  disabled,
  onClick,
  pressed,
  tone = 'neutral',
}: {
  children: ReactNode;
  disabled?: boolean;
  onClick: () => void;
  pressed: boolean;
  tone?: 'neutral' | 'error';
}) {
  const pressedClasses =
    tone === 'error' ? 'border-err-line bg-err-bg text-err' : 'border-line-strong bg-sel text-fg';
  return (
    <button
      type="button"
      aria-pressed={pressed}
      disabled={disabled}
      onClick={onClick}
      className={`inline-flex h-7 items-center gap-1.5 rounded-[3px] border px-2.5 text-xs disabled:cursor-not-allowed disabled:opacity-50 ${
        pressed ? pressedClasses : 'border-line-strong text-fg-2 hover:bg-hover hover:text-fg'
      }`}
    >
      {children}
    </button>
  );
}

/**
 * The Execution section: Waterfall and Tree views of the steps, with
 * "Errors only", slow-step, and span-kind filters. The view and the filters
 * live in the URL (`view=tree`, `errors=1`, `slow=1`, `kinds=LLM,TOOL`).
 */
export function TraceExecutionView({ durations }: { durations: StepDurations }) {
  const {
    events,
    expandedSpanIds,
    failureAnalysis,
    revealPath,
    selectSpan,
    selectedSpanId,
    revealRequest,
    spanIndex,
    spanTree,
    spans,
    toggleExpandedSpan,
    trace,
    visibleRetrySafetyAssessments,
  } = useTraceDetailWorkspace();
  const [searchParams, setSearchParams] = useSearchParams();
  // Like span selection, these replace the history entry and keep its state (the Back destination).
  const { state } = useLocation();
  const view: ExecutionViewMode = searchParams.get('view') === 'tree' ? 'tree' : 'waterfall';
  const filters = useMemo(() => parseStepFilters(searchParams), [searchParams]);
  const setView = (next: ExecutionViewMode) => {
    const params = new URLSearchParams(searchParams);
    if (next === 'tree') {
      params.set('view', 'tree');
    } else {
      params.delete('view');
    }
    setSearchParams(params, { replace: true, state });
  };
  const setFilters = (next: StepFilters) =>
    setSearchParams(serializeStepFilters(searchParams, next), { replace: true, state });
  const isFiltering = hasStepFilters(filters);
  const kinds = useMemo(() => listSpanKinds(spans), [spans]);
  const failedCount = failureAnalysis.failedSpanIds.size;

  // Filters search the whole tree, so a match under a collapsed step still shows.
  const rows = useMemo(
    () =>
      isFiltering
        ? filterStepRows(flattenPreorder(spanTree), spanIndex, filters, durations.byId, selectedSpanId)
        : deriveVisibleRows(spanTree, expandedSpanIds),
    [durations.byId, expandedSpanIds, filters, isFiltering, selectedSpanId, spanIndex, spanTree]
  );
  const onToggleExpand = isFiltering ? undefined : toggleExpandedSpan;

  const toggleKind = (kind: string) => {
    const nextKinds = new Set(filters.kinds);
    if (!nextKinds.delete(kind)) {
      nextKinds.add(kind);
    }
    setFilters({ ...filters, kinds: nextKinds });
  };

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex flex-wrap items-center gap-2 border-b border-line py-2 pl-5 pr-3">
        <SegmentedToggle label="Execution view" options={VIEW_OPTIONS} value={view} onChange={setView} />
        <ToggleButton
          tone="error"
          pressed={filters.errorsOnly}
          disabled={failedCount === 0 && !filters.errorsOnly}
          onClick={() => setFilters({ ...filters, errorsOnly: !filters.errorsOnly })}
        >
          Errors only <span className="font-mono">{failedCount}</span>
        </ToggleButton>
        <ToggleButton
          pressed={filters.slowOnly}
          onClick={() => setFilters({ ...filters, slowOnly: !filters.slowOnly })}
        >
          Focus slow steps
        </ToggleButton>
        {isFiltering ? (
          <span className="text-xs text-fg-3">
            {rows.length} of {spans.length} steps ·{' '}
            <button
              type="button"
              onClick={() => setFilters(NO_STEP_FILTERS)}
              className="text-accent hover:underline"
            >
              Show all
            </button>
          </span>
        ) : null}
        <span className="flex-1" />
        <div role="group" aria-label="Step kinds" className="flex flex-wrap items-center gap-1 font-mono text-[11px]">
          {kinds.map((kind) => {
            const pressed = filters.kinds.has(kind);
            return (
              <button
                key={kind}
                type="button"
                aria-pressed={pressed}
                onClick={() => toggleKind(kind)}
                className={`inline-flex h-6 items-center gap-[5px] rounded-[3px] border px-1.5 ${
                  pressed ? 'border-line-strong bg-sel text-fg' : 'border-transparent text-fg-2 hover:bg-hover hover:text-fg'
                }`}
              >
                <Swatch color={spanKindBarColor(kind)} />
                {KIND_LABELS[kind]}
              </button>
            );
          })}
          <span className="inline-flex h-6 items-center gap-[5px] px-1.5 text-fg-2">
            <Swatch color="var(--err)" />
            Failed
          </span>
        </div>
      </div>

      {view === 'waterfall' ? (
        <div className="min-h-0 flex-1">
          <ExecutionWaterfall
            events={events}
            rows={rows}
            spans={spans}
            durations={durations}
            selectedSpanId={selectedSpanId}
            onSelectSpan={selectSpan}
            revealTarget={selectedSpanId}
            revealRequest={revealRequest}
            expandedSpanIds={expandedSpanIds}
            onToggleExpand={onToggleExpand}
            traceEndedAt={trace.ended_at}
            traceStartedAt={trace.started_at}
            traceRunning={getTraceTiming(trace).running}
          />
        </div>
      ) : (
        <div className="min-h-0 flex-1 overflow-y-auto">
          <SpanTree
            rows={rows}
            expandedSpanIds={expandedSpanIds}
            selectedSpanId={selectedSpanId}
            onSelectSpan={selectSpan}
            onToggleExpand={onToggleExpand}
            failedSpanIds={failureAnalysis.failedSpanIds}
            primaryAncestorPath={failureAnalysis.primaryAncestorPath}
            revealPath={revealPath}
            revealRequest={revealRequest}
            inlineErrorPreviews={failureAnalysis.inlineErrorPreviews}
            spanAssessments={visibleRetrySafetyAssessments}
          />
        </div>
      )}
    </div>
  );
}
