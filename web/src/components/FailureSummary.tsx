import type { ReactNode } from 'react';
import type { FailureSummary as FailureSummaryData } from '../utils/failureAnalysis';
import { stepLabel } from '../utils/format';
import type { RetrySafetyAssessment } from '../utils/retrySafety';
import { DateTime } from './ui/DateTime';
import { SpanKindTag } from './ui/SpanKindTag';
import { StepName } from './ui/TraceName';
import { RetrySafetyDetail } from './RetrySafetyBadge';
import { SpanBreadcrumb } from './SpanBreadcrumb';

interface FailureSummaryProps {
  summary: FailureSummaryData;
  /** False while the trace events are not loaded: the error event count is not known. */
  eventsLoaded: boolean;
  onJumpToPrimaryFailedSpan: (spanId: string) => void;
  traceRetrySafety?: RetrySafetyAssessment | null;
}

export function FailureSummary({
  summary,
  eventsLoaded,
  onJumpToPrimaryFailedSpan,
  traceRetrySafety = null,
}: FailureSummaryProps) {
  const primaryFailedSpan = summary.primaryFailedSpan;
  const errorEvents = eventsLoaded ? String(summary.errorEventCount) : 'Not loaded';
  const decisiveSpanDiffers =
    Boolean(traceRetrySafety?.decisiveSpanId) &&
    traceRetrySafety?.decisiveSpanId !== primaryFailedSpan?.span_id;
  const decisiveSpanLabel =
    traceRetrySafety?.decisiveSpanName ?? traceRetrySafety?.decisiveSpanId ?? 'decisive span';

  const retrySafety = traceRetrySafety ? (
    <RetrySafetyDetail assessment={traceRetrySafety} title="Trace retry safety">
      {decisiveSpanDiffers && traceRetrySafety.decisiveSpanId ? (
        <div className="flex flex-wrap items-center gap-3">
          <p className="text-xs text-fg-2">
            Determined by failed span{' '}
            <span className="font-medium text-fg">
              <StepName name={decisiveSpanLabel} />
            </span>
            .
          </p>
          <button
            type="button"
            className="rounded-[3px] border border-line-strong px-2.5 py-1 text-xs text-fg-2 hover:bg-hover hover:text-fg"
            aria-label={`Jump to decisive span ${stepLabel(decisiveSpanLabel)}`}
            onClick={() => onJumpToPrimaryFailedSpan(traceRetrySafety.decisiveSpanId!)}
          >
            Jump to decisive span
          </button>
        </div>
      ) : null}
    </RetrySafetyDetail>
  ) : null;

  return (
    <section className="overflow-hidden rounded-[3px] border border-err-line bg-panel">
      <div className="border-b border-err-line bg-err-bg px-3 py-2">
        <h2 className="text-[11px] font-medium uppercase tracking-[0.06em] text-err">Failure Summary</h2>
        <p className="mt-0.5 text-xs text-fg-2">Failure-first guidance for this trace.</p>
      </div>

      <div className="flex flex-col gap-3 p-3">
        {primaryFailedSpan ? (
          <>
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <SpanKindTag boxed kind={primaryFailedSpan.kind} />
                  <h3 className="min-w-0 break-words font-mono text-[13px] font-medium text-fg">
                    <StepName name={primaryFailedSpan.name} />
                  </h3>
                </div>
                <p className={`mt-1.5 text-xs ${summary.errorPreview ? 'text-fg-2' : 'text-fg-3'}`}>
                  {summary.errorPreview ??
                    'No inline error preview was available for the primary failed span.'}
                </p>
              </div>

              <button
                type="button"
                className="shrink-0 rounded-[3px] border border-err-line px-2.5 py-1 text-xs font-medium text-err hover:bg-err-bg"
                aria-label={`Jump to failed span ${stepLabel(primaryFailedSpan.name)}`}
                onClick={() => onJumpToPrimaryFailedSpan(primaryFailedSpan.span_id)}
              >
                Jump to failed span
              </button>
            </div>

            <dl className="m-0 flex flex-wrap gap-x-6 gap-y-2">
              <SummaryStat label="Failed spans" value={String(summary.failedSpanCount)} />
              <SummaryStat label="Error events" value={errorEvents} />
              <SummaryStat
                label="Failure timestamp"
                value={<DateTime value={summary.failureTimestamp} />}
              />
            </dl>

            {retrySafety}

            <div>
              <div className="mb-1.5 text-[11px] uppercase tracking-[0.04em] text-fg-3">Failure path</div>
              <SpanBreadcrumb path={summary.breadcrumbPath} ariaLabel="Failure path" />
            </div>
          </>
        ) : (
          <>
            <p className="text-xs text-fg-2">
              This trace is marked as failed, but no failed span could be identified
              from the current span data.
            </p>
            <dl className="m-0 flex flex-wrap gap-x-6 gap-y-2">
              <SummaryStat label="Failed spans" value={String(summary.failedSpanCount)} />
              <SummaryStat label="Error events" value={errorEvents} />
            </dl>
            {retrySafety}
          </>
        )}
      </div>
    </section>
  );
}

function SummaryStat({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div>
      <dt className="text-[11px] text-fg-3">{label}</dt>
      <dd className="m-0 font-mono text-[13px] text-fg">{value}</dd>
    </div>
  );
}
