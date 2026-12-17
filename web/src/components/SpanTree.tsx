import { useEffect, useRef } from 'react';
import { ChevronDown, ChevronRight } from 'lucide-react';
import { useElementWidth } from '../hooks/useElementWidth';
import { formatCost, formatDuration, formatTokens, stepLabel } from '../utils/format';
import {
  getAccessibleSummary,
  getReasonExplanation,
  type RetrySafetyAssessment,
} from '../utils/retrySafety';
import type { SpanTreeRow } from '../utils/spanTree';
import { RetrySafetyBadge } from './RetrySafetyBadge';
import { StepDepthMark } from './trace/StepDepthMark';
import { getStepIndent } from './trace/traceSteps';
import { SpanKindTag } from './ui/SpanKindTag';
import { StatusPill } from './ui/StatusPill';
import { StepName } from './ui/TraceName';

interface SpanTreeProps {
  rows: SpanTreeRow[];
  expandedSpanIds: ReadonlySet<string>;
  selectedSpanId: string | null;
  onSelectSpan: (spanId: string) => void;
  /** Omit to hide the expand toggles (e.g. while filters are on). */
  onToggleExpand?: (spanId: string) => void;
  failedSpanIds: ReadonlySet<string>;
  primaryAncestorPath: ReadonlySet<string>;
  revealPath: ReadonlySet<string>;
  /** A change scrolls to the selected span again, also when it did not change (#657). */
  revealRequest?: number;
  inlineErrorPreviews: ReadonlyMap<string, string>;
  showMetrics?: boolean;
  matchedSpanIds?: ReadonlySet<string> | null;
  spanAssessments?: ReadonlyMap<string, RetrySafetyAssessment>;
}

const INDENT_PER_DEPTH_PX = 16;
// Beside the indent a row holds its 8 px base indent and 12 px end padding,
// the depth mark with its 4 px margin, the toggle, the button's 6 px padding,
// the kind tag, two 8 px gaps, and the duration with its 8 px padding.
const ROW_PARTS_PX = 8 + 12 + 28 + 4 + 16 + 6 + 40 + 2 * 8 + 8 + 48;
// The badges a row can show after its name, each with its 8 px gap. The
// widths are a little over those of "Failure path", "Failed", and "Retry unsafe".
const FAILURE_PATH_TAG_PX = 72 + 8;
const FAILED_PILL_PX = 56 + 8;
const RETRY_SAFETY_BADGE_PX = 80 + 8;
const EMPTY_SPAN_ASSESSMENTS = new Map<string, RetrySafetyAssessment>();

/**
 * The span tree: one row per step with its kind, status, duration, and the
 * error preview of failed steps. Steps on the path to the primary failure
 * carry a "Failure path" tag.
 */
export function SpanTree({
  rows,
  expandedSpanIds,
  selectedSpanId,
  onSelectSpan,
  onToggleExpand,
  failedSpanIds,
  primaryAncestorPath,
  revealPath,
  revealRequest = 0,
  inlineErrorPreviews,
  showMetrics = false,
  matchedSpanIds = null,
  spanAssessments = EMPTY_SPAN_ASSESSMENTS,
}: SpanTreeProps) {
  const rowRefs = useRef(new Map<string, HTMLLIElement>());
  const revealedSpanId = useRef<string | null>(null);
  const handledRevealRequest = useRef(revealRequest);
  const [listWidth, measureList] = useElementWidth<HTMLUListElement>();

  // Scroll to each newly selected span once its row has rendered (its
  // ancestors may expand a render later). A later change of the rows (expand,
  // filters, live refresh) keeps the operator's scroll position. A new reveal
  // request scrolls to it again.
  useEffect(() => {
    const targetSpanId =
      selectedSpanId && revealPath.has(selectedSpanId) ? selectedSpanId : null;
    const requested = revealRequest !== handledRevealRequest.current;
    if (!requested && targetSpanId === revealedSpanId.current) {
      return;
    }
    const row = targetSpanId ? rowRefs.current.get(targetSpanId) : undefined;
    if (targetSpanId && !row) {
      return;
    }
    revealedSpanId.current = targetSpanId;
    handledRevealRequest.current = revealRequest;
    row?.scrollIntoView?.({ block: 'nearest' });
  }, [revealPath, revealRequest, rows, selectedSpanId]);

  if (rows.length === 0) {
    return <div className="p-4 text-center text-sm text-fg-3">No spans found for this trace.</div>;
  }

  // An "unknown" verdict is explained on the failure banner and the step's
  // Error tab, not repeated on every failed row.
  const shownRetrySafety = (spanId: string) => {
    const assessment = failedSpanIds.has(spanId) ? spanAssessments.get(spanId) : undefined;
    return assessment && assessment.classification !== 'unknown' ? assessment : undefined;
  };
  // One indent limit for the whole list, with room for the widest badges that
  // a row shows, so that a step never sits left of its parent.
  const badgesPx = rows.reduce((widest, { span }) => {
    const width = failedSpanIds.has(span.span_id)
      ? FAILED_PILL_PX + (shownRetrySafety(span.span_id) ? RETRY_SAFETY_BADGE_PX : 0)
      : primaryAncestorPath.has(span.span_id)
        ? FAILURE_PATH_TAG_PX
        : 0;
    return Math.max(widest, width);
  }, 0);
  const indentLayout = { perDepthPx: INDENT_PER_DEPTH_PX, partsPx: ROW_PARTS_PX + badgesPx };

  return (
    <ul ref={measureList} aria-label="Span tree">
      {rows.map((row) => {
        const { span } = row;
        const isExpanded = expandedSpanIds.has(span.span_id);
        const isSelected = span.span_id === selectedSpanId;
        const isFailed = failedSpanIds.has(span.span_id);
        const isOnFailurePath = !isFailed && primaryAncestorPath.has(span.span_id);
        const errorPreview = inlineErrorPreviews.get(span.span_id);
        const rowStateId = `span-row-state-${span.id}`;
        const indent = getStepIndent(row.depth, listWidth, indentLayout);
        const depthId = `span-row-depth-${span.id}`;
        const isMatch = matchedSpanIds?.has(span.span_id) ?? false;
        const shouldDim = matchedSpanIds !== null && !isMatch;
        const retrySafety = shownRetrySafety(span.span_id);
        const label = stepLabel(span.name);

        return (
          <li
            key={span.id}
            ref={(element) => {
              if (element) {
                rowRefs.current.set(span.span_id, element);
                return;
              }
              rowRefs.current.delete(span.span_id);
            }}
            className={`relative flex items-start border-b border-line pr-3 ${
              isSelected ? 'bg-sel shadow-[inset_3px_0_0_var(--mark)]' : ''
            } ${shouldDim ? 'opacity-45' : ''}`}
            style={{ paddingLeft: `${8 + indent.indentPx}px` }}
          >
            {indent.capped ? (
              <StepDepthMark depth={row.depth} id={depthId} className="mr-1 mt-1.5" />
            ) : null}
            {row.hasChildren && onToggleExpand ? (
              <button
                type="button"
                className="relative z-10 mt-[7px] inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-[3px] text-fg-3 hover:text-fg"
                aria-label={`${isExpanded ? 'Collapse' : 'Expand'} span ${label}`}
                aria-expanded={isExpanded}
                onClick={() => onToggleExpand(span.span_id)}
              >
                {isExpanded ? (
                  <ChevronDown aria-hidden="true" className="h-3.5 w-3.5" />
                ) : (
                  <ChevronRight aria-hidden="true" className="h-3.5 w-3.5" />
                )}
              </button>
            ) : (
              <span aria-hidden="true" className="w-4 shrink-0" />
            )}

            <button
              type="button"
              className={`flex min-w-0 flex-1 flex-col gap-1 py-1.5 pl-1.5 text-left focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent ${
                isSelected ? '' : 'hover:bg-hover'
              }`}
              aria-label={`Select span ${label}`}
              aria-describedby={indent.capped ? `${depthId} ${rowStateId}` : rowStateId}
              aria-pressed={isSelected}
              onClick={() => onSelectSpan(span.span_id)}
            >
              <span className="flex w-full min-w-0 items-center gap-2">
                <SpanKindTag kind={span.kind} className="w-10 shrink-0" />
                <span
                  title={label}
                  className={`min-w-0 truncate font-mono text-xs ${
                    isMatch ? 'bg-warn-bg text-fg' : isFailed ? 'text-err' : 'text-fg'
                  }`}
                >
                  <StepName name={span.name} />
                </span>
                {isOnFailurePath ? (
                  <span className="shrink-0 rounded-[3px] border border-warn-line px-1 text-[10.5px] text-warn">
                    Failure path
                  </span>
                ) : null}
                {isFailed ? <StatusPill status="FAILED" className="shrink-0 text-[11.5px]" /> : null}
                {retrySafety ? (
                  <RetrySafetyBadge
                    classification={retrySafety.classification}
                    variant="compact"
                    title={getReasonExplanation(retrySafety.reason)}
                    aria-label={getAccessibleSummary(retrySafety.classification)}
                  />
                ) : null}
                <span
                  id={rowStateId}
                  className="ml-auto shrink-0 pl-2 font-mono text-xs tabular-nums text-fg-2"
                >
                  {formatDuration(span.latency_ms)}
                </span>
              </span>

              {errorPreview ? (
                <span className="line-clamp-2 pl-12 text-xs text-err">{errorPreview}</span>
              ) : null}

              {showMetrics ? (
                <span className="pl-12 font-mono text-[11px] text-fg-3">
                  {formatTokens((span.tokens_in ?? 0) + (span.tokens_out ?? 0))} tokens ·{' '}
                  {formatCost(span.cost_usd)}
                </span>
              ) : null}
            </button>
          </li>
        );
      })}
    </ul>
  );
}
