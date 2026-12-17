import { useCallback, useEffect } from 'react';
import { useLocation, useSearchParams } from 'react-router-dom';
import {
  parseCopilotParam,
  parseEventsViewParam,
  parseSectionParam,
  parseSpanParam,
  serializeCopilotParam,
  serializeEventsViewParam,
  serializeSectionParam,
  serializeSpanParam,
  type TraceDetailSectionId,
  type TraceEventsView,
} from '../utils/traceDetailSearchParams';

export function useTraceDetailSearchParams() {
  const [searchParams, setSearchParams] = useSearchParams();
  // Span changes replace the history entry; carry its state (the Back
  // destination) along, or the back link falls back to /traces.
  const { state } = useLocation();
  const rawSpanParam = searchParams.get('span');
  const spanParam = parseSpanParam(searchParams);

  useEffect(() => {
    if (rawSpanParam !== '') {
      return;
    }

    setSearchParams(serializeSpanParam(searchParams, null), { replace: true, state });
  }, [rawSpanParam, searchParams, setSearchParams, state]);

  const setSpanParam = useCallback(
    (spanId: string | null) => {
      setSearchParams(serializeSpanParam(searchParams, spanId), { replace: true, state });
    },
    [searchParams, setSearchParams, state]
  );

  return {
    spanParam,
    setSpanParam,
  };
}

/**
 * The trace detail tab (`tab`), the Events view (`events_view`) and the copilot
 * panel (`copilot`). The defaults, Execution, the timeline and a closed panel,
 * add nothing to the URL. Like span
 * changes, these replace the history entry and keep its state.
 */
export function useTraceDetailSectionParams() {
  const [searchParams, setSearchParams] = useSearchParams();
  const { state } = useLocation();
  const replaceSearchParams = (next: URLSearchParams) =>
    setSearchParams(next, { replace: true, state });

  return {
    section: parseSectionParam(searchParams),
    eventsView: parseEventsViewParam(searchParams),
    copilotOpen: parseCopilotParam(searchParams),
    setSection: (section: TraceDetailSectionId) =>
      replaceSearchParams(serializeSectionParam(searchParams, section)),
    setEventsView: (view: TraceEventsView) =>
      replaceSearchParams(serializeEventsViewParam(searchParams, view)),
    setCopilotOpen: (open: boolean) =>
      replaceSearchParams(serializeCopilotParam(searchParams, open)),
    /**
     * Selects a step and opens Execution in one URL write, so neither change drops the
     * other. On a narrow layout the copilot covers the step, so it closes too.
     */
    showSpanInExecution: (spanId: string, { closeCopilot = false } = {}) => {
      const next = serializeSectionParam(serializeSpanParam(searchParams, spanId), 'execution');
      replaceSearchParams(closeCopilot ? serializeCopilotParam(next, false) : next);
    },
  };
}
