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
export type CodingCheckout = Schemas['CodingCheckout'];
export type CodingClaim = Schemas['CodingClaim'];
export type CodingClaimList = Schemas['CodingClaimList'];
export type CodingSameChange = Schemas['CodingSameChange'];
export type CodingChangeTest = Schemas['CodingChangeTest'];
export type CodingChangeTestAnswer = Schemas['CodingChangeTestAnswer'];
export type CodingChangeTestResult = Schemas['CodingChangeTestResult'];
export type CodingCleanUp = Schemas['CodingCleanUp'];
export type CodingComparison = Schemas['CodingComparison'];
export type CodingConsentRequest = Schemas['CodingConsentRequest'];
export type CodingCost = Schemas['CodingCost'];
export type CodingDayPart = Schemas['CodingDayPart'];
export type CodingDecisionRequest = Schemas['CodingDecisionRequest'];
export type CodingDraft = Schemas['CodingDraft'];
export type CodingDraftKind = Schemas['CodingDraftKind'];
export type CodingEffect = Schemas['CodingEffect'];
export type CodingEffects = Schemas['CodingEffects'];
export type CodingEffectNumber = Schemas['CodingEffectNumber'];
export type CodingExtension = Schemas['CodingExtension'];
export type CodingExtensionList = Schemas['CodingExtensionList'];
export type CodingFacetValue = Schemas['CodingFacetValue'];
export type CodingFact = Schemas['CodingFact'];
export type CodingFactKind = Schemas['CodingFactKind'];
export type CodingFailingCommand = Schemas['CodingFailingCommand'];
export type CodingFinding = Schemas['CodingFinding'];
export type CodingFindingCase = Schemas['CodingFindingCase'];
export type CodingFindingDetail = Schemas['CodingFindingDetail'];
export type CodingFindingKind = Schemas['CodingFindingKind'];
export type CodingFindingList = Schemas['CodingFindingList'];
export type CodingHealth = Schemas['CodingHealth'];
export type CodingHelper = Schemas['CodingHelper'];
export type CodingHelperList = Schemas['CodingHelperList'];
export type CodingHours = Schemas['CodingHours'];
export type CodingLatestSessions = Schemas['CodingLatestSessions'];
export type CodingMatch = Schemas['CodingMatch'];
export type CodingMatchList = Schemas['CodingMatchList'];
export type CodingMissedList = Schemas['CodingMissedList'];
export type CodingOverview = Schemas['CodingOverview'];
export type CodingRepository = Schemas['CodingRepository'];
export type CodingRulePair = Schemas['CodingRulePair'];
export type CodingRulePick = Schemas['CodingRulePick'];
export type CodingRulePlace = Schemas['CodingRulePlace'];
export type CodingSharedChange = Schemas['CodingSharedChange'];
export type CodingSharedChoices = Schemas['CodingSharedChoices'];
export type CodingSharedPlan = Schemas['CodingSharedPlan'];
export type CodingSharedRule = Schemas['CodingSharedRule'];
export type CodingSharedSetup = Schemas['CodingSharedSetup'];
export type CodingSharedSkill = Schemas['CodingSharedSkill'];
export type CodingSharedSkills = Schemas['CodingSharedSkills'];
export type CodingSharedSetupList = Schemas['CodingSharedSetupList'];
export type CodingSkillAdvice = Schemas['CodingSkillAdvice'];
export type CodingSkillFact = Schemas['CodingSkillFact'];
export type CodingSkillList = Schemas['CodingSkillList'];
export type CodingSkillUse = Schemas['CodingSkillUse'];
export type CodingSkillUseList = Schemas['CodingSkillUseList'];
export type CodingSkillTest = Schemas['CodingSkillTest'];
export type CodingSkillTestList = Schemas['CodingSkillTestList'];
export type CodingSkillTestResult = Schemas['CodingSkillTestResult'];
export type CodingSpentOn = Schemas['CodingSpentOn'];
export type CodingProblem = Schemas['CodingProblem'];
export type CodingProblemCount = Schemas['CodingProblemCount'];
export type CodingProblemKind = Schemas['CodingProblemKind'];
export type CodingProjectList = Schemas['CodingProjectList'];
export type CodingProof = Schemas['CodingProof'];
export type CodingRepair = Schemas['CodingRepair'];
export type CodingRepairChange = Schemas['CodingRepairChange'];
export type CodingRepairFile = Schemas['CodingRepairFile'];
export type CodingRepairFileList = Schemas['CodingRepairFileList'];
export type CodingRepairList = Schemas['CodingRepairList'];
export type CodingRepairRequest = Schemas['CodingRepairRequest'];
export type CodingRequest = Schemas['CodingRequest'];
export type CodingReview = Schemas['CodingReview'];
export type CodingReviewRequest = Schemas['CodingReviewRequest'];
export type CodingSameProject = Schemas['CodingSameProject'];
export type CodingSession = Schemas['CodingSession'];
export type CodingSessionDetail = Schemas['CodingSessionDetail'];
export type CodingSessionList = Schemas['CodingSessionList'];
export type CodingSettingsUpdate = Schemas['CodingSettingsUpdate'];
export type CodingSetupItem = Schemas['CodingSetupItem'];
export type CodingSetupRequest = Schemas['CodingSetupRequest'];
export type CodingSetupResult = Schemas['CodingSetupResult'];
export type CodingSetupResults = Schemas['CodingSetupResults'];
export type CodingSinceChange = Schemas['CodingSinceChange'];
export type CodingStatus = Schemas['CodingStatus'];
export type CodingStep = Schemas['CodingStep'];
export type CodingStepList = Schemas['CodingStepList'];
export type CodingStepRef = Schemas['CodingStepRef'];
export type CodingStepText = Schemas['CodingStepText'];
export type CodingSubagent = Schemas['CodingSubagent'];
export type CodingText = Schemas['CodingText'];
export type CodingTokens = Schemas['CodingTokens'];
export type CodingTool = Schemas['CodingTool'];
export type CodingToolList = Schemas['CodingToolList'];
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

/** What reads the setup counts all time. */
export type CodingSetupQuery = Pick<CodingFilter, 'agent' | 'project'>;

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
  /** Only the sessions that used this skill or server. Needs its kind. */
  extension?: string;
  extension_kind?: CodingExtension['kind'];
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

/**
 * One method for each operation of `/api/coding` in the contract. Each read of a page takes the signal
 * of its query: a page that the user leaves must not hold one of the few connections that the browser
 * has to one server.
 */
export interface CodingApi {
  getStatus(signal?: AbortSignal): Promise<CodingStatus>;
  giveConsent(body: CodingConsentRequest): Promise<CodingStatus>;
  /** Stops reading one of the projects of the status, and keeps what is stored. */
  takeBackPermission(project: string): Promise<CodingStatus>;
  /** The projects, and which of them look like one. */
  listProjects(signal?: AbortSignal): Promise<CodingProjectList>;
  /** Whether two projects are one. `separateProject` undoes a yes. */
  answerProject(project: string, body: CodingSameProject): Promise<CodingProjectList>;
  separateProject(project: string): Promise<CodingProjectList>;
  updateSettings(body: CodingSettingsUpdate): Promise<CodingStatus>;
  deleteData(): Promise<void>;
  listSessions(query: CodingSessionsQuery, signal?: AbortSignal): Promise<CodingSessionList>;
  /** The last sessions of each project, the project of the newest one first. */
  listLatestSessions(
    query: CodingFilter & { per_project?: number },
    signal?: AbortSignal
  ): Promise<CodingLatestSessions>;
  getSession(id: string, signal?: AbortSignal): Promise<CodingSessionDetail>;
  deleteSession(id: string): Promise<void>;
  listMatches(
    sessionId: string,
    query: { q: string; limit?: number },
    signal?: AbortSignal
  ): Promise<CodingMatchList>;
  listSteps(
    sessionId: string,
    query: CodingStepsQuery,
    signal?: AbortSignal
  ): Promise<CodingStepList>;
  getStepText(id: string, signal?: AbortSignal): Promise<CodingStepText>;
  getRequestText(id: string, signal?: AbortSignal): Promise<CodingText>;
  /** The numbers without the claims. `listClaims` has those, because they can take much longer. */
  getOverview(query: CodingFilter, signal?: AbortSignal): Promise<CodingOverview>;
  /** What the agents did in each slot of time, for a chart. */
  getActivity(query: CodingActivityQuery, signal?: AbortSignal): Promise<CodingActivity>;
  /** In which hours of the week the agents worked. */
  getHours(query: CodingFilter & { time_zone: string }, signal?: AbortSignal): Promise<CodingHours>;
  listClaims(query: CodingClaimsQuery, signal?: AbortSignal): Promise<CodingClaimList>;
  listFindings(query: CodingFilter, signal?: AbortSignal): Promise<CodingFindingList>;
  getFinding(
    id: string,
    query?: { limit?: number },
    signal?: AbortSignal
  ): Promise<CodingFindingDetail>;
  /** One decision for findings and claims, for all of them or for none. */
  decide(body: CodingDecisionRequest): Promise<void>;
  reviewFinding(id: string, body: CodingReviewRequest): Promise<CodingFinding>;
  getDraft(findingId: string, kind: CodingDraftKind, signal?: AbortSignal): Promise<CodingDraft>;
  listExtensions(query: CodingFilter, signal?: AbortSignal): Promise<CodingExtensionList>;
  /** What to do with each skill, from its files and all sessions. */
  listSkills(query: CodingSetupQuery, signal?: AbortSignal): Promise<CodingSkillList>;
  /** How the sessions of a period used each skill. */
  listSkillUses(query: CodingFilter, signal?: AbortSignal): Promise<CodingSkillUseList>;
  /** The tests of skills, and what they showed. */
  listSkillTests(signal?: AbortSignal): Promise<CodingSkillTestList>;
  /** Requests that a skill was maybe made for, and after which nobody opened it. */
  listMissed(
    skill: string,
    query: CodingSetupQuery,
    signal?: AbortSignal
  ): Promise<CodingMissedList>;
  /** The agents' own tools, and the commands that fail most. */
  listTools(query: CodingFilter, signal?: AbortSignal): Promise<CodingToolList>;
  getHealth(signal?: AbortSignal): Promise<CodingHealth>;
  /** Says for each change of the setup if it helped. */
  listEffects(query: CodingFilter, signal?: AbortSignal): Promise<CodingEffects>;
  /** What a test of a line that Continua added would do, and what the last one showed. */
  getChangeTest(change: string, signal?: AbortSignal): Promise<CodingChangeTest>;
  /** Reads the setup of the agents, for some projects and agents. */
  getCleanUp(query: CodingSetupQuery, signal?: AbortSignal): Promise<CodingCleanUp>;
  /** Changes one entry or adds one line in files of the person. */
  changeSetup(body: CodingSetupRequest): Promise<CodingSetupResults>;
  /** The projects with several agents, and whether these follow the same rules. */
  listSharedSetups(signal?: AbortSignal): Promise<CodingSharedSetupList>;
  /** One of them, with its rules. */
  getSharedSetup(project: string, signal?: AbortSignal): Promise<CodingSharedSetup>;
  /** What the files become with these choices. It changes nothing. */
  planSharedSetup(
    project: string,
    choices: CodingSharedChoices,
    signal?: AbortSignal
  ): Promise<CodingSharedPlan>;
  changeSharedSetup(project: string, body: CodingSharedChange): Promise<CodingSetupResult>;
  /** The agents on this computer that can do work, and what a run of them uses. */
  listHelpers(signal?: AbortSignal): Promise<CodingHelperList>;
  /** An empty key deletes the stored one. */
  setHelperKey(agent: CodingAgentId, key: string): Promise<CodingHelperList>;
  listRepairs(signal?: AbortSignal): Promise<CodingRepairList>;
  getRepair(id: string, signal?: AbortSignal): Promise<CodingRepair>;
  /** The files that a repair of these skills is about, before it starts. */
  listRepairFiles(skills: readonly string[], signal?: AbortSignal): Promise<CodingRepairFileList>;
  /** Starts an agent, which works in copies. */
  startRepair(body: CodingRepairRequest): Promise<CodingRepair>;
  /** Changes the skills of the person with `save` and `undo`. */
  changeRepair(id: string, body: CodingRepairChange): Promise<CodingRepair>;
}

const get = <T>(path: string, query: object = {}, signal?: AbortSignal) => {
  const search = new URLSearchParams();
  for (const [name, value] of Object.entries(query)) {
    for (const each of [value ?? []].flat()) search.append(name, String(each));
  }
  return fetchAPI<T>(`/api/coding/${path}${search.size > 0 ? `?${search}` : ''}`, { signal });
};

const send = <T>(method: 'POST' | 'PUT', path: string, body: object, signal?: AbortSignal) =>
  fetchAPI<T>(`/api/coding/${path}`, { method, body: JSON.stringify(body), signal });

const remove = async (path: string) => {
  await requestAPI(`/api/coding/${path}`, { method: 'DELETE' });
};

const id = encodeURIComponent;

/** CodingApi on the Continua server. */
export const codingServerApi: CodingApi = {
  getStatus: (signal) => get('status', {}, signal),
  giveConsent: (body) => send('POST', 'consent', body),
  takeBackPermission: (project) =>
    fetchAPI(`/api/coding/permissions/${id(project)}`, { method: 'DELETE' }),
  listProjects: (signal) => get('projects', {}, signal),
  answerProject: (project, body) => send('PUT', `projects/${id(project)}/same`, body),
  separateProject: (project) =>
    fetchAPI(`/api/coding/projects/${id(project)}/same`, { method: 'DELETE' }),
  updateSettings: (body) => send('PUT', 'settings', body),
  deleteData: () => remove('data'),
  listSessions: (query, signal) => get('sessions', query, signal),
  listLatestSessions: (query, signal) => get('sessions/latest', query, signal),
  getSession: (session, signal) => get(`sessions/${id(session)}`, {}, signal),
  deleteSession: (session) => remove(`sessions/${id(session)}`),
  listMatches: (session, query, signal) => get(`sessions/${id(session)}/matches`, query, signal),
  listSteps: (session, query, signal) => get(`sessions/${id(session)}/steps`, query, signal),
  getStepText: (step, signal) => get(`steps/${id(step)}/text`, {}, signal),
  getRequestText: (request, signal) => get(`requests/${id(request)}/text`, {}, signal),
  getOverview: (query, signal) => get('overview', { ...query, claims: false }, signal),
  getActivity: (query, signal) => get('activity', query, signal),
  getHours: (query, signal) => get('activity/hours', query, signal),
  listClaims: (query, signal) => get('claims', query, signal),
  listFindings: (query, signal) => get('findings', query, signal),
  getFinding: (finding, query, signal) => get(`findings/${id(finding)}`, query, signal),
  decide: async (body) => {
    await requestAPI('/api/coding/decisions', {
      method: 'PUT',
      body: JSON.stringify(body),
    });
  },
  reviewFinding: (finding, body) => send('PUT', `findings/${id(finding)}/review`, body),
  getDraft: (finding, kind, signal) => get(`findings/${id(finding)}/drafts/${kind}`, {}, signal),
  listExtensions: (query, signal) => get('extensions', query, signal),
  listSkills: (query, signal) => get('skills', query, signal),
  listSkillUses: (query, signal) => get('skill-uses', query, signal),
  listSkillTests: (signal) => get('skill-tests', {}, signal),
  listMissed: (skill, query, signal) => get(`skills/${id(skill)}/missed`, query, signal),
  listTools: (query, signal) => get('tools', query, signal),
  getHealth: (signal) => get('health', {}, signal),
  listEffects: (query, signal) => get('changes', query, signal),
  getChangeTest: (change, signal) => get(`changes/${id(change)}/test`, {}, signal),
  getCleanUp: (query, signal) => get('clean-up', query, signal),
  changeSetup: (body) => send('PUT', 'clean-up', body),
  listSharedSetups: (signal) => get('shared-setup', {}, signal),
  getSharedSetup: (project, signal) => get(`shared-setup/${id(project)}`, {}, signal),
  planSharedSetup: (project, choices, signal) =>
    send('POST', `shared-setup/${id(project)}/plan`, choices, signal),
  changeSharedSetup: (project, body) => send('PUT', `shared-setup/${id(project)}`, body),
  listHelpers: (signal) => get('helpers', {}, signal),
  setHelperKey: (agent, key) => send('PUT', `helpers/${id(agent)}/key`, { api_key: key }),
  listRepairs: (signal) => get('repairs', {}, signal),
  getRepair: (repair, signal) => get(`repairs/${id(repair)}`, {}, signal),
  listRepairFiles: (skill, signal) => get('repair-files', { skill }, signal),
  startRepair: (body) => send('POST', 'repairs', body),
  changeRepair: (repair, body) => send('PUT', `repairs/${id(repair)}`, body),
};
