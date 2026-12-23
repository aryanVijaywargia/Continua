import { FailureSummary } from '../../components/FailureSummary';
import { RunningStatePanel } from './RunningStatePanel';
import { useTraceDetailWorkspace } from './traceDetailWorkspaceContext';

/**
 * Failure-first trace state: the failure summary and the running-state
 * assessment. Renders nothing when neither applies.
 */
export function TraceStatePanels({
  onSelectSpan,
}: {
  /** Replaces selecting the step in place, where the step is not on screen. */
  onSelectSpan?: (spanId: string) => void;
}) {
  const {
    events,
    failureAnalysis,
    openWaits,
    retrySafetyAnalysis,
    selectSpanAndShowDetails,
    spanIndex,
    timelineLoad,
    timelineStatus,
    waitStallAssessment,
  } = useTraceDetailWorkspace();
  const selectStep = onSelectSpan ?? selectSpanAndShowDetails;

  const showFailure = timelineStatus === 'FAILED';
  if (!showFailure && !waitStallAssessment) {
    return null;
  }

  return (
    <div className="space-y-3">
      {showFailure ? (
        <FailureSummary
          summary={failureAnalysis.summary}
          eventsLoaded={timelineLoad.hasSnapshot}
          onJumpToPrimaryFailedSpan={selectStep}
          traceRetrySafety={retrySafetyAnalysis?.traceAssessment ?? null}
        />
      ) : null}

      {waitStallAssessment ? (
        <RunningStatePanel
          assessment={waitStallAssessment}
          events={events}
          openWaits={openWaits}
          spanIndex={spanIndex}
          onSelectSpan={selectStep}
        />
      ) : null}
    </div>
  );
}
