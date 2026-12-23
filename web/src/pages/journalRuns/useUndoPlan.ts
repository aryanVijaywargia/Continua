import { useQuery, useQueryClient } from '@tanstack/react-query';
import { fetchUndoPlan, type RunDetail } from '../../api/client';
import { undoPollMs } from './undoView';

/** The undo of the run. A run without a write has none. It polls while the plan is open. */
export function useUndoPlan(run: RunDetail) {
  return useQuery({
    queryKey: ['journal-run-undo', run.id],
    queryFn: () => fetchUndoPlan(run.id),
    enabled: run.steps.some((step) => step.effect === 'write'),
    refetchInterval: (query) => (query.state.data ? undoPollMs(query.state.data) : false),
  });
}

/** Reads the undo and the steps of the runs again, after a change of an undo. */
export function useRefreshUndo() {
  const queryClient = useQueryClient();
  return () =>
    Promise.all(
      ['journal-run', 'journal-run-undo'].map((key) =>
        queryClient.invalidateQueries({ queryKey: [key] })
      )
    );
}
