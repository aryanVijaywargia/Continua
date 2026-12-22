/**
 * The data of the coding agents section. The pages read it through CodingApi, so the tests
 * and the clickable design can show made-up data.
 */

import { fetchAPI, requestAPI } from './client';
import type { components } from '@continua/contracts/generated/typescript/api';

type Schemas = components['schemas'];

export type CodingActivity = Schemas['CodingActivity'];
export type CodingActivitySeries = Schemas['CodingActivitySeries'];
export type CodingActivitySplit = Schemas['CodingActivitySplit'];
export type CodingActivityStep = Schemas['CodingActivityStep'];
export type CodingActivityValues = Schemas['CodingActivityValues'];
export type CodingAgentId = Schemas['CodingAgentId'];
export type CodingAgentHealth = Schemas['CodingAgentHealth'];
export type CodingAgentSource = Schemas['CodingAgentSource'];
export type CodingCheckCount = Schemas['CodingCheckCount'];
export type CodingClaim = Schemas['CodingClaim'];
export type CodingClaimList = Schemas['CodingClaimList'];
export type CodingSameChange = Schemas['CodingSameChange'];
export type CodingComparison = Schemas['CodingComparison'];
export type CodingConsentRequest = Schemas['CodingConsentRequest'];
export type CodingCost = Schemas['CodingCost'];
export type CodingDayPart = Schemas['CodingDayPart'];
export type CodingDecisionRequest = Schemas['CodingDecisionRequest'];
export type CodingDraft = Schemas['CodingDraft'];
export type CodingDraftKind = Schemas['CodingDraftKind'];
export type CodingExtension = Schemas['CodingExtension'];
export type CodingExtensionList = Schemas['CodingExtensionList'];
export type CodingFacetValue = Schemas['CodingFacetValue'];
export type CodingFact = Schemas['CodingFact'];
export type CodingFactKind = Schemas['CodingFactKind'];
export type CodingFinding = Schemas['CodingFinding'];
export type CodingFindingCase = Schemas['CodingFindingCase'];
export type CodingFindingDetail = Schemas['CodingFindingDetail'];
export type CodingFindingKind = Schemas['CodingFindingKind'];
export type CodingFindingList = Schemas['CodingFindingList'];
export type CodingHealth = Schemas['CodingHealth'];
export type CodingHours = Schemas['CodingHours'];
export type CodingLatestSessions = Schemas['CodingLatestSessions'];
export type CodingMatch = Schemas['CodingMatch'];
export type CodingMatchList = Schemas['CodingMatchList'];
export type CodingOverview = Schemas['CodingOverview'];
export type CodingProblem = Schemas['CodingProblem'];
export type CodingProblemCount = Schemas['CodingProblemCount'];
export type CodingProblemKind = Schemas['CodingProblemKind'];
export type CodingProof = Schemas['CodingProof'];
export type CodingRequest = Schemas['CodingRequest'];
export type CodingReview = Schemas['CodingReview'];
export type CodingReviewRequest = Schemas['CodingReviewRequest'];
export type CodingSession = Schemas['CodingSession'];
export type CodingSessionDetail = Schemas['CodingSessionDetail'];
export type CodingSessionList = Schemas['CodingSessionList'];
export type CodingSettingsUpdate = Schemas['CodingSettingsUpdate'];
export type CodingSinceChange = Schemas['CodingSinceChange'];
export type CodingStatus = Schemas['CodingStatus'];
export type CodingStep = Schemas['CodingStep'];
export type CodingStepList = Schemas['CodingStepList'];
export type CodingStepRef = Schemas['CodingStepRef'];
export type CodingStepText = Schemas['CodingStepText'];
export type CodingSubagent = Schemas['CodingSubagent'];
export type CodingText = Schemas['CodingText'];
export type CodingTokens = Schemas['CodingTokens'];
export type CodingTotals = Schemas['CodingTotals'];
export type CodingWeek = Schemas['CodingWeek'];

/** What the person looks at: some projects and agents, in a time. Without a list, all of them. */
export interface CodingFilter {
  project?: string[];
  agent?: CodingAgentId[];
  machine?: string[];
  /** The first moment, and the moment after the last one. */
  from?: string;
  to?: string;
}

/** A chart. Hours and days start as they do in the time zone. */
export interface CodingActivityQuery extends CodingFilter {
  time_zone: string;
  step: CodingActivityStep;
  split?: CodingActivitySplit;
}

export type CodingSessionSort =
  | 'last_activity'
  | 'length'
  | 'output_tokens'
  | 'longest_wait'
  | 'estimated_cost';

export interface CodingClaimsQuery extends CodingFilter {
  /** One claim for each change, with the others of the same change inside. */
  grouped?: boolean;
  /** Those with which the person is done, in place of the others. */
  decided?: boolean;
  limit?: number;
}

export interface CodingSessionsQuery extends CodingFilter {
  fact?: CodingFactKind;
  /** Only the sessions with a problem, as Home counts them. */
  problem?: boolean;
  model?: string;
  q?: string;
  sort?: CodingSessionSort;
  limit?: number;
  offset?: number;
}

export interface CodingStepsQuery {
  subagent_id?: string;
  request_id?: string;
  only?: CodingProblemKind;
  after?: number;
  limit?: number;
}

/** One method for each operation of `/api/coding` in the contract. */
export interface CodingApi {
  getStatus(): Promise<CodingStatus>;
  giveConsent(body: CodingConsentRequest): Promise<CodingStatus>;
  /** Stops reading one of the projects of the status, and keeps what is stored. */
  takeBackPermission(project: string): Promise<CodingStatus>;
  updateSettings(body: CodingSettingsUpdate): Promise<CodingStatus>;
  deleteData(): Promise<void>;
  /** A search reads all stored text, so the page aborts one that it no longer needs. */
  listSessions(query: CodingSessionsQuery, signal?: AbortSignal): Promise<CodingSessionList>;
  /** The last sessions of each project, the project of the newest one first. */
  listLatestSessions(
    query: CodingFilter & { per_project?: number },
    signal?: AbortSignal
  ): Promise<CodingLatestSessions>;
  getSession(id: string): Promise<CodingSessionDetail>;
  deleteSession(id: string): Promise<void>;
  listMatches(
    sessionId: string,
    query: { q: string; limit?: number },
    signal?: AbortSignal
  ): Promise<CodingMatchList>;
  listSteps(sessionId: string, query: CodingStepsQuery): Promise<CodingStepList>;
  getStepText(id: string): Promise<CodingStepText>;
  getRequestText(id: string): Promise<CodingText>;
  /** The numbers without the claims. `listClaims` has those, because they can take much longer. */
  getOverview(query: CodingFilter): Promise<CodingOverview>;
  /** What the agents did in each slot of time, for a chart. */
  getActivity(query: CodingActivityQuery, signal?: AbortSignal): Promise<CodingActivity>;
  /** In which hours of the week the agents worked. */
  getHours(query: CodingFilter & { time_zone: string }, signal?: AbortSignal): Promise<CodingHours>;
  listClaims(query: CodingClaimsQuery): Promise<CodingClaimList>;
  listFindings(query: CodingFilter): Promise<CodingFindingList>;
  getFinding(id: string, query?: { limit?: number }): Promise<CodingFindingDetail>;
  /** One decision for findings and claims, for all of them or for none. */
  decide(body: CodingDecisionRequest): Promise<void>;
  reviewFinding(id: string, body: CodingReviewRequest): Promise<CodingFinding>;
  getDraft(findingId: string, kind: CodingDraftKind): Promise<CodingDraft>;
  listExtensions(query: CodingFilter): Promise<CodingExtensionList>;
  getHealth(): Promise<CodingHealth>;
}

const get = <T>(path: string, query: object = {}, signal?: AbortSignal) => {
  const search = new URLSearchParams();
  for (const [name, value] of Object.entries(query)) {
    for (const each of [value ?? []].flat()) search.append(name, String(each));
  }
  return fetchAPI<T>(`/api/coding/${path}${search.size > 0 ? `?${search}` : ''}`, { signal });
};

const send = <T>(method: 'POST' | 'PUT', path: string, body: object) =>
  fetchAPI<T>(`/api/coding/${path}`, { method, body: JSON.stringify(body) });

const remove = async (path: string) => {
  await requestAPI(`/api/coding/${path}`, { method: 'DELETE' });
};

const id = encodeURIComponent;

/** CodingApi on the Continua server. */
export const codingServerApi: CodingApi = {
  getStatus: () => get('status'),
  giveConsent: (body) => send('POST', 'consent', body),
  takeBackPermission: (project) =>
    fetchAPI(`/api/coding/permissions/${id(project)}`, { method: 'DELETE' }),
  updateSettings: (body) => send('PUT', 'settings', body),
  deleteData: () => remove('data'),
  listSessions: (query, signal) => get('sessions', query, signal),
  listLatestSessions: (query, signal) => get('sessions/latest', query, signal),
  getSession: (session) => get(`sessions/${id(session)}`),
  deleteSession: (session) => remove(`sessions/${id(session)}`),
  listMatches: (session, query, signal) => get(`sessions/${id(session)}/matches`, query, signal),
  listSteps: (session, query) => get(`sessions/${id(session)}/steps`, query),
  getStepText: (step) => get(`steps/${id(step)}/text`),
  getRequestText: (request) => get(`requests/${id(request)}/text`),
  getOverview: (query) => get('overview', { ...query, claims: false }),
  getActivity: (query, signal) => get('activity', query, signal),
  getHours: (query, signal) => get('activity/hours', query, signal),
  listClaims: (query) => get('claims', query),
  listFindings: (query) => get('findings', query),
  getFinding: (finding, query) => get(`findings/${id(finding)}`, query),
  decide: async (body) => {
    await requestAPI('/api/coding/decisions', { method: 'PUT', body: JSON.stringify(body) });
  },
  reviewFinding: (finding, body) => send('PUT', `findings/${id(finding)}/review`, body),
  getDraft: (finding, kind) => get(`findings/${id(finding)}/drafts/${kind}`),
  listExtensions: (query) => get('extensions', query),
  getHealth: () => get('health'),
};
