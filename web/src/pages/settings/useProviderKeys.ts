import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  fetchAIProviders,
  fetchAISettings,
  fetchSemanticSettings,
  setAIProviderKey,
  type AIProviderKeyUpdate,
} from '../../api/client';
import { AI_PROVIDERS_KEY, AI_SETTINGS_KEY } from '../../components/ai/aiSetup';
import { useAIEnabled } from '../../hooks/useAIEnabled';

const SEMANTIC_KEY = 'ai-semantic';
const SIGN_IN_POLL_MS = 1000;

/**
 * The model providers and the state of their keys. It waits for the queries of the two forms: the
 * server reads the keys in use for them, and the list is correct for these keys after that.
 *
 * Call it, as those queries, only in the sections of the page, which mount together: a component
 * that mounts later would make the server read the keys again.
 */
export function useProviderKeys(projectId?: string) {
  const enabled = useAIEnabled();
  const settings = useQuery({
    queryKey: [...AI_SETTINGS_KEY, projectId ?? null],
    queryFn: fetchAISettings,
    enabled,
  });
  const semantic = useQuery({
    queryKey: [SEMANTIC_KEY, projectId ?? null],
    queryFn: fetchSemanticSettings,
    enabled: settings.data !== undefined,
  });
  return useQuery({
    queryKey: AI_PROVIDERS_KEY,
    queryFn: fetchAIProviders,
    enabled: settings.isFetchedAfterMount && semantic.isFetchedAfterMount,
    // The provider sends the browser to the server, so only the server knows when that is done.
    refetchInterval: ({ state }) =>
      state.data?.sign_ins.some(({ pending }) => pending) ? SIGN_IN_POLL_MS : false,
  });
}

/**
 * Stores the key of a provider, or deletes it when it is empty. This is no useMutation, whose
 * cache would keep the key.
 */
export function useSetProviderKey() {
  const queryClient = useQueryClient();
  const refresh = (queryKey: string[]) => void queryClient.invalidateQueries({ queryKey });
  return async (provider: string, update: AIProviderKeyUpdate) => {
    queryClient.setQueryData(AI_PROVIDERS_KEY, await setAIProviderKey(provider, update));
    refresh(AI_SETTINGS_KEY);
    refresh([SEMANTIC_KEY]);
  };
}
