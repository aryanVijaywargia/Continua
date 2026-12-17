import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { fetchJournalPayload, type PayloadRef } from '../../api/client';

/**
 * The full value that a step's payload ref names by hash, loaded from the journal when
 * the user asks for it. A span keeps at most the first part of such a value.
 */
export function useFullPayload(ref: PayloadRef | undefined) {
  const [requested, setRequested] = useState(false);
  const sha256 = ref?.sha256;
  const query = useQuery({
    queryKey: ['journal-payload', sha256],
    queryFn: () => fetchJournalPayload(sha256!),
    enabled: requested && sha256 !== undefined,
    // The hash names the value, so it never changes.
    staleTime: Infinity,
  });
  return {
    error: query.error,
    load: () => (requested ? void query.refetch() : setRequested(true)),
    loading: query.isFetching,
    value: requested ? query.data : undefined,
  };
}
