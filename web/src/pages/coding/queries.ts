import {
  keepPreviousData,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import type {
  CodingAgentId,
  CodingApi,
  CodingDecisionRequest,
  CodingSessionsQuery,
} from '../../api/coding';
import { useCodingApi } from './CodingApiContext';

const IMPORT_POLL_MS = 300;
const STEP_PAGE_SIZE = 200;
/** Every query of the section starts with this key, so one call can refresh them all. */
const CODING_KEY = ['coding'] as const;

export function useCodingStatus() {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'status'],
    queryFn: () => api.getStatus(),
    refetchInterval: (query) => (query.state.data?.state === 'importing' ? IMPORT_POLL_MS : false),
  });
}

/** `sessionsRead` makes the list grow while the first import runs. */
export function useCodingSessions(query: CodingSessionsQuery, sessionsRead?: number) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'sessions', query, sessionsRead],
    queryFn: () => api.listSessions(query),
    placeholderData: keepPreviousData,
  });
}

export function useCodingSession(id: string) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'session', id],
    queryFn: () => api.getSession(id),
  });
}

/** The steps of one request, or of one subagent, page by page. */
export function useCodingSteps(
  sessionId: string,
  lane: { request_id: string } | { subagent_id: string }
) {
  const api = useCodingApi();
  return useInfiniteQuery({
    queryKey: [...CODING_KEY, 'steps', sessionId, lane],
    queryFn: ({ pageParam }) =>
      api.listSteps(sessionId, { ...lane, after: pageParam, limit: STEP_PAGE_SIZE }),
    initialPageParam: 0,
    getNextPageParam: (page) => page.next_after,
  });
}

export function useCodingStepText(stepId: string) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'step-text', stepId],
    queryFn: () => api.getStepText(stepId),
  });
}

export function useCodingRequestText(requestId: string, enabled: boolean) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'request-text', requestId],
    queryFn: () => api.getRequestText(requestId),
    enabled,
  });
}

export function useCodingFindings() {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'findings'],
    queryFn: () => api.listFindings(),
  });
}

export function useCodingFinding(id: string) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'finding', id],
    queryFn: () => api.getFinding(id),
  });
}

export function useCodingExtensions(query: { agent?: CodingAgentId; repository?: string }) {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'extensions', query],
    queryFn: () => api.listExtensions(query),
    placeholderData: keepPreviousData,
  });
}

export function useCodingHealth() {
  const api = useCodingApi();
  return useQuery({
    queryKey: [...CODING_KEY, 'health'],
    queryFn: () => api.getHealth(),
  });
}

/** A change on the server; the pages read their data again after it. */
function useCodingMutation<Input, Output>(run: (api: CodingApi, input: Input) => Promise<Output>) {
  const api = useCodingApi();
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: Input) => run(api, input),
    // Not awaited, so a page can leave a deleted session before anything asks for it again.
    onSuccess: () => void client.invalidateQueries({ queryKey: CODING_KEY }),
  });
}

export const useGiveConsent = () =>
  useCodingMutation((api, body: Parameters<CodingApi['giveConsent']>[0]) => api.giveConsent(body));

export const useUpdateCodingSettings = () =>
  useCodingMutation((api, body: Parameters<CodingApi['updateSettings']>[0]) =>
    api.updateSettings(body)
  );

export const useDeleteCodingData = () =>
  useCodingMutation<void, void>((api) => api.deleteData());

export const useDeleteCodingSession = () =>
  useCodingMutation((api, id: string) => api.deleteSession(id));

export const useDecideCodingFinding = (id: string) =>
  useCodingMutation((api, body: CodingDecisionRequest) => api.decideFinding(id, body));
