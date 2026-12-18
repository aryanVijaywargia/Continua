import { useQuery } from '@tanstack/react-query';
import { fetchJournalPayload, type JsonValue, type PayloadRef } from '../../api/client';

/**
 * The value of a payload ref of the journal: the inline value, or the value that its hash
 * names, loaded at once. `value` is undefined while it loads, and when there is no ref.
 */
export function usePayloadValue(ref: PayloadRef | undefined) {
  const sha256 = ref?.sha256;
  const query = useQuery({
    queryKey: ['journal-payload', sha256],
    queryFn: () => fetchJournalPayload(sha256!),
    enabled: sha256 !== undefined,
    // The hash names the value, so it never changes.
    staleTime: Infinity,
  });
  if (!ref) {
    return { error: null, loading: false, value: undefined };
  }
  if (sha256 === undefined) {
    return { error: null, loading: false, value: (ref.value ?? null) as JsonValue };
  }
  return { error: query.error, loading: query.isPending, value: query.data };
}
