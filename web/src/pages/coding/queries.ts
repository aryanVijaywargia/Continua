import {
  keepPreviousData,
  skipToken,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
  type InfiniteData,
  type QueryClient,
} from '@tanstack/react-query';
import { useCallback, useEffect, useRef } from 'react';
import type {
  CodingAgentId,
  CodingApi,
  CodingClaimList,
  CodingDecisionRequest,
  CodingDraft,
  CodingDraftKind,
  CodingFinding,
  CodingFindingList,
  CodingRepair,
  CodingRepairChange,
  CodingRepairList,
  CodingRepairRequest,
  CodingReviewRequest,
  CodingProjectList,
  CodingSameProject,
  CodingFilter,
  CodingLatestSessions,
  CodingSession,
  CodingSessionList,
  CodingSessionsQuery,
  CodingSetupQuery,
  CodingSetupRequest,
  CodingSharedChange,
  CodingSharedChoices,
  CodingStatus,
  CodingStep,
} from '../../api/coding';
import { useCodingApi } from './CodingApiContext';
import { untitledText } from './words';

const IMPORT_POLL_MS = 1000;
/** While an agent repairs a skill in the background. */
const REPAIR_POLL_MS = 1500;
/** How often an open page asks whether anything changed. */
export const CHANGE_POLL_MS = 15_000;
/** The least time between two loads of all numbers of a page, while an agent works all the time. */
const RELOAD_MS = 60_000;
/** Time alone changes little: which session is live, and what is too old for a finding. */
const SLOW_POLL_MS = 5 * 60_000;
/** For what grows while the agents work. `useReloadAfterChanges` asks for it again. */
export const GROWS = {
  refetchInterval: SLOW_POLL_MS,
  meta: { grows: true },
} as const;
/** How soon to ask again while the server still searches what the agents did last. */
const SEARCH_POLL_MS = 4000;
/** A page that opens this soon after another one takes the same answers. */
const FRESH_MS = 5000;
const SESSION_PAGE_SIZE = 50;
const STEP_PAGE_SIZE = 200;
const FINDING_CASES = 200;
/** The most that the contract allows. */
export const MAX_LIMIT = 200;
/** Every query of the section starts with this key, so one call can refresh them all. */
export const CODING_KEY = ['coding'] as const;

/** `pollMs` is for a page whose numbers grow while the agents work. */
export function useCodingStatus(pollMs: number | false = false) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'status'],
    queryFn: ({ signal }) => api.getStatus(signal),
    refetchInterval: (query) => (query.state.data?.state === 'importing' ? IMPORT_POLL_MS : pollMs),
  });
}

/** Whether Continua has read every session since it started, or knows that there is nothing new. */
export const hasReadAll = (status: CodingStatus | undefined) =>
  status?.import?.finished_at !== undefined;

/** Returns the title of a session, or what to show in its place. */
export function useTitleOf() {
  const { data } = useCodingStatus();
  const days = data?.settings.keep_text_days;
  return ({ last_activity_at, title }: Pick<CodingSession, 'last_activity_at' | 'title'>) =>
    title ?? untitledText(last_activity_at, days);
}

/** Loads what grows again after a change of the stored data, but not all the time. */
export function useReloadAfterChanges(status: CodingStatus | undefined) {
  const client = useQueryClient();
  const revision = status?.revision;
  const pause = status?.state === 'importing' ? CHANGE_POLL_MS : RELOAD_MS;
  const loaded = useRef({ revision, at: 0 });
  useEffect(() => {
    const last = loaded.current;
    if (last.revision === undefined) {
      loaded.current = { revision, at: Date.now() };
      return;
    }
    if (revision === undefined || revision === last.revision) return;
    const reload = () => {
      loaded.current = { revision, at: Date.now() };
      void client.invalidateQueries({
        queryKey: CODING_KEY,
        predicate: ({ meta }) => meta?.grows === true,
      });
    };
    const timer = setTimeout(reload, Math.max(0, last.at + pause - Date.now()));
    return () => clearTimeout(timer);
  }, [client, pause, revision]);
}

/** The sessions page by page. `sessionsRead` makes the list grow while the first import runs. */
export function useCodingSessions(query: CodingSessionsQuery, sessionsRead?: number) {
  const api = useCodingApi();
  const client = useQueryClient();
  const shownRead = useRef(sessionsRead);
  useEffect(() => {
    if (shownRead.current === sessionsRead) return;
    shownRead.current = sessionsRead;
    void client.invalidateQueries({ queryKey: [...CODING_KEY, 'sessions'] });
  }, [client, sessionsRead]);
  return useInfiniteQuery({
    queryKey: [...CODING_KEY, 'sessions', query],
    queryFn: ({ pageParam, signal }) =>
      api.listSessions({ ...query, offset: pageParam, limit: SESSION_PAGE_SIZE }, signal),
    initialPageParam: 0,
    getNextPageParam: (page, pages) => {
      const loaded = pages.reduce((total, { sessions }) => total + sessions.length, 0);
      return page.sessions.length > 0 && loaded < page.total ? loaded : undefined;
    },
    placeholderData: keepPreviousData,
    // A search reads all stored text, so it is not repeated on its own.
    ...(query.q ? {} : GROWS),
  });
}

/** Every agent and project that has a session, of any time. */
export function useCodingFacets() {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'facets'],
    queryFn: async ({ signal }) => (await api.listSessions({ limit: 1 }, signal)).facets,
    staleTime: FRESH_MS,
    ...GROWS,
  });
}

const PROJECTS_KEY = [...CODING_KEY, 'projects'];

/** Every project with a session, and which of them look like one. */
export function useCodingProjects() {
  const api = useCodingApi();
  return useQuery({
    queryKey: PROJECTS_KEY,
    queryFn: ({ signal }) => api.listProjects(signal),
    staleTime: FRESH_MS,
    ...GROWS,
  });
}

export function useCodingOverview(query: CodingFilter) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'overview', query],
    queryFn: ({ signal }) => api.getOverview(query, signal),
    staleTime: FRESH_MS,
    ...GROWS,
  });
}

/** The first sessions of a filter in one answer, for a picture or a short table. */
export function useSomeCodingSessions(query: CodingSessionsQuery, enabled = true) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'some-sessions', query],
    queryFn: ({ signal }) => api.listSessions(query, signal),
    enabled,
    ...GROWS,
  });
}

/** How often a page asks again soon. While an agent works its list is always outdated. */
const SOON = 5;

/**
 * An outdated list is from before the last things that the agents did. When the page opens, the new
 * one comes soon. Later the server can wait some minutes before it searches again.
 */
const searchPoll = ({
  state,
}: {
  state: { data?: { outdated: boolean }; dataUpdateCount: number };
}) => {
  if (!state.data?.outdated) return SLOW_POLL_MS;
  return state.dataUpdateCount <= SOON ? SEARCH_POLL_MS : RELOAD_MS;
};

/** The most that the server gives. */
const CLAIMS = 200;

/**
 * What the sessions show, one claim for each change. With `decided`, what the person is done with
 * and that has no finding.
 */
export function useCodingClaims(query: CodingFilter, decided = false) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'claims', query, decided],
    queryFn: ({ signal }) =>
      api.listClaims({ ...query, grouped: true, decided, limit: CLAIMS }, signal),
    staleTime: FRESH_MS,
    ...GROWS,
    refetchInterval: searchPoll,
  });
}

export function useCodingSession(id: string) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'session', id],
    queryFn: ({ signal }) => api.getSession(id, signal),
    ...GROWS,
  });
}

/** The places of a text in a session. They are read again when `state` of the session changes. */
export function useCodingMatches(sessionId: string, q: string, state: string) {
  const api = useCodingApi();
  const client = useQueryClient();
  const shownState = useRef(state);
  useEffect(() => {
    if (shownState.current === state) return;
    shownState.current = state;
    void client.invalidateQueries({
      queryKey: [...CODING_KEY, 'matches', sessionId],
    });
  }, [client, sessionId, state]);
  return useQuery({
    queryKey: [...CODING_KEY, 'matches', sessionId, q],
    queryFn: ({ signal }) => api.listMatches(sessionId, { q, limit: MAX_LIMIT }, signal),
  });
}

/**
 * The steps of one request, or of one subagent, page by page. They are read again when `state`
 * changes, which the list of the steps makes from what the session says about the lane.
 */
export function useCodingSteps(
  sessionId: string,
  lane: { request_id: string } | { subagent_id: string },
  state?: string
) {
  const api = useCodingApi();
  const client = useQueryClient();
  const queryKey = [...CODING_KEY, 'steps', sessionId, lane];
  const shownState = useRef(state);
  useEffect(() => {
    if (shownState.current === state) return;
    shownState.current = state;
    void client.invalidateQueries({
      queryKey: [...CODING_KEY, 'steps', sessionId, lane],
    });
  }, [client, lane, sessionId, state]);
  return useInfiniteQuery({
    queryKey,
    queryFn: ({ pageParam, signal }) =>
      api.listSteps(sessionId, { ...lane, after: pageParam, limit: STEP_PAGE_SIZE }, signal),
    initialPageParam: 0,
    getNextPageParam: (page) => page.next_after,
  });
}

/** The text of a step, read again when the step gets its result. */
export function useCodingStepText({ ended_at, has_output, id }: CodingStep) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'step-text', id, ended_at, has_output],
    queryFn: ({ signal }) => api.getStepText(id, signal),
    // The same step, because the inspector starts anew for another one.
    placeholderData: keepPreviousData,
  });
}

export function useCodingRequestText(requestId: string, enabled: boolean) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'request-text', requestId],
    queryFn: ({ signal }) => api.getRequestText(requestId, signal),
    enabled,
  });
}

export function useCodingFindings(query: CodingFilter = {}) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'findings', query],
    queryFn: ({ signal }) => api.listFindings(query, signal),
    staleTime: FRESH_MS,
    ...GROWS,
    refetchInterval: searchPoll,
  });
}

export function useCodingFinding(id: string) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'finding', id],
    queryFn: ({ signal }) => api.getFinding(id, { limit: FINDING_CASES }, signal),
  });
}

/** The draft is written once, so that it does not change under the hands of the user. */
export function useCodingDraft(findingId: string, kind: CodingDraftKind) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'draft', findingId, kind],
    queryFn: ({ signal }) => api.getDraft(findingId, kind, signal),
    staleTime: Infinity,
  });
}

/**
 * What the user changed in a draft. It stays while they look at other pages, and only in the
 * memory of the browser tab, because it can have private text.
 */
export function useDraftEdit(findingId: string, kind: CodingDraftKind) {
  const client = useQueryClient();
  const queryKey = [...CODING_KEY, 'draft-edit', findingId, kind];
  const { data } = useQuery<CodingDraft['files']>({
    queryKey,
    queryFn: skipToken,
    gcTime: Infinity,
  });
  return [data, (files: CodingDraft['files']) => client.setQueryData(queryKey, files)] as const;
}

export function useCodingExtensions(query: CodingFilter) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'extensions', query],
    queryFn: ({ signal }) => api.listExtensions(query, signal),
    staleTime: FRESH_MS,
    ...GROWS,
  });
}

export function useCodingTools(query: CodingFilter) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'tools', query],
    queryFn: ({ signal }) => api.listTools(query, signal),
    staleTime: FRESH_MS,
    ...GROWS,
  });
}

export function useCodingHealth() {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'health'],
    queryFn: ({ signal }) => api.getHealth(signal),
    // It says when Continua last looked, which no change of the data tells.
    refetchInterval: CHANGE_POLL_MS,
  });
}

/** What the import has read since a page asked comes in with this. */
export function useRefreshCoding() {
  const client = useQueryClient();
  return useCallback(() => void client.invalidateQueries({ queryKey: CODING_KEY }), [client]);
}

/**
 * A change on the server; the pages read their data again after it. `forget` drops what the
 * browser still holds of deleted data, so that no page shows it from memory.
 */
function useCodingMutation<Input, Output>(
  run: (api: CodingApi, input: Input) => Promise<Output>,
  forget?: (client: QueryClient, input: Input) => void
) {
  const api = useCodingApi();
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: Input) => run(api, input),
    onSuccess: (_output, input) => {
      forget?.(client, input);
      // Not awaited, so a page can leave a deleted session before anything asks for it again.
      void client.invalidateQueries({ queryKey: CODING_KEY });
    },
  });
}

export const useGiveConsent = () =>
  useCodingMutation((api, body: Parameters<CodingApi['giveConsent']>[0]) => api.giveConsent(body));

export const useTakeBackPermission = () =>
  useCodingMutation((api, project: string) => api.takeBackPermission(project));

/** The answer has the new projects, so no page shows the old question again. */
function useProjectChange<Input>(
  run: (api: CodingApi, input: Input) => Promise<CodingProjectList>
) {
  const client = useQueryClient();
  return useCodingMutation(async (api, input: Input) => {
    const list = await run(api, input);
    client.setQueryData(PROJECTS_KEY, list);
    return list;
  });
}

export const useAnswerProject = () =>
  useProjectChange((api, { project, ...body }: CodingSameProject & { project: string }) =>
    api.answerProject(project, body)
  );

export const useSeparateProject = () =>
  useProjectChange((api, project: string) => api.separateProject(project));

/** Whether text goes away when it is kept for `next` days instead of `now`. 0 is for ever. */
export const isShorter = (next: number, now = 0) => next !== 0 && (now === 0 || next < now);

const forgetClosedPages = (client: QueryClient) =>
  client.removeQueries({ queryKey: CODING_KEY, type: 'inactive' });

export const useUpdateCodingSettings = () =>
  useCodingMutation(
    (api, body: Parameters<CodingApi['updateSettings']>[0]) => api.updateSettings(body),
    (client, { hide_text, keep_text_days }) => {
      const status = client.getQueryData<CodingStatus>([...CODING_KEY, 'status']);
      const shorter =
        keep_text_days !== undefined && isShorter(keep_text_days, status?.settings.keep_text_days);
      if (hide_text || shorter) forgetClosedPages(client);
    }
  );

export const useDeleteCodingData = () =>
  useCodingMutation<void, void>((api) => api.deleteData(), forgetClosedPages);

export const useDeleteCodingSession = () =>
  useCodingMutation(
    (api, id: string) => api.deleteSession(id),
    (client, id) => {
      const withText = [
        'step-text',
        'some-sessions',
        'overview',
        'claims',
        'request-text',
        'findings',
        'finding',
        'draft',
        'draft-edit',
      ];
      for (const key of [
        ['session', id],
        ['steps', id],
        ['matches', id],
        ...withText.map((name) => [name]),
      ]) {
        client.removeQueries({ queryKey: [...CODING_KEY, ...key] });
      }
      // The list shows at once what it has, until the server answers again.
      client.setQueriesData<InfiniteData<CodingSessionList>>(
        { queryKey: [...CODING_KEY, 'sessions'] },
        (list) =>
          list && {
            ...list,
            pages: list.pages.map((page) => ({
              ...page,
              sessions: page.sessions.filter((session) => session.id !== id),
            })),
          }
      );
      client.setQueriesData<CodingLatestSessions>(
        { queryKey: [...CODING_KEY, 'latest'] },
        (latest) =>
          latest && {
            ...latest,
            projects: latest.projects.flatMap((project) => {
              const sessions = project.sessions.filter((session) => session.id !== id);
              return sessions.length > 0 ? { ...project, sessions } : [];
            }),
          }
      );
    }
  );

/**
 * Shows the decision at once. The server can need a second to find everything again, when an agent
 * works at the same time.
 */
function showDecision(client: QueryClient, { ids, reason, skill, state }: CodingDecisionRequest) {
  const decided_at = state === 'open' ? undefined : new Date().toISOString();
  const decided = (finding: CodingFinding): CodingFinding =>
    ids.includes(finding.id)
      ? { ...finding, decision: { state, reason, skill, decided_at } }
      : finding;
  client.setQueriesData<CodingFindingList>(
    { queryKey: [...CODING_KEY, 'findings'] },
    (list) => list && { ...list, findings: list.findings.map(decided) }
  );
  client.setQueriesData<CodingClaimList>(
    { queryKey: [...CODING_KEY, 'claims'] },
    (list) =>
      list && {
        ...list,
        claims: list.claims.filter(({ id }) => !ids.includes(id)),
      }
  );
}

export const useDecideCoding = () =>
  useCodingMutation((api, body: CodingDecisionRequest) => api.decide(body), showDecision);

const setupQuery = ({ agent, project }: CodingFilter): CodingSetupQuery => ({
  ...(project ? { project } : {}),
  ...(agent ? { agent } : {}),
});

/** What came after each change of the setup. */
export function useCodingEffects(query: CodingFilter) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'changes', query],
    queryFn: ({ signal }) => api.listEffects(query, signal),
    staleTime: FRESH_MS,
    ...GROWS,
    refetchInterval: searchPoll,
  });
}

/**
 * What to do with each skill. The server reads the files each time, so it is not asked again on its own, and the
 * parts of a page take the same answer, also one that comes later.
 */
export function useCodingSkills(filter: CodingFilter) {
  const api = useCodingApi();
  const query = setupQuery(filter);
  return useQuery({
    queryKey: [...CODING_KEY, 'skills', query],
    queryFn: ({ signal }) => api.listSkills(query, signal),
    staleTime: FRESH_MS,
  });
}

/** How the sessions of the chosen time used each skill. */
export function useCodingSkillUses(query: CodingFilter) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'skill-uses', query],
    queryFn: ({ signal }) => api.listSkillUses(query, signal),
    staleTime: FRESH_MS,
    ...GROWS,
  });
}

const ALL_USES = {};
/** Those of all sessions, whatever is chosen. */
export const useAllSkillUses = () => useCodingSkillUses(ALL_USES);

/** The tests are files that an agent and a terminal write, so no change of the stored data tells of them. */
export function useCodingSkillTests() {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'skill-tests'],
    queryFn: ({ signal }) => api.listSkillTests(signal),
    staleTime: FRESH_MS,
    refetchOnWindowFocus: true,
    refetchInterval: ({ state }) =>
      state.data?.tests.some((test) => test.state === 'started') ? CHANGE_POLL_MS : SLOW_POLL_MS,
  });
}

export function useCodingMissed(skill: string, filter: CodingFilter) {
  const api = useCodingApi();
  const query = setupQuery(filter);
  return useQuery({
    queryKey: [...CODING_KEY, 'missed', skill, query],
    queryFn: ({ signal }) => api.listMissed(skill, query, signal),
  });
}

/** The test of a line that Continua added. A terminal does it, so its result can come at any time. */
export function useCodingChangeTest(change: string) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'change-test', change],
    queryFn: ({ signal }) => api.getChangeTest(change, signal),
    staleTime: FRESH_MS,
    refetchOnWindowFocus: true,
  });
}

/** What can go from the setup. The server reads the files each time, so it is not asked again on its own. */
export function useCodingCleanUp(filter: CodingFilter, enabled = true) {
  const api = useCodingApi();
  const query = setupQuery(filter);
  return useQuery({
    queryKey: [...CODING_KEY, 'clean-up', query],
    queryFn: ({ signal }) => api.getCleanUp(query, signal),
    enabled,
  });
}

export const useChangeCodingSetup = () =>
  useCodingMutation((api, body: CodingSetupRequest) => api.changeSetup(body));

/** The projects with several agents. The server reads the files each time. */
export function useSharedSetups() {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'shared-setups'],
    queryFn: ({ signal }) => api.listSharedSetups(signal),
    staleTime: FRESH_MS,
    ...GROWS,
  });
}

/** One of them with its rules. The person or an agent can change the files at any time. */
export function useSharedSetup(project: string) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'shared-setup', project],
    queryFn: ({ signal }) => api.getSharedSetup(project, signal),
    refetchOnWindowFocus: true,
  });
}

/** For pairs of rules that an agent found: they are in the setup and in the plan then. */
export function useRefreshSharedSetup(project: string) {
  const client = useQueryClient();
  return useCallback(
    () =>
      Promise.all(
        ['shared-setup', 'shared-plan'].map((of) =>
          client.invalidateQueries({ queryKey: [...CODING_KEY, of, project] })
        )
      ),
    [client, project]
  );
}

/** What the files become. The last answer stays while the next one is on its way. */
export function useSharedPlan(project: string, choices: CodingSharedChoices) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'shared-plan', project, choices],
    queryFn: ({ signal }) => api.planSharedSetup(project, choices, signal),
    placeholderData: keepPreviousData,
    refetchOnWindowFocus: true,
  });
}

export const useChangeSharedSetup = (project: string) =>
  useCodingMutation((api, body: CodingSharedChange) => api.changeSharedSetup(project, body));

const HELPERS_KEY = [...CODING_KEY, 'helpers'];
const REPAIRS_KEY = [...CODING_KEY, 'repairs'];
const repairKey = (id: string) => [...CODING_KEY, 'repair', id];

/** Which agents can do work here. The person can sign in or out in a terminal at any time. */
export function useCodingHelpers() {
  const api = useCodingApi();
  return useQuery({
    queryKey: HELPERS_KEY,
    queryFn: ({ signal }) => api.listHelpers(signal),
    staleTime: FRESH_MS,
    refetchOnWindowFocus: true,
  });
}

export function useSetHelperKey() {
  const client = useQueryClient();
  const api = useCodingApi();
  return useMutation({
    mutationFn: ({ agent, key }: { agent: CodingAgentId; key: string }) =>
      api.setHelperKey(agent, key),
    onSuccess: (helpers) => client.setQueryData(HELPERS_KEY, helpers),
  });
}

export function useCodingRepairs() {
  const api = useCodingApi();
  return useQuery({
    queryKey: REPAIRS_KEY,
    queryFn: ({ signal }) => api.listRepairs(signal),
    staleTime: FRESH_MS,
    refetchInterval: ({ state }) =>
      state.data?.repairs.some((repair) => repair.state === 'working')
        ? REPAIR_POLL_MS
        : GROWS.refetchInterval,
    meta: GROWS.meta, // Another window can start or end one.
  });
}

/** One repair with its files, which the list leaves out. */
export function useCodingRepair(id: string, enabled: boolean) {
  const api = useCodingApi();
  return useQuery({
    queryKey: repairKey(id),
    queryFn: ({ signal }) => api.getRepair(id, signal),
    enabled,
  });
}

/** What a repair would work on. Another agent or Git can change that at any time. */
export function useRepairFiles(skills: readonly string[]) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'repair-files', skills],
    queryFn: ({ signal }) => api.listRepairFiles(skills, signal),
    staleTime: 0,
  });
}

/** Puts the new state of a repair on the page before the list comes again. */
function showRepair(client: QueryClient, repair: CodingRepair) {
  // An answer that is on its way can be older than this, and would hide it until the next one.
  void client.cancelQueries({ queryKey: REPAIRS_KEY });
  client.setQueryData(repairKey(repair.id), repair);
  client.setQueryData<CodingRepairList>(REPAIRS_KEY, (list) => ({
    repairs: [repair, ...(list?.repairs ?? []).filter(({ id }) => id !== repair.id)],
  }));
}

/** For a line that an agent wrote: it is the change of its claim then. */
export function useRefreshClaims() {
  const client = useQueryClient();
  return useCallback(
    () => client.invalidateQueries({ queryKey: [...CODING_KEY, 'claims'] }),
    [client]
  );
}

export function useStartRepair() {
  const client = useQueryClient();
  const api = useCodingApi();
  return useMutation({
    mutationFn: (body: CodingRepairRequest) => api.startRepair(body),
    onSuccess: (repair) => showRepair(client, repair),
  });
}

export function useChangeRepair(id: string) {
  const client = useQueryClient();
  return useCodingMutation(async (api, body: CodingRepairChange) => {
    const repair = await api.changeRepair(id, body);
    showRepair(client, repair);
    return repair;
  });
}

export const useReviewCodingFinding = (id: string) =>
  useCodingMutation((api, body: CodingReviewRequest) => api.reviewFinding(id, body));
