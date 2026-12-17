import { useQuery } from '@tanstack/react-query';
import { fetchRun } from '../../api/client';
import { runPollMs } from './journalRunsView';

/** An engine v2 run with its steps. It polls while the run can change. */
export function useJournalRun(runId: string | undefined) {
  return useQuery({
    queryKey: ['journal-run', runId],
    queryFn: () => fetchRun(runId!),
    enabled: Boolean(runId),
    refetchInterval: (query) => (query.state.data ? runPollMs(query.state.data) : false),
  });
}
