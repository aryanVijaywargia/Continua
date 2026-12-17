import { useEffect, useMemo, useRef, type CSSProperties } from 'react';
import { ChevronDown, ChevronRight } from 'lucide-react';
import type { Span, TimelineEvent } from '../api/client';
import { useElementWidth } from '../hooks/useElementWidth';
import { useVirtualRows } from '../hooks/useVirtualRows';
import { formatCost, formatDerivedDuration, formatTokens, stepLabel } from '../utils/format';
import type { SpanTreeRow } from '../utils/spanTree';
import { buildWaterfallTicks, deriveWaterfallWindow } from '../utils/waterfallTime';
import { DerivedTag, HonestyNote } from './DataState';
import { SpanKindTag } from './ui/SpanKindTag';
import { StepName } from './ui/TraceName';
import { StepDepthMark } from './trace/StepDepthMark';
import {
  getStepBarLayout,
  getStepIndent,
  isNotClosedStep,
  NOT_CLOSED_TITLE,
  spanKindBarColor,
  UNKNOWN_DURATION,
} from './trace/traceSteps';
import type { StepDurations } from './trace/useStepDurations';

interface ExecutionWaterfallProps {
  events: TimelineEvent[];
  /** Rows to show, in tree order (already expanded and filtered). */
  rows: SpanTreeRow[];
  spans: Span[];
  durations: StepDurations;
  selectedSpanId: string | null;
  onSelectSpan: (spanId: string) => void;
  revealTarget: string | null;
  /** A change scrolls to revealTarget again, also when it did not change (#657). */
  revealRequest?: number;
  expandedSpanIds?: ReadonlySet<string>;
  /** Omit to hide the expand toggles (e.g. while filters are on). */
  onToggleExpand?: (spanId: string) => void;
  traceEndedAt?: string;
  traceStartedAt?: string;
  /**
   * True when the trace is running (see `getTraceTiming`). Only then does the
   * time axis run to the time the running steps are measured to.
   */
  traceRunning?: boolean;
}

export const WATERFALL_ROW_HEIGHT = 30;
// The toggle sits in the indent (4 px net with its gap); the depth mark and
// the kind tag follow, each with a 6 px gap.
const STEP_INDENT = { perDepthPx: 14, partsPx: 4 + 28 + 6 + 40 + 6 };
const GRID_COLUMNS =
  'grid-cols-[minmax(200px,290px)_minmax(160px,1fr)_66px_62px_58px]';
const EMPTY_EXPANDED = new Set<string>();
const DERIVED_TITLE = 'Computed from recorded start and end timestamps.';
const RUNNING_DERIVED_TITLE = `${DERIVED_TITLE} Running steps and the time axis end at the last update.`;
const NOT_CLOSED_DERIVED_TITLE = `${DERIVED_TITLE} A step with no recorded end is measured to the trace end.`;
const GRIDLINES: CSSProperties = {
  background: 'linear-gradient(90deg, var(--line) 1px, transparent 1px) 0 0 / 25% 100%',
};

export const DERIVED_DURATION_NOTE =
  'Per-span duration was not recorded. These values are computed from recorded start and end timestamps.';

function stepBarColor(span: Span, running: boolean): string {
  if (span.status === 'FAILED') return 'var(--err)';
  if (running) return 'var(--accent)';
  return spanKindBarColor(span.kind);
}

/**
 * The execution waterfall: one row per step with its kind, indented name, a
 * bar on the trace's time axis, duration, tokens, and cost. The root step's
 * bar is an outline so the child bars inside it stay readable.
 */
export function ExecutionWaterfall({
  events,
  rows,
  spans,
  durations,
  selectedSpanId,
  onSelectSpan,
  revealTarget,
  revealRequest = 0,
  expandedSpanIds = EMPTY_EXPANDED,
  onToggleExpand,
  traceEndedAt,
  traceStartedAt,
  traceRunning = false,
}: ExecutionWaterfallProps) {
  // A step left open in a finished trace does not stretch the axis to now.
  const runningUntilMs = traceRunning ? durations.runningUntilMs : null;
  const range = useMemo(
    () =>
      deriveWaterfallWindow({ traceStartedAt, traceEndedAt, spans, events, runningUntilMs }),
    [events, runningUntilMs, spans, traceEndedAt, traceStartedAt]
  );
  const ticks = useMemo(() => (range ? buildWaterfallTicks(range) : []), [range]);
  const anyNotClosed = useMemo(
    () => spans.some((span) => isNotClosedStep(span, traceRunning)),
    [spans, traceRunning]
  );
  const perRowDerived = durations.anyDerived && !durations.allDerived;

  const {
    containerRef,
    onScroll,
    paddingBottom,
    paddingTop,
    scrollToIndex,
    virtualRows,
  } = useVirtualRows({ estimatedRowHeight: WATERFALL_ROW_HEIGHT, rows });
  // Every row's Step cell is as wide as the column; the first row measures it.
  const [stepColumnWidth, measureStepColumn] = useElementWidth<HTMLSpanElement>();

  // Scroll to each new reveal target once its row is in the list (its
  // ancestors may expand a render later). A later change of the rows (expand,
  // filters, live refresh) keeps the operator's scroll position.
  // A new reveal request scrolls to the target again.
  const revealedTarget = useRef<string | null>(null);
  const handledRevealRequest = useRef(revealRequest);
  useEffect(() => {
    const requested = revealRequest !== handledRevealRequest.current;
    if (!requested && revealTarget === revealedTarget.current) {
      return;
    }
    if (!revealTarget) {
      revealedTarget.current = null;
      handledRevealRequest.current = revealRequest;
      return;
    }
    const rowIndex = rows.findIndex((row) => row.span.span_id === revealTarget);
    if (rowIndex === -1) {
      return;
    }
    revealedTarget.current = revealTarget;
    handledRevealRequest.current = revealRequest;
    scrollToIndex(rowIndex);
  }, [revealRequest, revealTarget, rows, scrollToIndex]);

  if (spans.length === 0 || !range) {
    return <WaterfallEmptyState>No steps were recorded for this trace.</WaterfallEmptyState>;
  }
  if (rows.length === 0) {
    return <WaterfallEmptyState>No steps match these filters.</WaterfallEmptyState>;
  }

  return (
    <section aria-label="Execution steps" className="flex h-full min-h-0 flex-col overflow-x-auto">
      <div className="flex min-h-0 min-w-[640px] flex-1 flex-col">
        <div
          className={`grid h-9 shrink-0 items-end ${GRID_COLUMNS} border-b border-line py-1 pl-5 pr-3 font-mono text-[11px] leading-none text-fg-3`}
        >
          <span>Step</span>
          <span aria-hidden="true" data-testid="time-axis" className="mx-3 flex justify-between">
            {ticks.map((tick) => (
              <span key={tick.leftPercent}>{tick.label}</span>
            ))}
          </span>
          {/* The badge sits above the label: side by side they overflow the
              narrow column onto the last time label (#633). The header keeps
              its height with or without the badge, so the list does not move. */}
          <span className="flex flex-col items-end">
            {durations.allDerived ? (
              <DerivedTag
                title={
                  runningUntilMs !== null
                    ? RUNNING_DERIVED_TITLE
                    : anyNotClosed
                      ? NOT_CLOSED_DERIVED_TITLE
                      : DERIVED_TITLE
                }
              />
            ) : null}
            <span>Duration</span>
          </span>
          <span className="text-right">Tokens</span>
          <span className="text-right">Cost</span>
        </div>

        <div ref={containerRef} className="min-h-0 flex-1 overflow-y-auto" onScroll={onScroll}>
          <div style={{ paddingBottom: `${paddingBottom}px`, paddingTop: `${paddingTop}px` }}>
            {virtualRows.map(({ row }, position) => {
              const { span } = row;
              const duration = durations.byId.get(span.span_id) ?? UNKNOWN_DURATION;
              const isSelected = span.span_id === selectedSpanId;
              const isFailed = span.status === 'FAILED';
              const bar = getStepBarLayout(span, duration, range);
              const isExpanded = expandedSpanIds.has(span.span_id);
              const indent = getStepIndent(row.depth, stepColumnWidth, STEP_INDENT);
              const depthId = `step-depth-${span.id}`;
              const tokens = (span.tokens_in ?? 0) + (span.tokens_out ?? 0);
              const label = stepLabel(span.name);
              const barStyle: CSSProperties = {
                left: `${bar.leftPercent}%`,
                width: `${bar.widthPercent}%`,
                ...(row.depth === 0
                  ? { border: `1.5px solid ${isFailed ? 'var(--err)' : 'var(--fg)'}` }
                  : { background: stepBarColor(span, duration.running) }),
              };

              return (
                <div
                  key={span.id}
                  data-selected={isSelected ? 'true' : undefined}
                  title={indent.capped ? `${label} · depth ${row.depth}` : label}
                  className={`group relative grid ${GRID_COLUMNS} items-center border-b border-line pl-5 pr-3 ${
                    isSelected ? 'bg-sel shadow-[inset_3px_0_0_var(--mark)]' : ''
                  }`}
                  style={{ height: `${WATERFALL_ROW_HEIGHT}px` }}
                >
                  <button
                    type="button"
                    aria-label={`Select step ${label}`}
                    aria-current={isSelected ? 'true' : undefined}
                    aria-describedby={indent.capped ? depthId : undefined}
                    onClick={() => onSelectSpan(span.span_id)}
                    className={`absolute inset-0 z-0 focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent ${
                      isSelected ? '' : 'hover:bg-hover'
                    }`}
                  />
                  <span
                    ref={position === 0 ? measureStepColumn : undefined}
                    className="pointer-events-none relative z-10 flex min-w-0 items-center gap-1.5"
                    style={{ paddingLeft: `${indent.indentPx}px` }}
                  >
                    {row.hasChildren && onToggleExpand ? (
                      <button
                        type="button"
                        aria-label={`${isExpanded ? 'Collapse' : 'Expand'} ${label}`}
                        aria-expanded={isExpanded}
                        onClick={() => onToggleExpand(span.span_id)}
                        className="pointer-events-auto -ml-[18px] inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-[3px] text-fg-3 hover:text-fg"
                      >
                        {isExpanded ? (
                          <ChevronDown aria-hidden="true" className="h-3.5 w-3.5" />
                        ) : (
                          <ChevronRight aria-hidden="true" className="h-3.5 w-3.5" />
                        )}
                      </button>
                    ) : null}
                    {indent.capped ? <StepDepthMark depth={row.depth} id={depthId} /> : null}
                    <SpanKindTag kind={span.kind} className="w-10 shrink-0" />
                    <span
                      className={`min-w-0 truncate font-mono text-xs ${isFailed ? 'text-err' : 'text-fg'}`}
                    >
                      <StepName name={span.name} />
                    </span>
                  </span>

                  <span
                    aria-hidden="true"
                    className="pointer-events-none relative z-10 mx-3 h-full"
                    style={GRIDLINES}
                  >
                    <span
                      data-testid="step-bar"
                      className="absolute top-[10px] box-border h-[10px] min-w-[3px] rounded-[2px]"
                      style={barStyle}
                    />
                  </span>

                  <span className="pointer-events-none relative z-10 text-right font-mono text-xs tabular-nums text-fg-2">
                    {perRowDerived && duration.derived ? (
                      <span
                        title={isNotClosedStep(span, traceRunning) ? NOT_CLOSED_TITLE : DERIVED_TITLE}
                        className="underline decoration-dotted underline-offset-2"
                      >
                        {formatDerivedDuration(duration.ms)}
                      </span>
                    ) : (
                      formatDerivedDuration(duration.ms)
                    )}
                  </span>
                  <span className="pointer-events-none relative z-10 text-right font-mono text-xs tabular-nums text-fg-2">
                    {tokens > 0 ? formatTokens(tokens) : '—'}
                  </span>
                  <span className="pointer-events-none relative z-10 text-right font-mono text-xs tabular-nums text-fg-2">
                    {(span.cost_usd ?? 0) > 0 ? formatCost(span.cost_usd) : '—'}
                  </span>
                </div>
              );
            })}
          </div>

          {durations.anyDerived ? (
            <HonestyNote className="px-5 py-3">{DERIVED_DURATION_NOTE}</HonestyNote>
          ) : null}
        </div>
      </div>
    </section>
  );
}

function WaterfallEmptyState({ children }: { children: string }) {
  return (
    <section
      aria-label="Execution steps"
      className="flex h-full min-h-[8rem] items-center justify-center text-sm text-fg-3"
    >
      {children}
    </section>
  );
}
