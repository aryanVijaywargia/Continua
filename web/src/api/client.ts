/**
 * API client for the Continua API.
 * Sends the project API key as a bearer token on debugger requests.
 */

import {
  buildCanonicalQueryString,
  type FetchTracesParams,
} from '../utils/tracesSearchParams';
import {
  buildSessionsQueryString,
  type FetchSessionsParams,
} from '../utils/sessionsSearchParams';
import { getProjectIdFromSearchParams } from '../utils/projectSearchParams';

const ENGINE_PREVIEW_HEADER = 'X-Continua-Engine-Preview';
const ENGINE_PREVIEW_HEADER_VALUE = '1';
const DEFAULT_API_ORIGIN = 'http://localhost';
const LOCAL_API_KEY_STORAGE_KEY = 'continua_api_key';
const LOCAL_PROJECT_API_KEYS_STORAGE_KEY = 'continua_project_api_keys';
export const LOCAL_API_KEY_CHANGED_EVENT = 'continua:local-api-key-changed';

type AccessTokenProvider = () => Promise<string | null>;
type SelectedProjectIdProvider = () => string | null;
type FetchAPIOptions = RequestInit & {
  allowUnauthenticated?: boolean;
};

let accessTokenProvider: AccessTokenProvider | null = null;
let selectedProjectIdProvider: SelectedProjectIdProvider | null = null;
let legacyTestToken: string | null = null;
let publicDemoModeEnabled = false;
let localApiKeyModeEnabled = false;
let localSingleUserModeEnabled = false;

export type { FetchTracesParams } from '../utils/tracesSearchParams';
export type {
  FetchSessionsParams,
  SessionSortBy,
  SortDirection,
} from '../utils/sessionsSearchParams';

/**
 * Get the stored API key.
 */
export function setAccessTokenProvider(provider: AccessTokenProvider | null): void {
  accessTokenProvider = provider;
}

export function setSelectedProjectIdProvider(
  provider: SelectedProjectIdProvider | null
): void {
  selectedProjectIdProvider = provider;
}

export function setPublicDemoMode(enabled: boolean): void {
  publicDemoModeEnabled = enabled;
}

export function setLocalApiKeyMode(enabled: boolean): void {
  localApiKeyModeEnabled = enabled;
}

/**
 * The console has no sign-in flow: a request without credentials is missing
 * its project API key.
 */
function missingCredentialsError(): ApiError {
  return new ApiError(401, 'api_key_required', 'Project API key required');
}

/**
 * Toggle API-key-free single-user local mode. When active the client must issue
 * requests with no Authorization header and must not demand a stored API key.
 */
export function setLocalSingleUserMode(enabled: boolean): void {
  localSingleUserModeEnabled = enabled;
}

export function isLocalSingleUserMode(): boolean {
  return localSingleUserModeEnabled;
}

export function getApiKey(): string | null {
  if (legacyTestToken) {
    return legacyTestToken;
  }
  if (typeof window === 'undefined') {
    return null;
  }
  return window.localStorage.getItem(LOCAL_API_KEY_STORAGE_KEY);
}

export function setApiKey(key: string): void {
  const trimmedKey = key.trim();
  legacyTestToken = trimmedKey;
  if (typeof window !== 'undefined') {
    window.localStorage.setItem(LOCAL_API_KEY_STORAGE_KEY, trimmedKey);
    window.dispatchEvent(new Event(LOCAL_API_KEY_CHANGED_EVENT));
  }
  setAccessTokenProvider(async () => trimmedKey);
  setLocalApiKeyMode(true);
}

export function clearApiKey(): void {
  legacyTestToken = null;
  if (typeof window !== 'undefined') {
    window.localStorage.removeItem(LOCAL_API_KEY_STORAGE_KEY);
    window.dispatchEvent(new Event(LOCAL_API_KEY_CHANGED_EVENT));
  }
  setAccessTokenProvider(null);
  setLocalApiKeyMode(false);
}

export function rememberProjectApiKey(projectId: string, apiKey: string): void {
  if (typeof window === 'undefined') {
    return;
  }

  const trimmedProjectId = projectId.trim();
  const trimmedApiKey = apiKey.trim();
  if (trimmedProjectId === '' || trimmedApiKey === '') {
    return;
  }

  const knownKeys = getKnownProjectApiKeys();
  knownKeys[trimmedProjectId] = trimmedApiKey;
  window.localStorage.setItem(
    LOCAL_PROJECT_API_KEYS_STORAGE_KEY,
    JSON.stringify(knownKeys)
  );
}

export function getKnownProjectApiKey(projectId: string): string | null {
  return getKnownProjectApiKeys()[projectId] ?? null;
}

export function forgetProjectApiKey(projectId: string): void {
  if (typeof window === 'undefined') {
    return;
  }

  const knownKeys = getKnownProjectApiKeys();
  if (!(projectId in knownKeys)) {
    return;
  }

  delete knownKeys[projectId];
  if (Object.keys(knownKeys).length === 0) {
    window.localStorage.removeItem(LOCAL_PROJECT_API_KEYS_STORAGE_KEY);
    return;
  }

  window.localStorage.setItem(
    LOCAL_PROJECT_API_KEYS_STORAGE_KEY,
    JSON.stringify(knownKeys)
  );
}

export function getFallbackProjectApiKey(excludedApiKey?: string | null): string | null {
  return (
    Object.values(getKnownProjectApiKeys()).find(
      (apiKey) => apiKey !== excludedApiKey
    ) ?? null
  );
}

function getKnownProjectApiKeys(): Record<string, string> {
  if (typeof window === 'undefined') {
    return {};
  }

  const stored = window.localStorage.getItem(LOCAL_PROJECT_API_KEYS_STORAGE_KEY);
  if (!stored) {
    return {};
  }

  try {
    const parsed = JSON.parse(stored) as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return {};
    }

    return Object.fromEntries(
      Object.entries(parsed).filter(
        ([projectId, apiKey]) =>
          projectId.trim() !== '' &&
          typeof apiKey === 'string' &&
          apiKey.trim() !== ''
      )
    ) as Record<string, string>;
  } catch {
    return {};
  }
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
 * stays missing), so only server and network failures are retried.
 */
export function shouldRetryQuery(failureCount: number, error: Error): boolean {
  if (error instanceof ApiError && error.status >= 400 && error.status < 500) {
    return false;
  }
  return failureCount < 3;
}

export function isAuthError(error: unknown): error is ApiError {
  return (
    error instanceof ApiError &&
    (error.status === 401 || error.status === 403)
  );
}

/**
 * Every /v1/engine/* route returns 404 when the server runs with
 * ENGINE_PUBLIC_API_ENABLED off. That is a configuration fact, so callers
 * do not poll it (the default retry policy already skips 4xx answers).
 */
export function isEngineApiDisabled(error: unknown): error is ApiError {
  return error instanceof ApiError && error.status === 404;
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

export interface RuntimeAuthConfig {
  public_demo_enabled?: boolean;
  public_demo_label?: string;
  local_mode_enabled?: boolean;
  console_available?: boolean;
}

export interface Project {
  id: string;
  name: string;
  created_at: string;
  updated_at: string;
}

export interface ProjectList {
  authenticated_project_id?: string;
  projects: Project[];
}

export interface ProjectWithKey extends Project {
  api_key: string;
}

/**
 * Fetch wrapper with bearer-token authentication.
 */
export async function fetchAPI<T>(
  path: string,
  options: FetchAPIOptions = {}
): Promise<T> {
  const { allowUnauthenticated = false, ...requestOptions } = options;
  const requestUrl = buildRequestUrl(path);
  const localApiKey =
    publicDemoModeEnabled || localSingleUserModeEnabled ? null : getApiKey();

  if (
    !allowUnauthenticated &&
    !accessTokenProvider &&
    !localApiKey &&
    !publicDemoModeEnabled &&
    !localSingleUserModeEnabled
  ) {
    throw missingCredentialsError();
  }

  let accessToken: string | null = localApiKey;
  if (accessTokenProvider) {
    try {
      accessToken = await accessTokenProvider();
    } catch (error) {
      throw new ApiError(
        401,
        'token_unavailable',
        error instanceof Error ? error.message : 'Failed to obtain access token'
      );
    }
  }

  const selectedProjectId = requestUrl.searchParams.get('project_id');
  if (localApiKeyModeEnabled && selectedProjectId) {
    accessToken = getKnownProjectApiKey(selectedProjectId) ?? accessToken;
  }

  // Local single-user mode is API-key-free by design: the server scopes the read
  // by project_id, so the request must carry no Authorization header at all.
  if (localSingleUserModeEnabled) {
    accessToken = null;
  }

  if (
    !accessToken &&
    !publicDemoModeEnabled &&
    !localSingleUserModeEnabled &&
    !allowUnauthenticated
  ) {
    throw missingCredentialsError();
  }

  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    ...(requestOptions.headers as Record<string, string> | undefined),
  };
  if (accessToken) {
    headers.Authorization = `Bearer ${accessToken}`;
  }

  const response = await fetch(requestUrl.toString(), {
    ...requestOptions,
    headers,
  });

  if (!response.ok) {
    if (response.status === 404) {
      throw new ApiError(404, 'not_found', 'Resource not found');
    }
    const error = await response
      .json()
      .catch(() => ({ message: 'Unknown error', code: 'error' }));
    if (response.status === 401 || response.status === 403) {
      throw new ApiError(
        response.status,
        error.code || 'auth_error',
        error.message || 'Authentication failed',
        error.detail
      );
    }
    throw new ApiError(
      response.status,
      error.code || 'error',
      error.message || 'Request failed',
      error.detail
    );
  }

  return response.json();
}

function buildRequestUrl(path: string): URL {
  const baseOrigin =
    typeof window === 'undefined' ? DEFAULT_API_ORIGIN : window.location.origin;
  const url = new URL(path, baseOrigin);
  // Until the shell has loaded the project list and selected a project, the
  // page URL's project_id scopes the request, as it scopes the page's queries.
  const selectedProjectId =
    selectedProjectIdProvider?.() ??
    (typeof window === 'undefined'
      ? undefined
      : getProjectIdFromSearchParams(new URLSearchParams(window.location.search)));

  if (
    selectedProjectId &&
    (url.pathname.startsWith('/api/') || url.pathname.startsWith('/v1/engine/')) &&
    !url.searchParams.has('project_id')
  ) {
    url.searchParams.set('project_id', selectedProjectId);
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
  engine?: EngineTraceInfo;
}

export interface TraceDetail extends Trace {
  trace_id?: string;
  user_id?: string;
  tags?: string[];
  environment?: string;
  release?: string;
  input?: JsonValue;
  output?: JsonValue;
  engine?: EngineRunSummary;
}

export interface TraceList {
  traces: Trace[];
  total: number;
}

export interface Span {
  id: string;
  trace_id: string;
  span_id: string; // External span ID for tree building
  parent_span_id?: string;
  name: string;
  kind: 'LLM' | 'TOOL' | 'CHAIN' | 'AGENT' | 'CUSTOM';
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
  kind: 'LLM' | 'TOOL' | 'CHAIN' | 'AGENT' | 'CUSTOM';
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

export async function fetchRuntimeAuthConfig(): Promise<RuntimeAuthConfig> {
  const response = await fetch('/api/auth/config');
  if (!response.ok) {
    const error = await response
      .json()
      .catch(() => ({ message: 'Failed to load auth configuration' }));
    throw new ApiError(
      response.status,
      error.code || 'error',
      error.message || 'Failed to load auth configuration'
    );
  }

  const contentType = response.headers.get('Content-Type') ?? '';
  if (!contentType.toLowerCase().includes('application/json')) {
    return {
      console_available: false,
    };
  }

  return response.json();
}

export async function fetchProjects(): Promise<ProjectList> {
  return fetchAPI<ProjectList>('/api/projects', { allowUnauthenticated: true });
}

async function fetchAPIEmpty(
  path: string,
  options: RequestInit = {}
): Promise<void> {
  const localApiKey =
    publicDemoModeEnabled || localSingleUserModeEnabled ? null : getApiKey();
  let accessToken: string | null = localApiKey;
  if (accessTokenProvider) {
    accessToken = await accessTokenProvider();
  }
  if (localSingleUserModeEnabled) {
    accessToken = null;
  }
  if (!accessToken && !publicDemoModeEnabled && !localSingleUserModeEnabled) {
    throw missingCredentialsError();
  }

  const requestUrl = buildRequestUrl(path);
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    ...(options.headers as Record<string, string> | undefined),
  };
  if (accessToken) {
    headers.Authorization = `Bearer ${accessToken}`;
  }

  const response = await fetch(requestUrl.toString(), {
    ...options,
    headers,
  });

  if (!response.ok) {
    const error = await response
      .json()
      .catch(() => ({ message: 'Unknown error', code: 'error' }));
    throw new ApiError(
      response.status,
      error.code || 'error',
      error.message || 'Request failed',
      error.detail
    );
  }
}

export async function createProject(name: string): Promise<ProjectWithKey> {
  return fetchAPI<ProjectWithKey>('/api/projects', {
    allowUnauthenticated: true,
    method: 'POST',
    body: JSON.stringify({ name }),
  });
}

export async function renameProject(id: string, name: string): Promise<Project> {
  return fetchAPI<Project>(`/api/projects/${id}`, {
    method: 'PATCH',
    body: JSON.stringify({ name }),
  });
}

export async function rotateProjectApiKey(id: string): Promise<ProjectWithKey> {
  return fetchAPI<ProjectWithKey>(`/api/projects/${id}/rotate`, {
    method: 'POST',
  });
}

export async function deleteProject(id: string): Promise<void> {
  await fetchAPIEmpty(`/api/projects/${id}`, { method: 'DELETE' });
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
 * Count engine runs, optionally for one status. `fetchTraces` rounds
 * `limit` up to a page size, so this asks for one row directly.
 */
export async function fetchEngineRunTotal(
  engineRunStatus?: FetchTracesParams['engine_run_status']
): Promise<number> {
  const query = new URLSearchParams({ engine_only: 'true', limit: '1' });
  if (engineRunStatus) {
    query.set('engine_run_status', engineRunStatus);
  }
  const page = await fetchAPI<TraceList>(`/api/traces?${query.toString()}`);
  return page.total;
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
  return fetchAPI<TraceDetail>(`/api/traces/${id}${query}`);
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
  return fetchAPI<SpanPayload>(`/api/traces/${traceId}/spans/${spanUuid}/payload${query}`);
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

function withEnginePreviewHeader(options: RequestInit = {}): RequestInit {
  return {
    ...options,
    headers: {
      [ENGINE_PREVIEW_HEADER]: ENGINE_PREVIEW_HEADER_VALUE,
      ...options.headers,
    },
  };
}

function withJsonBody(body?: unknown): RequestInit {
  if (body === undefined) {
    return { method: 'POST' };
  }

  return {
    method: 'POST',
    body: JSON.stringify(body),
  };
}

export async function signalEngineRun(
  runId: string,
  request: EngineSignalRunRequest
): Promise<EngineControlResponse> {
  return fetchAPI<EngineControlResponse>(
    `/v1/engine/runs/${runId}/signal`,
    withEnginePreviewHeader(withJsonBody(request))
  );
}

export async function cancelEngineRun(runId: string): Promise<EngineControlResponse> {
  return fetchAPI<EngineControlResponse>(
    `/v1/engine/runs/${runId}/cancel`,
    withEnginePreviewHeader(withJsonBody())
  );
}

export async function suspendEngineRun(runId: string): Promise<EngineRunResponse> {
  return fetchAPI<EngineRunResponse>(
    `/v1/engine/runs/${runId}/suspend`,
    withEnginePreviewHeader(withJsonBody())
  );
}

export async function resumeEngineRun(runId: string): Promise<EngineRunResponse> {
  return fetchAPI<EngineRunResponse>(
    `/v1/engine/runs/${runId}/resume`,
    withEnginePreviewHeader(withJsonBody())
  );
}

export async function terminateEngineRun(runId: string): Promise<EngineRunResultResponse> {
  return fetchAPI<EngineRunResultResponse>(
    `/v1/engine/runs/${runId}/terminate`,
    withEnginePreviewHeader(withJsonBody())
  );
}

export async function purgeEngineRun(
  runId: string,
  mode: EnginePurgeMode
): Promise<EnginePurgeResponse> {
  return fetchAPI<EnginePurgeResponse>(
    `/v1/engine/runs/${runId}/purge`,
    withEnginePreviewHeader(withJsonBody({ mode }))
  );
}

export async function repairEngineRun(runId: string): Promise<EngineRepairResponse> {
  return fetchAPI<EngineRepairResponse>(
    `/v1/engine/runs/${runId}/repair`,
    withEnginePreviewHeader(withJsonBody())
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
    withEnginePreviewHeader(withJsonBody(request))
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
    withEnginePreviewHeader(withJsonBody(request))
  );
}
