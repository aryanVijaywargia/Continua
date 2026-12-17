const SPAN_QUERY_PARAM = 'span';
const SECTION_QUERY_PARAM = 'tab';
const EVENTS_VIEW_QUERY_PARAM = 'events_view';
const COPILOT_QUERY_PARAM = 'copilot';

const TRACE_DETAIL_SECTIONS = ['execution', 'events', 'metrics', 'engine', 'replay'] as const;
export type TraceDetailSectionId = (typeof TRACE_DETAIL_SECTIONS)[number];
export type TraceEventsView = 'timeline' | 'logs';

export function parseSpanParam(searchParams: URLSearchParams): string | null {
  const span = searchParams.get(SPAN_QUERY_PARAM);
  return span === null || span === '' ? null : span;
}

export function serializeSpanParam(
  searchParams: URLSearchParams,
  spanId: string | null
): URLSearchParams {
  const nextSearchParams = new URLSearchParams(searchParams);

  if (spanId === null || spanId === '') {
    nextSearchParams.delete(SPAN_QUERY_PARAM);
    return nextSearchParams;
  }

  nextSearchParams.set(SPAN_QUERY_PARAM, spanId);
  return nextSearchParams;
}

/** The `tab` param; a missing or unknown value is Execution. */
export function parseSectionParam(searchParams: URLSearchParams): TraceDetailSectionId {
  const section = searchParams.get(SECTION_QUERY_PARAM);
  return TRACE_DETAIL_SECTIONS.find((id) => id === section) ?? 'execution';
}

/** Execution is the default, so it removes `tab`. */
export function serializeSectionParam(
  searchParams: URLSearchParams,
  section: TraceDetailSectionId
): URLSearchParams {
  const nextSearchParams = new URLSearchParams(searchParams);

  if (section === 'execution') {
    nextSearchParams.delete(SECTION_QUERY_PARAM);
  } else {
    nextSearchParams.set(SECTION_QUERY_PARAM, section);
  }
  return nextSearchParams;
}

/** The `events_view` param; anything but `logs` is the timeline. */
export function parseEventsViewParam(searchParams: URLSearchParams): TraceEventsView {
  return searchParams.get(EVENTS_VIEW_QUERY_PARAM) === 'logs' ? 'logs' : 'timeline';
}

/** The timeline is the default, so it removes `events_view`. */
export function serializeEventsViewParam(
  searchParams: URLSearchParams,
  view: TraceEventsView
): URLSearchParams {
  const nextSearchParams = new URLSearchParams(searchParams);

  if (view === 'timeline') {
    nextSearchParams.delete(EVENTS_VIEW_QUERY_PARAM);
  } else {
    nextSearchParams.set(EVENTS_VIEW_QUERY_PARAM, view);
  }
  return nextSearchParams;
}

/** The `copilot` param: whether the copilot panel is open. */
export function parseCopilotParam(searchParams: URLSearchParams): boolean {
  return searchParams.get(COPILOT_QUERY_PARAM) === '1';
}

/** Closed is the default, so it removes `copilot`. */
export function serializeCopilotParam(
  searchParams: URLSearchParams,
  open: boolean
): URLSearchParams {
  const nextSearchParams = new URLSearchParams(searchParams);

  if (open) {
    nextSearchParams.set(COPILOT_QUERY_PARAM, '1');
  } else {
    nextSearchParams.delete(COPILOT_QUERY_PARAM);
  }
  return nextSearchParams;
}
