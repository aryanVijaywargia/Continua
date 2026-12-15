import { AlertTriangle } from 'lucide-react';
import { countAttempts, getStepPosition } from '../../components/trace/traceSummary';
import { StepName } from '../../components/ui/TraceName';
import { getReasonExplanation, getRetrySafetyLabel } from '../../utils/retrySafety';
import { useTraceDetailWorkspace } from './traceDetailWorkspaceContext';

/**
 * The strip under a failed trace's header: which step failed, its error,
 * how many attempts ran, its retry safety, and a jump to that step.
 */
export function TraceFailureBanner({ onJumpToSpan }: { onJumpToSpan: (spanId: string) => void }) {
  const { failureAnalysis, retrySafetyAnalysis, spans } = useTraceDetailWorkspace();
  const { errorPreview, primaryFailedSpan } = failureAnalysis.summary;
  const position = primaryFailedSpan ? getStepPosition(spans, primaryFailedSpan.span_id) : null;
  const attempts = primaryFailedSpan ? countAttempts(spans, primaryFailedSpan) : 0;
  const retrySafety = primaryFailedSpan
    ? retrySafetyAnalysis?.spanAssessments.get(primaryFailedSpan.span_id) ?? null
    : null;

  return (
    <section
      aria-label="Failure"
      className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5 border-b border-err-line bg-err-bg px-5 py-2"
    >
      <AlertTriangle aria-hidden="true" className="h-4 w-4 shrink-0 text-err" strokeWidth={1.5} />
      <span className="font-medium text-fg">
        {position ? `Failed at step ${position.step} of ${position.total}` : 'Failed'}
      </span>
      {primaryFailedSpan ? (
        <>
          <span className="min-w-0 flex-[1_1_280px] font-mono text-xs text-fg-2">
            <StepName name={primaryFailedSpan.name} />
            {errorPreview ? ` → ${errorPreview}` : null}
            {attempts > 1 ? (
              <span title="Counted from back-to-back sibling steps with the same name after a failure.">
                {' · '}
                {attempts} attempts
              </span>
            ) : null}
            {retrySafety ? (
              <span title={getReasonExplanation(retrySafety.reason)}>
                {' · '}
                {getRetrySafetyLabel(retrySafety.classification).toLowerCase()}
              </span>
            ) : null}
          </span>
          <button
            type="button"
            onClick={() => onJumpToSpan(primaryFailedSpan.span_id)}
            className="shrink-0 rounded-[3px] border border-err-line px-2.5 py-1 text-xs font-medium text-err hover:bg-err-bg"
          >
            Jump to failure
          </button>
        </>
      ) : (
        <span className="text-xs text-fg-2">
          No failed step could be identified from the recorded spans.
        </span>
      )}
    </section>
  );
}
