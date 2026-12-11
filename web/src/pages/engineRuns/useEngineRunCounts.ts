import { useQueries } from '@tanstack/react-query';
import { fetchTraces } from '../../api/client';
import {
  ENGINE_RUN_COUNTS_POLL_MS,
  PRIMARY_STATUS_TABS,
  RARE_STATUS_TABS,
  hasRareStatusRuns,
  type EngineRunsTab,
} from './engineRunsView';

const COUNTED_FIRST: readonly EngineRunsTab[] = ['all', ...PRIMARY_STATUS_TABS];

/**
 * The run count for each status tab, one `limit=1` list request each,
 * refreshed every 30s. The rarer statuses are counted only while some runs
 * have one. The selected tab shows the total of the list it polls with.
 */
export function useEngineRunCounts({
  listTotal,
  poll,
  projectId,
  selectedTab,
}: {
  /** The selected list's total; undefined while it loads. */
  listTotal: number | undefined;
  poll: boolean;
  projectId?: string;
  selectedTab: EngineRunsTab;
}): Partial<Record<EngineRunsTab, number>> {
  const countQuery = (tab: EngineRunsTab, enabled = true) => ({
    queryKey: ['engine-runs', projectId ?? null, 'count', tab],
    queryFn: async () => {
      const page = await fetchTraces({
        engine_only: true,
        engine_run_status: tab === 'all' ? undefined : tab,
        limit: 1,
      });
      return page.total;
    },
    enabled,
    refetchInterval: poll ? ENGINE_RUN_COUNTS_POLL_MS : (false as const),
  });

  const counts: Partial<Record<EngineRunsTab, number>> = {};
  const firstQueries = useQueries({ queries: COUNTED_FIRST.map((tab) => countQuery(tab)) });
  COUNTED_FIRST.forEach((tab, index) => {
    counts[tab] = firstQueries[index].data;
  });

  const countRare = hasRareStatusRuns(counts);
  const rareQueries = useQueries({
    queries: RARE_STATUS_TABS.map((status) => countQuery(status, countRare)),
  });
  RARE_STATUS_TABS.forEach((status, index) => {
    counts[status] = countRare ? rareQueries[index].data : undefined;
  });

  if (listTotal !== undefined) {
    counts[selectedTab] = listTotal;
  }
  return counts;
}
