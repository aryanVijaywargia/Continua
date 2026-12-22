/**
 * The data of the coding agents section. The pages read it through CodingApi, so the
 * made-up fixture can stand in until the server answers `/api/coding`.
 */

import type { components } from '@continua/contracts/generated/typescript/api';

type Schemas = components['schemas'];

export type CodingAgentId = Schemas['CodingAgentId'];
export type CodingAgentHealth = Schemas['CodingAgentHealth'];
export type CodingAgentSource = Schemas['CodingAgentSource'];
export type CodingCheckCount = Schemas['CodingCheckCount'];
export type CodingComparison = Schemas['CodingComparison'];
export type CodingConsentRequest = Schemas['CodingConsentRequest'];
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
export type CodingProblem = Schemas['CodingProblem'];
export type CodingProblemKind = Schemas['CodingProblemKind'];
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

export type CodingSessionSort = 'last_activity' | 'length' | 'output_tokens' | 'longest_wait';

export interface CodingSessionsQuery {
  agent?: CodingAgentId;
  repository?: string;
  fact?: CodingFactKind;
  since?: string;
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
  updateSettings(body: CodingSettingsUpdate): Promise<CodingStatus>;
  deleteData(): Promise<void>;
  listSessions(query: CodingSessionsQuery): Promise<CodingSessionList>;
  getSession(id: string): Promise<CodingSessionDetail>;
  deleteSession(id: string): Promise<void>;
  listSteps(sessionId: string, query: CodingStepsQuery): Promise<CodingStepList>;
  getStepText(id: string): Promise<CodingStepText>;
  getRequestText(id: string): Promise<CodingText>;
  listFindings(): Promise<CodingFindingList>;
  getFinding(id: string, query?: { limit?: number }): Promise<CodingFindingDetail>;
  decideFinding(id: string, body: CodingDecisionRequest): Promise<CodingFinding>;
  reviewFinding(id: string, body: CodingReviewRequest): Promise<CodingFinding>;
  getDraft(findingId: string, kind: CodingDraftKind): Promise<CodingDraft>;
  listExtensions(query: {
    agent?: CodingAgentId;
    repository?: string;
  }): Promise<CodingExtensionList>;
  getHealth(): Promise<CodingHealth>;
}
