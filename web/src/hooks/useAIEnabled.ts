import { queryOptions, useQuery } from '@tanstack/react-query';
import { fetchServerHealth } from '../api/client';

export const serverHealthQueryOptions = queryOptions({
  queryKey: ['server-health'],
  queryFn: fetchServerHealth,
  staleTime: Infinity,
});

/**
 * Whether the server has the AI features (no CONTINUA_AI_DISABLED). The health
 * answer tells, so a server without them gets no AI request, and the AI
 * settings, which read the API key, wait until the user opens an AI surface.
 */
export function useAIEnabled(enabled = true): boolean {
  return useQuery({ ...serverHealthQueryOptions, enabled }).data?.ai ?? false;
}
