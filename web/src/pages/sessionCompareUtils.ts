import type { SessionNarrativeTrace, Trace, TraceDetail } from '../api/client';
import { normalizeProjectId } from '../utils/projectSearchParams';

const UUID_PATTERN =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function normalizeCompareTraceIdParam(
  value: string | null | undefined
): string | undefined {
  const trimmed = value?.trim();
  if (!trimmed || !UUID_PATTERN.test(trimmed)) {
    return undefined;
  }

  return trimmed.toLowerCase();
}

export function buildCompareSearchParams(
  projectId?: string,
  baselineTraceId?: string,
  candidateTraceId?: string
): URLSearchParams {
  const params = new URLSearchParams();
  const normalizedProjectId = normalizeProjectId(projectId);
  if (normalizedProjectId) {
    params.set('project_id', normalizedProjectId);
  }
  if (baselineTraceId) {
    params.set('baseline_trace_id', baselineTraceId);
  }
  if (candidateTraceId) {
    params.set('candidate_trace_id', candidateTraceId);
  }
  return params;
}

export function getCompareReturnToDestination(
  state: unknown,
  sessionId: string,
  searchParams: URLSearchParams
): string {
  if (
    typeof state === 'object' &&
    state !== null &&
    'returnTo' in state &&
    typeof state.returnTo === 'string' &&
    state.returnTo.startsWith('/sessions/')
  ) {
    return state.returnTo;
  }

  const projectId = normalizeProjectId(searchParams.get('project_id'));
  const baselineTraceId = normalizeCompareTraceIdParam(searchParams.get('baseline_trace_id'));
  const candidateTraceId = normalizeCompareTraceIdParam(searchParams.get('candidate_trace_id'));
  const params = buildCompareSearchParams(
    projectId,
    baselineTraceId,
    candidateTraceId && candidateTraceId !== baselineTraceId ? candidateTraceId : undefined
  );
  const query = params.toString();

  return query ? `/sessions/${sessionId}?${query}` : `/sessions/${sessionId}`;
}

/** The fields the compare selection shows for a picked baseline or candidate trace. */
export interface CompareSelectedTrace {
  id: string;
  name: string;
  status: Trace['status'];
  trace_id?: string;
}

/** Only finished traces can be compared. */
export function isTerminalTraceStatus(status: Trace['status']): boolean {
  return status === 'COMPLETED' || status === 'FAILED';
}

export function toCompareSelectedTrace(
  trace: SessionNarrativeTrace | Trace | TraceDetail
): CompareSelectedTrace {
  return {
    id: trace.id,
    name: trace.name,
    status: trace.status,
    trace_id: 'trace_id' in trace ? trace.trace_id : undefined,
  };
}
