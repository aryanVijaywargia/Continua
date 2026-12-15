import { LoadErrorState } from '../../components/ui/PageState';
import { InspectorEmptyState } from './CompactPayloadInspector';
import { useTraceDetailWorkspace } from './traceDetailWorkspaceContext';

/**
 * Takes the place of an events pane until the timeline loads: a loading line,
 * or the load error with Retry. Never "no events": none are loaded yet.
 */
export function TimelineNotLoaded({ className = '' }: { className?: string }) {
  const { timelineLoad } = useTraceDetailWorkspace();

  if (timelineLoad.error === null) {
    return (
      <div className={className}>
        <InspectorEmptyState>Loading events...</InspectorEmptyState>
      </div>
    );
  }

  // A Retry starts a load with no data, which clears the error: this alert
  // gives way to the loading line, so it needs no retrying state.
  return (
    <LoadErrorState className={className} onRetry={timelineLoad.retry}>
      Error loading events: {timelineLoad.error}
    </LoadErrorState>
  );
}
