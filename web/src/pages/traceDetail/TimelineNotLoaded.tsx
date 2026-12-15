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

  return (
    <LoadErrorState
      className={className}
      retrying={timelineLoad.isFetching}
      onRetry={timelineLoad.retry}
    >
      Error loading events: {timelineLoad.error}
    </LoadErrorState>
  );
}
