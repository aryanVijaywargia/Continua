import { useQuery } from '@tanstack/react-query';
import { fetchServerHealth } from '../api/client';

/**
 * Whether the server has the AI features (CONTINUA_AI_PREVIEW). The health
 * answer tells, so a server without them gets no AI request, and the AI
 * settings, which read the API key, wait until the user opens an AI surface.
 */
export function useAIEnabled(enabled = true): boolean {
  const healthQuery = useQuery({
    queryKey: ['server-health'],
    queryFn: fetchServerHealth,
    enabled,
    staleTime: Infinity,
  });
  return healthQuery.data?.ai ?? false;
}
