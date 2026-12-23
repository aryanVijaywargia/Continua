/**
 * API client for the Continua API. A request reads the project in the page
 * URL unless it names one, and carries the access token once the console has
 * one.
 */

import type { components } from '@continua/contracts/generated/typescript/api';
import {
  buildCanonicalQueryString,
  type FetchTracesParams,
} from '../utils/tracesSearchParams';
import {
  buildSessionsQueryString,
  type FetchSessionsParams,
} from '../utils/sessionsSearchParams';
import { parseExactJson } from '../utils/exactJson';
import { getProjectIdFromSearchParams } from '../utils/projectSearchParams';
import { readRawJson } from '../utils/rawJson';
import { compactJson } from '../utils/safeJson';

const ACCESS_TOKEN_STORAGE_KEY = 'continua_access_token';

export type { FetchTracesParams } from '../utils/tracesSearchParams';
export type {
  FetchSessionsParams,
  SessionSortBy,
  SortDirection,
} from '../utils/sessionsSearchParams';

/**
 * Called when the server answers 401. rejectedToken is true when the request
 * carried a token, so the server rejected it, and false when it carried none.
 */
export type UnauthorizedListener = (rejectedToken: boolean) => void;

const unauthorizedListeners = new Set<UnauthorizedListener>();

/**
 * The access token this browser tab sends. A server with CONTINUA_AUTH_TOKEN
 * set needs it on every API call; a loopback server needs none. The token
 * lives in sessionStorage, so it ends with the tab.
 */
export function getAccessToken(): string | null {
  return window.sessionStorage.getItem(ACCESS_TOKEN_STORAGE_KEY);
}

export function setAccessToken(token: string): void {
  window.sessionStorage.setItem(ACCESS_TOKEN_STORAGE_KEY, token.trim());
}

/** Drops the token and tells the listeners that the console has none. */
export function forgetAccessToken(): void {
  window.sessionStorage.removeItem(ACCESS_TOKEN_STORAGE_KEY);
  unauthorizedListeners.forEach((listener) => listener(false));
}

/** Registers listener for 401 answers and returns its removal. */
export function onUnauthorized(listener: UnauthorizedListener): () => void {
  unauthorizedListeners.add(listener);
  return () => {
    unauthorizedListeners.delete(listener);
  };
}

function handleUnauthorized(sentToken: string | null): void {
  // The answer to a request sent before the user entered a new token says
  // nothing about the new token.
  if (sentToken !== getAccessToken()) {
    return;
  }
  if (sentToken !== null) {
    window.sessionStorage.removeItem(ACCESS_TOKEN_STORAGE_KEY);
  }
  unauthorizedListeners.forEach((listener) => listener(sentToken !== null));
}

/**
 * Custom error class for API errors.
 */
export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
    public detail?: unknown
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

/**
 * Default React Query retry policy. A 4xx answer is final (a missing trace
 * stays missing), and so is a 501: the server does not have the feature, such
 * as the engine on a server without Postgres, and a stored value that is
 * damaged. Only other server failures and
 * network failures are retried.
 */
export function shouldRetryQuery(failureCount: number, error: Error): boolean {
  if (
    error instanceof ApiError &&
    ((error.status >= 400 && error.status < 500) ||
      error.status === 501 ||
      error.code === 'payload_damaged')
  ) {
    return false;
  }
  return failureCount < 3;
}

/**
 * True when a read of one record by the id in the page URL found no record:
 * 404, or 400 because the id is not a UUID. The console sends only a valid
 * project_id, so a 400 for such a read is about the id.
 */
export function isRecordNotFoundError(error: unknown): boolean {
  return error instanceof ApiError && (error.status === 404 || error.status === 400);
}

export interface ComparisonTooLargeErrorDetail {
  baseline_span_count: number;
  candidate_span_count: number;
  baseline_semantic_count: number;
  candidate_semantic_count: number;
  max_spans: number;
  max_semantic_events: number;
}

export function isComparisonTooLargeError(
  error: unknown
): error is ApiError & { detail: ComparisonTooLargeErrorDetail } {
  return (
    error instanceof ApiError &&
    error.status === 422 &&
    error.code === 'comparison_too_large' &&
    typeof error.detail === 'object' &&
    error.detail !== null
  );
}

export interface Project {
  id: string;
  name: string;
  created_at: string;
  updated_at: string;
  /** Sort time of the project's newest trace; absent when it has none. */
  last_trace_at?: string;
}

export interface ProjectList {
  projects: Project[];
}

export async function fetchAPI<T>(path: string, options: RequestInit = {}): Promise<T> {
  const response = await requestAPI(path, options);
  return response.json();
}

/** Sends a request and returns its successful response, with the body unread. */
export async function requestAPI(path: string, options: RequestInit = {}): Promise<Response> {
  const token = getAccessToken();
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    ...(options.headers as Record<string, string> | undefined),
  };
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }

  const response = await fetch(buildRequestUrl(path).toString(), {
    ...options,
    headers,
  });

  if (!response.ok) {
    if (response.status === 401) {
      handleUnauthorized(token);
    }
    if (response.status === 404) {
      throw new ApiError(404, 'not_found', 'Resource not found');
    }
    throw await readErrorResponse(response);
  }

  return response;
}

const MAX_ERROR_TEXT_LENGTH = 200;

interface ErrorBody {
  code?: string;
  message?: string;
  detail?: unknown;
  /** The stored gate, in the 409 of a decision on a gate that is closed. */
  gate?: unknown;
}

/**
 * The error for a failed answer. API handlers answer JSON with a code and a
 * message. The router answers plain text, for example for an id that is not
 * a UUID: then the message is that text, or the status when the body is empty
 * or an HTML page.
 */
async function readErrorResponse(response: Response): Promise<ApiError> {
  const text = (await response.text().catch(() => '')).trim();
  const body = parseErrorBody(text);
  if (body) {
    return new ApiError(
      response.status,
      body.code || 'error',
      body.message || 'Request failed',
      body.detail ?? body.gate
    );
  }

  const isHtml = response.headers.get('Content-Type')?.includes('text/html') ?? false;
  if (!text || isHtml) {
    const status = `HTTP ${response.status} ${response.statusText}`.trim();
    return new ApiError(response.status, 'error', status);
  }
  const message =
    text.length > MAX_ERROR_TEXT_LENGTH ? `${text.slice(0, MAX_ERROR_TEXT_LENGTH)}…` : text;
  return new ApiError(response.status, 'error', message);
}

function parseErrorBody(text: string): ErrorBody | null {
  try {
    const value: unknown = JSON.parse(text);
    return typeof value === 'object' && value !== null ? (value as ErrorBody) : null;
  } catch {
    return null;
  }
}

function buildRequestUrl(path: string): URL {
  const url = new URL(path, window.location.origin);
  // A path such as //host/x resolves to another origin, and the request would
  // carry the access token there.
  if (url.origin !== window.location.origin) {
    throw new Error(`API path leaves this origin: ${path}`);
  }
  // The project list is not scoped to a project, and the project_id of a
  // deleted project would make it fail.
  const scoped =
    (url.pathname.startsWith('/api/') && url.pathname !== '/api/projects') ||
    url.pathname.startsWith('/v1/engine/') ||
    url.pathname.startsWith('/v1/runs') ||
    url.pathname.startsWith('/v1/gates');
  const pageProjectId = getProjectIdFromSearchParams(
    new URLSearchParams(window.location.search)
  );

  if (scoped && pageProjectId && !url.searchParams.has('project_id')) {
    url.searchParams.set('project_id', pageProjectId);
  }

  return url;
}

/**
 * Trace types from the API.
 */
export type JsonValue =
  | string
  | number
  | boolean
  | null
  | JsonValue[]
  | { [key: string]: JsonValue };

export type EngineProjectionState =
  | 'up_to_date'
  | 'catching_up'
  | 'summary_only'
  | 'journal_expired';

export type EngineRunStatus =
  | 'QUEUED'
  | 'RUNNING'
  | 'WAITING'
  | 'SUSPENDED'
  | 'QUARANTINED'
  | 'COMPLETED'
  | 'FAILED'
  | 'CANCELLED'
  | 'TERMINATED'
  | 'CONTINUED_AS_NEW';

export type EngineRepairReason =
  | 'already_up_to_date'
  | 'history_expired'
  | 'no_events_to_project'
  | 'repair_requested'
  | 'already_catching_up';

export type EngineProjectionBackfillAction =
  | 'would_repair'
  | 'repair_requested'
  | 'skipped';

export type EnginePurgeMode = 'projection_only' | 'full';

export interface EngineDefinition {
  definition_name: string;
  definition_version: string;
  enabled: boolean;
  live: boolean;
  runtime_published_at: string;
  published_at: string;
}

export interface EngineDefinitionListResponse {
  definitions: EngineDefinition[];
}

export interface EngineWorkerHealth {
  id: string;
  last_claim_at: string;
  active_leases: number;
  expired_leases: number;
  status: 'active' | 'stale';
}

export interface EngineHealthResponse {
  generated_at: string;
  projector: {
    lag_rows: number;
    runs_catching_up: number;
  };
  queues: {
    runs_ready: number;
    activity_tasks_pending: number;
    inbox_pending: number;
  };
  workers: EngineWorkerHealth[];
  retention: {
    summary_only_runs: number;
    journal_expired_runs: number;
  };
}

export interface EngineTraceInfo {
  run_id: string;
  definition_name: string;
  definition_version: string;
  projection_state: EngineProjectionState;
  instance_key?: string;
  status?: EngineRunStatus;
  wait_state?: EngineWaitState;
  pending_work?: EnginePendingWork;
  updated_at?: string;
  parent_run_id?: string;
  root_run_id?: string;
  child_key?: string;
  child_depth?: number;
}

export interface EngineWaitState {
  kind?: string;
  activity_key?: string;
  activity_type?: string;
  child_key?: string;
  due_at?: string;
  signal_name?: string;
  timer_key?: string;
  [key: string]: unknown;
}

export interface EnginePendingWork {
  pending_activity_tasks: number;
  pending_inbox_items: number;
}

export interface EnginePendingActivityItem {
  task_id: string;
  activity_key: string;
  activity_type: string;
  status: string;
  available_at: string;
  attempt_count: number;
  execution_target: 'local' | 'remote';
  claimed_by?: string | null;
}

export interface EnginePendingTimerItem {
  inbox_id: string;
  timer_key: string;
  status: string;
  available_at: string;
}

export interface EnginePendingSignalItem {
  inbox_id: string;
  signal_name: string;
  status: string;
  available_at: string;
}

export interface EnginePendingWorkResponse {
  run_id: string;
  current_wait: EngineWaitState | null;
  activities: EnginePendingActivityItem[];
  timers: EnginePendingTimerItem[];
  signals: EnginePendingSignalItem[];
  pending_activity_tasks: number;
  pending_inbox_items: number;
}

export interface EngineFailureSummary {
  error_code: string;
  error_message: string;
  status: string;
}

export interface EngineRunSummary {
  run_id: string;
  instance_key: string;
  continued_from_run_id?: string;
  continued_to_run_id?: string;
  continued_from_trace_id?: string;
  continued_to_trace_id?: string;
  definition_name: string;
  definition_version: string;
  projection_state: EngineProjectionState;
  parent_run_id?: string;
  root_run_id?: string;
  child_key?: string;
  child_depth?: number;
  status: EngineRunStatus;
  created_at: string;
  updated_at: string;
  completed_at?: string;
  custom_status?: Record<string, unknown>;
  pending_work: EnginePendingWork;
  result?: JsonValue;
  failure?: EngineFailureSummary;
  wait_state?: EngineWaitState;
}

export interface EngineRunResponse extends EngineRunSummary {
  instance_id: string;
}

export interface EngineInstanceResponse {
  instance_id: string;
  instance_key: string;
  definition_name: string;
  status: string;
  current_run: EngineRunSummary;
}

export interface EngineStartRunRequest {
  instance_key: string;
  definition_name: string;
  definition_version: string;
  request_key: string;
  input?: JsonValue;
}

export interface EngineStartRunResponse {
  run_id: string;
  instance_key: string;
  trace_id: string;
}

export interface EngineRunResultResponse {
  run_id: string;
  continued_from_run_id?: string;
  continued_to_run_id?: string;
  continued_from_trace_id?: string;
  continued_to_trace_id?: string;
  status: EngineRunStatus;
  result: JsonValue | null;
  failure?: EngineFailureSummary;
}

export interface EngineHistoryEvent {
  id: number;
  sequence_no: number;
  event_type: string;
  payload?: Record<string, unknown>;
  created_at: string;
}

export interface EngineRunHistoryResponse {
  events: EngineHistoryEvent[];
  has_more: boolean;
  next_after?: number;
  expired?: boolean;
}

export interface EngineControlResponse {
  run_id: string;
  instance_key: string;
  accepted: boolean;
  wake_applied: boolean;
}

export interface EngineSignalRunRequest {
  signal_name: string;
  payload?: JsonValue;
}

export interface EnginePurgeResponse {
  run_id: string;
  mode: EnginePurgeMode;
  projection_state: EngineProjectionState;
  deleted: boolean;
}

export interface EngineRepairResponse {
  run_id: string;
  accepted: boolean;
  reason: EngineRepairReason;
  projection_state: EngineProjectionState;
}

export interface EngineProjectionBackfillRequest {
  dry_run: boolean;
  limit?: number;
  older_than?: string;
  engine_instance_key?: string;
  engine_definition_name?: string;
  engine_run_status?: EngineRunStatus;
  engine_projection_state?: EngineProjectionState;
}

export interface EngineProjectionBackfillRunResult {
  run_id: string;
  trace_id: string;
  projection_state: EngineProjectionState;
  action: EngineProjectionBackfillAction;
  reason?: EngineRepairReason;
}

export interface EngineProjectionBackfillResponse {
  dry_run: boolean;
  limit: number;
  eligible_count: number;
  repair_requested_count: number;
  skipped_count: number;
  results: EngineProjectionBackfillRunResult[];
}

export interface Trace {
  id: string;
  session_id?: string;
  session_external_id?: string;
  name: string;
  status: 'RUNNING' | 'COMPLETED' | 'FAILED';
  started_at: string;
  ended_at?: string;
  total_tokens_in?: number;
  total_tokens_out?: number;
  total_cost_usd?: number;
  error_count?: number;
  metadata?: Record<string, unknown>;
  /** For a trace that is still running: the status of its engine v2 run (`Run`), if it has one. */
  run_status?: Run['status'];
  engine?: EngineTraceInfo;
}

export interface TraceDetail extends Trace {
  trace_id?: string;
  user_id?: string;
  tags?: string[];
  environment?: string;
  release?: string;
  input?: JsonValue;
  input_truncated?: boolean;
  input_original_size_bytes?: number;
  input_truncation_reason?: string;
  output?: JsonValue;
  output_truncated?: boolean;
  output_original_size_bytes?: number;
  output_truncation_reason?: string;
  engine?: EngineRunSummary;
  /** The engine v2 run (`Run`) whose trace this is. */
  run_id?: string;
}

export interface TraceList {
  traces: Trace[];
  total: number;
}

/** A span's ingest type in upper case; the default type is CUSTOM. */
export type SpanKind =
  | 'LLM'
  | 'TOOL'
  | 'CHAIN'
  | 'AGENT'
  | 'RETRIEVAL'
  | 'EMBEDDING'
  | 'GENERATION'
  | 'EVALUATOR'
  | 'GUARDRAIL'
  | 'CUSTOM';

export interface Span {
  id: string;
  trace_id: string;
  span_id: string; // External span ID for tree building
  parent_span_id?: string;
  name: string;
  kind: SpanKind;
  status: 'SCHEDULED' | 'STARTED' | 'COMPLETED' | 'FAILED';
  started_at: string;
  ended_at?: string;
  tokens_in?: number;
  tokens_out?: number;
  cost_usd?: number;
  latency_ms?: number;
  error_message?: string;
  model?: string;
  provider?: string;
  has_input: boolean;
  input_truncated?: boolean;
  input_original_size_bytes?: number;
  input_truncation_reason?: string;
  has_output: boolean;
  output_truncated?: boolean;
  output_original_size_bytes?: number;
  output_truncation_reason?: string;
}

/** One span's payloads, loaded on demand; the span list omits them. */
export interface SpanPayload {
  input?: JsonValue;
  output?: JsonValue;
  metadata?: Record<string, unknown>;
}

export type SpanWithPayload = Span & SpanPayload;

export interface SpanList {
  spans: Span[];
}

export type TimelineTraceStatus = Trace['status'];

export interface TimelineEvent {
  id: string;
  trace_id: string;
  span_id?: string;
  span_name?: string;
  event_type:
    | 'log'
    | 'error'
    | 'exception'
    | 'message'
    | 'metric'
    | 'custom'
    | 'state_change'
    | 'decision'
    | 'effect'
    | 'wait'
    | 'snapshot_marker'
    | 'span_started'
    | 'span_completed'
    | 'span_failed';
  timestamp: string;
  source: 'explicit' | 'synthetic';
  level?: 'debug' | 'info' | 'warning' | 'error';
  sequence?: number;
  message?: string;
  payload?: Record<string, unknown>;
}

export interface TimelineResponse {
  engine?: {
    projection_state: EngineProjectionState;
  };
  events: TimelineEvent[];
  trace_status: TimelineTraceStatus;
  has_more: boolean;
  next_cursor?: string;
  poll_cursor?: string;
}

export interface Session {
  id: string;
  external_id: string;
  name?: string;
  user_id?: string;
  trace_count?: number;
  metadata?: Record<string, unknown>;
  created_at: string;
}

export interface SessionList {
  sessions: Session[];
  total: number;
}

export interface SessionNarrativeLineage {
  type: 'explicit' | 'inferred' | 'unlinked';
  parent_trace_id?: string;
  trigger_span_id?: string;
  link_kind?: string;
}

export interface SessionNarrativeSummary {
  total_trace_count: number;
  returned_trace_count: number;
  truncated: boolean;
  running_trace_count: number;
  completed_trace_count: number;
  failed_trace_count: number;
  total_cost_usd: number;
  total_tokens_in: number;
  total_tokens_out: number;
  started_at: string | null;
  last_activity_at: string | null;
  explicit_link_count: number;
  inferred_link_count: number;
  unlinked_trace_count: number;
}

export interface SessionNarrativeTrace {
  id: string;
  trace_id: string;
  name: string;
  status: 'RUNNING' | 'COMPLETED' | 'FAILED';
  user_id?: string;
  started_at: string;
  ended_at?: string;
  duration_ms?: number;
  error_count?: number;
  total_cost_usd?: number;
  total_tokens_in?: number;
  total_tokens_out?: number;
  latest_activity_at: string;
  semantic_events: TimelineEvent[];
  lineage: SessionNarrativeLineage;
}

export interface SessionNarrative {
  summary: SessionNarrativeSummary;
  traces: SessionNarrativeTrace[];
}

export interface CompareTraceHeader {
  id: string;
  trace_id: string;
  name: string;
  status: 'RUNNING' | 'COMPLETED' | 'FAILED';
  engine?: EngineTraceInfo;
  user_id?: string;
  started_at: string;
  ended_at?: string;
  duration_ms?: number;
  error_count?: number;
  total_cost_usd?: number;
  total_tokens_in?: number;
  total_tokens_out?: number;
}

export interface CompareSessionHeader {
  id: string;
  external_id: string;
  name?: string;
}

export interface CompareSummary {
  total_spans_baseline: number;
  total_spans_candidate: number;
  matched_spans: number;
  unmatched_baseline_spans: number;
  unmatched_candidate_spans: number;
  heuristic_matches: number;
  duration_delta_ms: number;
  tokens_in_delta: number;
  tokens_out_delta: number;
  cost_delta_usd: number;
  total_semantic_baseline: number;
  total_semantic_candidate: number;
}

export interface CompareSpanSummary {
  id: string;
  span_id: string;
  parent_span_id?: string;
  name: string;
  kind: SpanKind;
  status: 'SCHEDULED' | 'STARTED' | 'COMPLETED' | 'FAILED';
  started_at: string;
  ended_at?: string;
  tokens_in?: number;
  tokens_out?: number;
  cost_usd?: number;
  latency_ms?: number;
  error_message?: string;
  model?: string;
}

export interface CompareSemanticSummary {
  id: string;
  span_id?: string;
  span_name?: string;
  event_type: 'decision' | 'effect' | 'wait';
  timestamp: string;
  message?: string;
  payload?: Record<string, unknown>;
}

export interface SemanticDiffGroup {
  event_type: 'decision' | 'effect' | 'wait';
  diff_status: 'unchanged' | 'changed' | 'baseline_only' | 'candidate_only';
  match_source?: 'stable_id' | 'heuristic';
  match_reason?: string;
  changed_fields: string[];
  baseline_event: CompareSemanticSummary | null;
  candidate_event: CompareSemanticSummary | null;
}

export interface SpanDiffRow {
  diff_status: 'unchanged' | 'changed' | 'baseline_only' | 'candidate_only';
  match_source?: 'stable_id' | 'heuristic';
  match_reason?: string;
  changed_fields: string[];
  baseline_span: CompareSpanSummary | null;
  candidate_span: CompareSpanSummary | null;
  semantic_groups: SemanticDiffGroup[];
  depth: number;
}

export interface SessionCompareResponse {
  session: CompareSessionHeader;
  baseline: CompareTraceHeader;
  candidate: CompareTraceHeader;
  summary: CompareSummary;
  span_diffs: SpanDiffRow[];
}

export async function fetchProjects(): Promise<ProjectList> {
  return fetchAPI<ProjectList>('/api/projects');
}

/**
 * Fetch traces with filters and pagination.
 */
export async function fetchTraces(params: FetchTracesParams = {}): Promise<TraceList> {
  const query = buildCanonicalQueryString(params);
  const path = query ? `/api/traces?${query}` : '/api/traces';
  return fetchAPI<TraceList>(path);
}

/**
 * Fetch a single trace by ID.
 */
export async function fetchTrace(
  id: string,
  projectId?: string
): Promise<TraceDetail> {
  const params = new URLSearchParams();
  if (projectId) {
    params.set('project_id', projectId);
  }
  const query = params.size > 0 ? `?${params.toString()}` : '';
  return fetchExactAPI<TraceDetail>(`/api/traces/${id}${query}`);
}

/**
 * Fetch spans for a trace.
 */
export async function fetchSpans(
  traceId: string,
  projectId?: string
): Promise<SpanList> {
  const params = new URLSearchParams();
  if (projectId) {
    params.set('project_id', projectId);
  }
  const query = params.size > 0 ? `?${params.toString()}` : '';
  return fetchAPI<SpanList>(`/api/traces/${traceId}/spans${query}`);
}

/**
 * Fetch the input, output, and metadata payloads of one span.
 */
export async function fetchSpanPayload(
  traceId: string,
  spanUuid: string,
  projectId?: string
): Promise<SpanPayload> {
  const params = new URLSearchParams();
  if (projectId) {
    params.set('project_id', projectId);
  }
  const query = params.size > 0 ? `?${params.toString()}` : '';
  return fetchExactAPI<SpanPayload>(`/api/traces/${traceId}/spans/${spanUuid}/payload${query}`);
}

export interface FetchTimelineEventsOptions {
  project_id?: string;
  after?: string;
  limit?: number;
}

/**
 * Fetch timeline events for a trace.
 */
export async function fetchTimelineEvents(
  traceId: string,
  options: FetchTimelineEventsOptions = {}
): Promise<TimelineResponse> {
  const params = new URLSearchParams();

  if (options.project_id) {
    params.set('project_id', options.project_id);
  }
  if (options.after) {
    params.set('after', options.after);
  }
  if (options.limit !== undefined) {
    params.set('limit', String(options.limit));
  }

  const query = params.size > 0 ? `?${params.toString()}` : '';
  return fetchAPI<TimelineResponse>(`/api/traces/${traceId}/events${query}`);
}

/**
 * Fetch sessions with filters and pagination.
 */
export async function fetchSessions(
  params: FetchSessionsParams = {}
): Promise<SessionList> {
  const query = buildSessionsQueryString(params);
  const path = query ? `/api/sessions?${query}` : '/api/sessions';
  return fetchAPI<SessionList>(path);
}

/**
 * Fetch a single session by ID.
 */
export async function fetchSession(
  id: string,
  projectId?: string
): Promise<Session> {
  const params = new URLSearchParams();
  if (projectId) {
    params.set('project_id', projectId);
  }
  const query = params.size > 0 ? `?${params.toString()}` : '';
  return fetchAPI<Session>(`/api/sessions/${id}${query}`);
}

/**
 * Fetch a session narrative by session ID.
 */
export async function fetchSessionNarrative(
  id: string,
  projectId?: string
): Promise<SessionNarrative> {
  const params = new URLSearchParams();
  if (projectId) {
    params.set('project_id', projectId);
  }
  const query = params.size > 0 ? `?${params.toString()}` : '';
  return fetchAPI<SessionNarrative>(`/api/sessions/${id}/narrative${query}`);
}

export async function fetchSessionComparison(
  sessionId: string,
  baselineTraceId: string,
  candidateTraceId: string,
  projectId?: string
): Promise<SessionCompareResponse> {
  const params = new URLSearchParams({
    baseline_trace_id: baselineTraceId,
    candidate_trace_id: candidateTraceId,
  });
  if (projectId) {
    params.set('project_id', projectId);
  }

  return fetchAPI<SessionCompareResponse>(`/api/sessions/${sessionId}/compare?${params.toString()}`);
}

function withJsonBody(body?: unknown): RequestInit {
  if (body === undefined) {
    return { method: 'POST' };
  }

  return {
    method: 'POST',
    body: compactJson(body),
  };
}

export async function signalEngineRun(
  runId: string,
  request: EngineSignalRunRequest
): Promise<EngineControlResponse> {
  return fetchAPI<EngineControlResponse>(
    `/v1/engine/runs/${runId}/signal`,
    withJsonBody(request)
  );
}

export async function cancelEngineRun(runId: string): Promise<EngineControlResponse> {
  return fetchAPI<EngineControlResponse>(
    `/v1/engine/runs/${runId}/cancel`,
    withJsonBody()
  );
}

export async function suspendEngineRun(runId: string): Promise<EngineRunResponse> {
  return fetchAPI<EngineRunResponse>(
    `/v1/engine/runs/${runId}/suspend`,
    withJsonBody()
  );
}

export async function resumeEngineRun(runId: string): Promise<EngineRunResponse> {
  return fetchAPI<EngineRunResponse>(
    `/v1/engine/runs/${runId}/resume`,
    withJsonBody()
  );
}

export async function terminateEngineRun(runId: string): Promise<EngineRunResultResponse> {
  return fetchAPI<EngineRunResultResponse>(
    `/v1/engine/runs/${runId}/terminate`,
    withJsonBody()
  );
}

export async function purgeEngineRun(
  runId: string,
  mode: EnginePurgeMode
): Promise<EnginePurgeResponse> {
  return fetchAPI<EnginePurgeResponse>(
    `/v1/engine/runs/${runId}/purge`,
    withJsonBody({ mode })
  );
}

export async function repairEngineRun(runId: string): Promise<EngineRepairResponse> {
  return fetchAPI<EngineRepairResponse>(
    `/v1/engine/runs/${runId}/repair`,
    withJsonBody()
  );
}

export async function fetchEnginePendingWork(
  runId: string
): Promise<EnginePendingWorkResponse> {
  return fetchAPI<EnginePendingWorkResponse>(`/v1/engine/runs/${runId}/pending-work`);
}

export async function fetchEngineInstance(
  instanceKey: string
): Promise<EngineInstanceResponse> {
  return fetchAPI<EngineInstanceResponse>(
    `/v1/engine/instances/${encodeURIComponent(instanceKey)}`
  );
}

export async function listEngineDefinitions(): Promise<EngineDefinitionListResponse> {
  return fetchAPI<EngineDefinitionListResponse>('/v1/engine/definitions');
}

export async function fetchEngineHealth(): Promise<EngineHealthResponse> {
  return fetchAPI<EngineHealthResponse>('/v1/engine/health');
}

export async function startEngineRun(
  request: EngineStartRunRequest
): Promise<EngineStartRunResponse> {
  return fetchAPI<EngineStartRunResponse>(
    '/v1/engine/runs',
    withJsonBody(request)
  );
}

export async function fetchEngineRunHistory(
  runId: string,
  options: { after?: number; limit?: number } = {}
): Promise<EngineRunHistoryResponse> {
  const params = new URLSearchParams();
  if (options.after !== undefined) {
    params.set('after', String(options.after));
  }
  if (options.limit !== undefined) {
    params.set('limit', String(options.limit));
  }
  const query = params.size > 0 ? `?${params.toString()}` : '';
  return fetchAPI<EngineRunHistoryResponse>(
    `/v1/engine/runs/${runId}/history${query}`
  );
}

export async function fetchEngineRunResult(
  runId: string
): Promise<EngineRunResultResponse> {
  return fetchAPI<EngineRunResultResponse>(`/v1/engine/runs/${runId}/result`);
}

export async function backfillEngineProjections(
  request: EngineProjectionBackfillRequest
): Promise<EngineProjectionBackfillResponse> {
  return fetchAPI<EngineProjectionBackfillResponse>(
    '/v1/engine/projections/backfill',
    withJsonBody(request)
  );
}

export type Run = components['schemas']['Run'];
export type RunDetail = components['schemas']['RunDetail'];
export type RunList = components['schemas']['RunList'];
export type RunStatus = components['schemas']['RunStatus'];
export type RunStep = components['schemas']['RunStep'];
export type PayloadRef = components['schemas']['PayloadRef'];

/** One page of the engine v2 runs of the page's project, newest first. */
export async function fetchRuns(params: {
  status?: RunStatus;
  /** The exact name of the runs. */
  name?: string;
  /** Keeps the forks and replay runs of this run. */
  sourceRunId?: string;
  /** Leaves out the output, launch, overrides and tool catalog of each run. */
  metadataOnly?: boolean;
  limit: number;
  offset: number;
}): Promise<RunList> {
  const query = new URLSearchParams({
    limit: String(params.limit),
    offset: String(params.offset),
    ...(params.status ? { status: params.status } : {}),
    ...(params.name !== undefined ? { name: params.name } : {}),
    ...(params.sourceRunId ? { source_run_id: params.sourceRunId } : {}),
    ...(params.metadataOnly ? { metadata_only: 'true' } : {}),
  });
  return fetchAPI<RunList>(`/v1/runs?${query}`);
}

/**
 * An engine v2 run with its steps in seq order, without the values of its arguments and
 * results: pages poll it, and all values together can be many megabytes.
 */
export async function fetchRun(runId: string): Promise<RunDetail> {
  return fetchAPI<RunDetail>(`/v1/runs/${encodeURIComponent(runId)}?include_values=false`);
}

/** fetchAPI for an answer with recorded values: a large integer in it is a bigint. */
async function fetchExactAPI<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await requestAPI(path, init);
  return parseExactJson(await response.text()) as T;
}

/** One step of a run, with its values. */
export async function fetchRunStep(runId: string, seq: number): Promise<RunStep> {
  return fetchExactAPI<RunStep>(`/v1/runs/${encodeURIComponent(runId)}/steps/${seq}`);
}

/** A gate, with the arguments of its call. */
export async function fetchGate(gateId: string): Promise<Gate> {
  return fetchExactAPI<Gate>(`/v1/gates/${encodeURIComponent(gateId)}`);
}

/** The full value of a payload that the engine's journal stores by hash. */
export async function fetchJournalPayload(sha256: string): Promise<unknown> {
  return fetchExactAPI<unknown>(`/v1/payloads/${encodeURIComponent(sha256)}`);
}

export type ForkRunRequest = components['schemas']['ForkRunRequest'];
export type ForkRunResponse = components['schemas']['ForkRunResponse'];
export type Gate = components['schemas']['Gate'];
export type GateKind = components['schemas']['GateKind'];
export type GateVerdict = components['schemas']['GateVerdict'];
export type GateScope = components['schemas']['GateScope'];
export type GateDecision = components['schemas']['GateDecision'];
export type GateDecisionRequest = components['schemas']['GateDecisionRequest'];

/** Arms a replay run of the run (a fork). It does not start the agent: see launch_command. */
export async function forkRun(runId: string, request: ForkRunRequest): Promise<ForkRunResponse> {
  return fetchAPI<ForkRunResponse>(
    `/v1/runs/${encodeURIComponent(runId)}/fork`,
    withJsonBody(request)
  );
}

/** "Go live": the replay run drops the rest of its replay set. */
export async function releaseRun(runId: string): Promise<Run> {
  return fetchAPI<Run>(`/v1/runs/${encodeURIComponent(runId)}/release`, withJsonBody());
}

export type GateList = components['schemas']['GateList'];

/** The pending gates of the page's project with their arguments, the first to expire first. */
export async function fetchPendingGates(limit: number): Promise<GateList> {
  return fetchExactAPI<GateList>(`/v1/gates?status=pending&order=expiry&limit=${limit}`);
}

/** How many gates of the page's project wait for a decision. It does not start the engine. */
export async function fetchPendingGateCount(): Promise<number> {
  const { count } = await fetchAPI<components['schemas']['GateCount']>(
    '/v1/gates/count?status=pending'
  );
  return count;
}

/**
 * The gate as the server has it, when it refused a decision because the gate has one, expired
 * or was cancelled. Undefined for each other error.
 */
export function closedGateOf(error: unknown): Gate | undefined {
  return error instanceof ApiError && (error.code === 'gate_decided' || error.code === 'gate_closed')
    ? (error.detail as Gate | undefined)
    : undefined;
}

/** Records a decision on a gate. The same decision_id again changes nothing. */
export async function decideGate(gateId: string, request: GateDecisionRequest): Promise<Gate> {
  return fetchAPI<Gate>(
    `/v1/gates/${encodeURIComponent(gateId)}/decision`,
    withJsonBody(request)
  );
}

export type UndoPlan = components['schemas']['UndoPlan'];
export type UndoPlanItem = components['schemas']['UndoPlanItem'];
export type UndoRequest = components['schemas']['UndoRequest'];
export type UndoDoneRequest = components['schemas']['UndoDoneRequest'];

/** The undo plan of the run: the one in progress, or the last one. */
export async function fetchUndoPlan(runId: string): Promise<UndoPlan> {
  return fetchExactAPI<UndoPlan>(`/v1/runs/${encodeURIComponent(runId)}/undo`);
}

/**
 * Plans the undo of steps of the run, or with dry_run only says what it would do. The same request
 * again changes nothing.
 */
export async function undoRun(
  runId: string,
  request: Partial<UndoRequest>
): Promise<UndoPlan> {
  return fetchExactAPI<UndoPlan>(
    `/v1/runs/${encodeURIComponent(runId)}/undo`,
    withJsonBody(request)
  );
}

/** Says that the user undid the step by hand, skips it, or runs its failed undo again. */
export async function settleUndo(
  runId: string,
  seq: number,
  request: UndoDoneRequest
): Promise<UndoPlan> {
  return fetchExactAPI<UndoPlan>(
    `/v1/runs/${encodeURIComponent(runId)}/undo/${seq}:done`,
    withJsonBody(request)
  );
}

export type PolicyWarning = components['schemas']['PolicyWarning'];
export type PolicyProblem = components['schemas']['PolicyProblem'];
export type PolicyVerdict = components['schemas']['PolicyVerdict'];
export type PolicyTestResponse = components['schemas']['PolicyTestResponse'];

/** The active policy. Its document is a text, because a parsed one loses digits of large numbers. */
export interface ActivePolicy {
  /** 0 when no policy is stored. Then the text is the built-in default. */
  version: number;
  createdAt?: string;
  text: string;
  warnings: PolicyWarning[];
}

async function readActivePolicy(response: Response): Promise<ActivePolicy> {
  const body = await response.text();
  const policy = JSON.parse(body) as components['schemas']['Policy'];
  const doc = readRawJson(body).places.get('doc');
  return {
    version: policy.version,
    createdAt: policy.created_at,
    text: doc ? readRawJson(body.slice(doc.valueStart, doc.end)).formatted : '',
    warnings: policy.warnings ?? [],
  };
}

export async function fetchPolicy(): Promise<ActivePolicy> {
  return readActivePolicy(await requestAPI('/v1/policy'));
}

/** Stores the text, which must be JSON, as the next version. It goes out as the user wrote it. */
export async function putPolicy(request: {
  baseVersion: number;
  text: string;
}): Promise<ActivePolicy> {
  return readActivePolicy(
    await requestAPI('/v1/policy', {
      method: 'PUT',
      body: `{"base_version":${request.baseVersion},"doc":${request.text}}`,
    })
  );
}

/** What the active policy says about a call. argsText must be JSON, and goes out as it is. */
export async function testPolicy(call: {
  server: string;
  tool: string;
  argsText: string;
  readOnlyHint: boolean;
}): Promise<PolicyTestResponse> {
  const named = JSON.stringify({
    server: call.server,
    tool: call.tool,
    read_only_hint: call.readOnlyHint,
  });
  return fetchAPI<PolicyTestResponse>('/v1/policy:test', {
    method: 'POST',
    body: `${named.slice(0, -1)},"args":${call.argsText}}`,
  });
}

export type AISettings = components['schemas']['AISettings'];
export type AISettingsUpdate = components['schemas']['AISettingsUpdate'];
export type AICapabilities = components['schemas']['AICapabilities'];
export type AISettingsTest = components['schemas']['AISettingsTest'];

/** The AI settings of the page's project. A server without AI answers 404. */
export async function fetchAISettings(): Promise<AISettings> {
  return fetchAPI<AISettings>('/api/ai/settings');
}

/** Changes the fields that update names. The API key goes in the body only. */
export async function updateAISettings(update: AISettingsUpdate): Promise<AISettings> {
  return fetchAPI<AISettings>('/api/ai/settings', {
    method: 'PUT',
    body: JSON.stringify(update),
  });
}

/** Sends one small request to each configured model and returns what it can do. */
export async function testAISettings(): Promise<AISettingsTest> {
  return fetchAPI<AISettingsTest>('/api/ai/settings/test', withJsonBody());
}

export type AIProviders = components['schemas']['AIProviders'];
export type AIProviderKey = components['schemas']['AIProviderKey'];
export type AIProviderKeyUpdate = components['schemas']['AIProviderKeyUpdate'];

/** The model providers and the state of their API keys, without a read of the OS keychain. */
export async function fetchAIProviders(): Promise<AIProviders> {
  return fetchAPI<AIProviders>('/api/ai/providers');
}

/** Compares the list of keys with the OS keychain, which can ask the user for access. */
export async function checkAIProviders(): Promise<AIProviders> {
  return fetchAPI<AIProviders>('/api/ai/providers/check', withJsonBody());
}

/** Stores the API key of one provider; an empty one deletes it. The key goes in the body only. */
export async function setAIProviderKey(
  provider: string,
  update: AIProviderKeyUpdate
): Promise<AIProviders> {
  return fetchAPI<AIProviders>(`/api/ai/providers/${encodeURIComponent(provider)}/key`, {
    method: 'PUT',
    body: JSON.stringify(update),
  });
}

/**
 * Starts to sign in with an account of a provider. The answer has the page to open, and
 * fetchAIProviders tells when the sign-in is done.
 */
export async function startAISignIn(
  provider: string,
  newAccount: boolean
): Promise<components['schemas']['AISignInStart']> {
  const query = newAccount ? '?new_account=true' : '';
  return fetchAPI(
    `/api/ai/providers/${encodeURIComponent(provider)}/sign-in${query}`,
    withJsonBody()
  );
}

export async function cancelAISignIn(provider: string): Promise<AIProviders> {
  return fetchAPI(`/api/ai/providers/${encodeURIComponent(provider)}/sign-in`, { method: 'DELETE' });
}

export async function signOutAIProvider(
  provider: string
): Promise<components['schemas']['AISignOut']> {
  return fetchAPI(`/api/ai/providers/${encodeURIComponent(provider)}/sign-out`, withJsonBody());
}

/** Makes the server ask the provider for the models that the plan of the user has. */
export async function fetchPlanModels(
  provider: string
): Promise<components['schemas']['AIPlanModels']> {
  return fetchAPI(`/api/ai/providers/${encodeURIComponent(provider)}/models`, withJsonBody());
}

export type SemanticSettings = components['schemas']['AISemanticSettings'];
export type SemanticSettingsUpdate = components['schemas']['AISemanticSettingsUpdate'];

/** The settings of the semantic search, with the index of the page's project. */
export async function fetchSemanticSettings(): Promise<SemanticSettings> {
  return fetchAPI<SemanticSettings>('/api/ai/semantic');
}

/** Changes the fields that update names. The API key goes in the body only. */
export async function updateSemanticSettings(
  update: SemanticSettingsUpdate
): Promise<SemanticSettings> {
  return fetchAPI<SemanticSettings>('/api/ai/semantic', {
    method: 'PUT',
    body: JSON.stringify(update),
  });
}

/** Deletes the semantic index of the page's project. */
export async function deleteSemanticIndex(): Promise<SemanticSettings> {
  return fetchAPI<SemanticSettings>('/api/ai/semantic/index', { method: 'DELETE' });
}

export type AIEntity = components['schemas']['AIEntity'];
export type AIRun = components['schemas']['AIRun'];
export type AIRunContext = components['schemas']['AIRunContext'];
export type AIRunEvent = components['schemas']['AIRunEvent'];
export type AIRunRequest = components['schemas']['AIRunRequest'];
export type AIRunFilters = components['schemas']['AIRunFilters'];
export type AIRunMode = components['schemas']['AIRunMode'];
export type AIThread = components['schemas']['AIThread'];
export type AIThreadDetail = components['schemas']['AIThreadDetail'];

/** What a thread is about: a trace, a session or an engine run. */
export interface AIScope {
  kind: components['schemas']['AIScopeKind'];
  /** The trace, session or engine run. A chat about the project has none. */
  id?: string;
}

export interface ServerHealth {
  status: string;
  version: string;
  /** Whether the server has the /api/ai routes. */
  ai: boolean;
}

export async function fetchServerHealth(): Promise<ServerHealth> {
  return fetchAPI<ServerHealth>('/api/health');
}

/** The threads about scope, the last used first. */
export async function fetchAIThreads(scope: AIScope): Promise<AIThread[]> {
  const query = new URLSearchParams({ scope_kind: scope.kind });
  if (scope.id) {
    query.set('scope_id', scope.id);
  }
  const list = await fetchAPI<components['schemas']['AIThreadList']>(`/api/ai/threads?${query}`);
  return list.threads;
}

export async function createAIThread(scope: AIScope): Promise<AIThread> {
  return fetchAPI<AIThread>(
    '/api/ai/threads',
    withJsonBody({ scope_kind: scope.kind, scope_id: scope.id })
  );
}

export async function fetchAIThread(threadId: string, signal: AbortSignal): Promise<AIThreadDetail> {
  return fetchAPI<AIThreadDetail>(`/api/ai/threads/${threadId}`, { signal });
}

/** Deletes a chat with its runs. It stops an active run first. */
export async function deleteAIThread(threadId: string): Promise<void> {
  await requestAPI(`/api/ai/threads/${threadId}`, { method: 'DELETE' });
}

/** What a tool gave the model: seq is that of the tool.finished event. */
export async function fetchAIStepResult(
  runId: string,
  seq: number,
  signal: AbortSignal
): Promise<unknown> {
  const { result } = await fetchAPI<components['schemas']['AIStepResult']>(
    `/api/ai/runs/${runId}/steps/${seq}/result`,
    { signal }
  );
  return result;
}

/** Stops the run. It resolves after the end of the run. */
export async function cancelAIRun(runId: string): Promise<AIRun> {
  return fetchAPI<AIRun>(`/api/ai/runs/${runId}/cancel`, withJsonBody());
}
