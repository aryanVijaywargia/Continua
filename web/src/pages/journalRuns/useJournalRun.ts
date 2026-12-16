import { useQuery } from '@tanstack/react-query';
import { fetchRun } from '../../api/client';
import { ENGINE_RUNS_POLL_MS } from '../engineRuns/engineRunsView';
import { isRunLive } from './journalRunsView';

/** An engine v2 run with its steps. It polls while the run can change. */
export function useJournalRun(runId: string | undefined) {
  return useQuery({
    queryKey: ['journal-run', runId],
    queryFn: () => fetchRun(runId!),
    enabled: Boolean(runId),
    refetchInterval: (query) =>
      query.state.data && isRunLive(query.state.data) ? ENGINE_RUNS_POLL_MS : false,
  });
}
