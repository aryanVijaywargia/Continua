import { useEffect, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ApiError,
  fetchTimelineEvents,
  TimelineEvent,
  TimelineResponse,
  TimelineTraceStatus,
} from '../api/client';
import { mergeTimelineEvents } from '../utils/timeline';

const TIMELINE_PAGE_LIMIT = 100;
const TEST_TIMELINE_POLL_INTERVAL_MS = 25;
export const TIMELINE_POLL_INTERVAL_MS =
  import.meta.env.MODE === 'test' ? TEST_TIMELINE_POLL_INTERVAL_MS : 3000;
/**
 * Fallback refresh for the span list of a running trace. A poll with new events
 * refreshes the list at once; this interval catches span updates that add no
 * timeline event, such as new output or token counts on a running span.
 */
export const RUNNING_SPANS_REFRESH_INTERVAL_MS = 15_000;

interface TimelineSnapshot {
  events: TimelineEvent[];
  traceStatus: TimelineTraceStatus;
  pollCursor: string | null;
}

type TimelinePollResult =
  | { kind: 'page'; page: TimelineResponse }
  | { kind: 'resync'; snapshot: TimelineSnapshot };

export function useTraceTimeline(traceId: string, projectId?: string) {
  const [timelineSnapshot, setTimelineSnapshot] = useState<TimelineSnapshot | null>(null);
  const [needsTerminalRefresh, setNeedsTerminalRefresh] = useState(false);
  const queryClient = useQueryClient();
  const projectQueryKey = projectId ?? null;

  useEffect(() => {
    setTimelineSnapshot(null);
    setNeedsTerminalRefresh(false);
  }, [traceId, projectQueryKey]);

  const timelineBootstrapQuery = useQuery({
    queryKey: ['timeline', traceId, projectQueryKey, 'bootstrap'],
    queryFn: () => fetchFullTimelineSnapshot(traceId, projectId),
    refetchOnWindowFocus: false,
  });

  useEffect(() => {
    if (!timelineBootstrapQuery.data) {
      return;
    }

    setTimelineSnapshot(timelineBootstrapQuery.data);
    setNeedsTerminalRefresh(false);
  }, [timelineBootstrapQuery.data]);

  const pollingEnabled =
    timelineSnapshot?.traceStatus === 'RUNNING' &&
    !needsTerminalRefresh;

  const timelinePollQuery = useQuery({
    queryKey: [
      'timeline',
      traceId,
      projectQueryKey,
      'poll',
      timelineSnapshot?.pollCursor ?? 'head',
    ],
    queryFn: () => pollTimeline(traceId, projectId, timelineSnapshot?.pollCursor ?? undefined),
    enabled: pollingEnabled,
    refetchInterval: pollingEnabled ? TIMELINE_POLL_INTERVAL_MS : false,
    refetchOnWindowFocus: false,
  });

  useEffect(() => {
    if (!timelinePollQuery.data) {
      return;
    }

    if (timelinePollQuery.data.kind === 'resync') {
      void Promise.all([
        queryClient.invalidateQueries({ queryKey: ['trace', traceId, projectQueryKey] }),
        queryClient.invalidateQueries({ queryKey: ['spans', traceId, projectQueryKey] }),
      ]);
      setTimelineSnapshot(timelinePollQuery.data.snapshot);
      return;
    }

    const pollResult = timelinePollQuery.data.page;

    if (pollResult.trace_status !== 'RUNNING') {
      void Promise.all([
        queryClient.invalidateQueries({ queryKey: ['trace', traceId, projectQueryKey] }),
        queryClient.invalidateQueries({ queryKey: ['spans', traceId, projectQueryKey] }),
      ]);
      setNeedsTerminalRefresh(true);
    } else if (pollResult.events.length > 0) {
      void queryClient.invalidateQueries({ queryKey: ['spans', traceId, projectQueryKey] });
    }

    setTimelineSnapshot((current) => {
      if (!current) {
        return current;
      }

      return {
        events: mergeTimelineEvents(current.events, pollResult.events),
        traceStatus: pollResult.trace_status,
        pollCursor: pollResult.poll_cursor ?? current.pollCursor,
      };
    });
  }, [projectQueryKey, queryClient, timelinePollQuery.data, traceId]);

  const timelineTerminalRefreshQuery = useQuery({
    queryKey: [
      'timeline',
      traceId,
      projectQueryKey,
      'terminal-refresh',
      needsTerminalRefresh,
    ],
    queryFn: () => fetchFullTimelineSnapshot(traceId, projectId),
    enabled: needsTerminalRefresh,
    refetchOnWindowFocus: false,
    retry: false,
  });

  useEffect(() => {
    if (!timelineTerminalRefreshQuery.data) {
      return;
    }

    setTimelineSnapshot(timelineTerminalRefreshQuery.data);
    setNeedsTerminalRefresh(false);
  }, [timelineTerminalRefreshQuery.data]);

  return {
    events: timelineSnapshot?.events ?? [],
    traceStatus: timelineSnapshot?.traceStatus ?? null,
    hasSnapshot: timelineSnapshot !== null,
    isLive: pollingEnabled,
    isLoading: !timelineSnapshot && timelineBootstrapQuery.isLoading,
    /** Loads the full timeline again, for a Retry after the page failed to load. */
    refetch: timelineBootstrapQuery.refetch,
    /** True while the full timeline loads, the first time or after `refetch`. */
    isFetching: timelineBootstrapQuery.isFetching,
    error: queryErrorMessage(
      selectTimelineError(
        timelineSnapshot,
        timelineBootstrapQuery.error,
        timelinePollQuery.error,
        timelineTerminalRefreshQuery.error
      )
    ),
  };
}

/**
 * Fetch the events after the poll cursor. If the server rejects the cursor, polling it
 * again would fail forever, so start over from a full snapshot instead.
 */
async function pollTimeline(
  traceId: string,
  projectId: string | undefined,
  after: string | undefined
): Promise<TimelinePollResult> {
  try {
    const page = await fetchTimelineEvents(traceId, {
      project_id: projectId,
      after,
      limit: TIMELINE_PAGE_LIMIT,
    });
    return { kind: 'page', page };
  } catch (error) {
    if (!(error instanceof ApiError && error.code === 'invalid_cursor')) {
      throw error;
    }
    return { kind: 'resync', snapshot: await fetchFullTimelineSnapshot(traceId, projectId) };
  }
}

async function fetchFullTimelineSnapshot(
  traceId: string,
  projectId?: string
): Promise<TimelineSnapshot> {
  let after: string | undefined;
  let hasMore = true;
  let pollCursor: string | null = null;
  let traceStatus: TimelineTraceStatus = 'RUNNING';
  let events: TimelineEvent[] = [];

  while (hasMore) {
    const page = await fetchTimelineEvents(traceId, {
      project_id: projectId,
      after,
      limit: TIMELINE_PAGE_LIMIT,
    });

    events = mergeTimelineEvents(events, page.events);
    traceStatus = page.trace_status;

    if (page.poll_cursor) {
      pollCursor = page.poll_cursor;
    }
    hasMore = page.has_more && Boolean(page.next_cursor);
    if (hasMore) {
      after = page.next_cursor ?? undefined;
    }
  }

  return {
    events,
    traceStatus,
    pollCursor,
  };
}

function selectTimelineError(
  timelineSnapshot: TimelineSnapshot | null,
  bootstrapError: unknown,
  pollError: unknown,
  terminalRefreshError: unknown
): unknown {
  if (!timelineSnapshot) {
    return bootstrapError ?? terminalRefreshError;
  }

  return pollError ?? terminalRefreshError;
}

function queryErrorMessage(error: unknown): string | null {
  if (!error) {
    return null;
  }
  if (error instanceof Error) {
    return error.message;
  }
  return 'Unknown timeline error';
}
