import { useCallback, useEffect } from 'react';
import { useLocation, useSearchParams } from 'react-router-dom';
import { parseCopilotParam, serializeCopilotParam } from '../../utils/traceDetailSearchParams';
import {
  parseTracesParams,
  serializeTracesParams,
  type TraceStatusFilter,
} from '../../utils/tracesSearchParams';
import { buildCompareSearchParams, normalizeCompareTraceIdParam } from '../sessionCompareUtils';

export type HistoryMode = 'push' | 'replace';
export type CompareRole = 'baseline' | 'candidate';
export type SessionDetailView = 'thread' | 'timeline';

export interface SessionDetailCompareState {
  baseline_trace_id?: string;
  candidate_trace_id?: string;
}

/** URL state shared by both views: the turn status filter and the timeline table's page and sort. */
export interface SessionTraceTableState {
  project_id?: string;
  limit: number;
  offset: number;
  sort_by?: 'started_at';
  sort_dir?: 'asc' | 'desc';
  status?: TraceStatusFilter;
}

const VIEW_PARAM = 'view';

function shouldResetOffset(
  currentState: SessionTraceTableState,
  updates: Partial<SessionTraceTableState>
): boolean {
  return Object.entries(updates).some(
    ([key, value]) =>
      key !== 'offset' && currentState[key as keyof SessionTraceTableState] !== value
  );
}

function getSessionTraceTableState(searchParams: URLSearchParams): SessionTraceTableState {
  const parsed = parseTracesParams(searchParams);

  return {
    project_id: parsed.project_id,
    limit: parsed.limit,
    offset: parsed.offset,
    sort_by: parsed.sort_by,
    sort_dir: parsed.sort_dir,
    status: parsed.status,
  };
}

function getSessionDetailView(searchParams: URLSearchParams): SessionDetailView {
  return searchParams.get(VIEW_PARAM) === 'timeline' ? 'timeline' : 'thread';
}

function canonicalizeCompareState(state: SessionDetailCompareState): SessionDetailCompareState {
  const baselineTraceId = normalizeCompareTraceIdParam(state.baseline_trace_id);
  const candidateTraceId = normalizeCompareTraceIdParam(state.candidate_trace_id);

  return {
    baseline_trace_id: baselineTraceId,
    candidate_trace_id:
      candidateTraceId && candidateTraceId !== baselineTraceId ? candidateTraceId : undefined,
  };
}

function getSessionCompareState(searchParams: URLSearchParams): SessionDetailCompareState {
  return canonicalizeCompareState({
    baseline_trace_id: searchParams.get('baseline_trace_id') ?? undefined,
    candidate_trace_id: searchParams.get('candidate_trace_id') ?? undefined,
  });
}

/**
 * The canonical session detail query: table state, then `view` (omitted for Thread), then
 * the compare pair, then `copilot` (omitted for a closed panel).
 */
export function serializeSessionDetailSearchParams(
  filters: SessionTraceTableState,
  view: SessionDetailView,
  compare: SessionDetailCompareState,
  copilotOpen: boolean
): URLSearchParams {
  const params = serializeTracesParams(filters);
  if (view !== 'thread') {
    params.set(VIEW_PARAM, view);
  }
  buildCompareSearchParams(
    filters.project_id,
    compare.baseline_trace_id,
    compare.candidate_trace_id
  ).forEach((value, key) => {
    params.set(key, value);
  });
  return serializeCopilotParam(params, copilotOpen);
}

export function useSessionDetailSearchParams() {
  const [searchParams, setSearchParams] = useSearchParams();
  const filters = getSessionTraceTableState(searchParams);
  const view = getSessionDetailView(searchParams);
  const compare = getSessionCompareState(searchParams);
  const copilotOpen = parseCopilotParam(searchParams);
  const { state } = useLocation();
  const canonicalSearch = serializeSessionDetailSearchParams(
    filters,
    view,
    compare,
    copilotOpen
  ).toString();

  useEffect(() => {
    if (searchParams.toString() === canonicalSearch) {
      return;
    }

    setSearchParams(new URLSearchParams(canonicalSearch), { replace: true });
  }, [canonicalSearch, searchParams, setSearchParams]);

  const setFilters = useCallback(
    (updates: Partial<SessionTraceTableState>, mode: HistoryMode = 'push') => {
      const next = {
        ...filters,
        ...updates,
      };

      const normalizedNext = shouldResetOffset(filters, updates) ? { ...next, offset: 0 } : next;

      setSearchParams(serializeSessionDetailSearchParams(normalizedNext, view, compare, copilotOpen), {
        replace: mode === 'replace',
      });
    },
    [compare, copilotOpen, filters, setSearchParams, view]
  );

  const setView = useCallback(
    (nextView: SessionDetailView) => {
      setSearchParams(serializeSessionDetailSearchParams(filters, nextView, compare, copilotOpen));
    },
    [compare, copilotOpen, filters, setSearchParams]
  );

  const replaceCompare = useCallback(
    (nextCompare: SessionDetailCompareState, mode: HistoryMode = 'push') => {
      setSearchParams(
        serializeSessionDetailSearchParams(
          filters,
          view,
          canonicalizeCompareState(nextCompare),
          copilotOpen
        ),
        {
          replace: mode === 'replace',
        }
      );
    },
    [copilotOpen, filters, setSearchParams, view]
  );

  /** Like on a trace, this replaces the history entry and keeps its state, the Back destination. */
  const setCopilotOpen = useCallback(
    (open: boolean) => {
      setSearchParams(serializeSessionDetailSearchParams(filters, view, compare, open), {
        replace: true,
        state,
      });
    },
    [compare, filters, setSearchParams, state, view]
  );

  const assignCompareRole = useCallback(
    (role: CompareRole, traceId: string, mode: HistoryMode = 'push') => {
      const nextCompare = { ...compare };

      if (role === 'baseline') {
        nextCompare.baseline_trace_id = traceId;
        if (nextCompare.candidate_trace_id === traceId) {
          nextCompare.candidate_trace_id = undefined;
        }
      } else {
        nextCompare.candidate_trace_id = traceId;
        if (nextCompare.baseline_trace_id === traceId) {
          nextCompare.baseline_trace_id = undefined;
        }
      }

      replaceCompare(nextCompare, mode);
    },
    [compare, replaceCompare]
  );

  const clearCompareRole = useCallback(
    (role: CompareRole, mode: HistoryMode = 'push') => {
      replaceCompare(
        {
          ...compare,
          [role === 'baseline' ? 'baseline_trace_id' : 'candidate_trace_id']: undefined,
        },
        mode
      );
    },
    [compare, replaceCompare]
  );

  const clearCompare = useCallback(
    (mode: HistoryMode = 'push') => {
      replaceCompare({}, mode);
    },
    [replaceCompare]
  );

  const swapCompare = useCallback(
    (mode: HistoryMode = 'push') => {
      replaceCompare(
        {
          baseline_trace_id: compare.candidate_trace_id,
          candidate_trace_id: compare.baseline_trace_id,
        },
        mode
      );
    },
    [compare, replaceCompare]
  );

  const setComparePair = useCallback(
    (baselineTraceId: string, candidateTraceId: string, mode: HistoryMode = 'push') => {
      replaceCompare(
        {
          baseline_trace_id: baselineTraceId,
          candidate_trace_id: candidateTraceId,
        },
        mode
      );
    },
    [replaceCompare]
  );

  return {
    filters,
    view,
    compare,
    copilotOpen,
    setFilters,
    setView,
    setCopilotOpen,
    assignCompareRole,
    setComparePair,
    clearCompareRole,
    clearCompare,
    swapCompare,
  };
}
