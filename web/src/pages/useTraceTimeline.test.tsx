import { type ReactNode } from 'react';
import { renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError, fetchTimelineEvents, type TimelineResponse } from '../api/client';
import { createTimelineEvent } from '../test/traceFixtures';
import { useTraceTimeline } from './useTraceTimeline';

vi.mock('../api/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api/client')>()),
  fetchTimelineEvents: vi.fn(),
}));

const fetchTimelineEventsMock = vi.mocked(fetchTimelineEvents);

function wrapper({ children }: { children: ReactNode }) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { gcTime: Infinity, retry: false } },
  });
  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

function timelinePage(overrides: Partial<TimelineResponse>): TimelineResponse {
  return { events: [], trace_status: 'RUNNING', has_more: false, ...overrides };
}

afterEach(() => {
  vi.clearAllMocks();
});

describe('useTraceTimeline', () => {
  it('starts over from a full snapshot when the server rejects the poll cursor', async () => {
    const synthetic = (eventType: 'span_started' | 'span_failed') =>
      createTimelineEvent({
        id: `alpha:${eventType}`,
        span_id: 'alpha',
        source: 'synthetic',
        event_type: eventType,
      });
    const started = synthetic('span_started');
    const failed = synthetic('span_failed');
    let bootstraps = 0;
    fetchTimelineEventsMock.mockImplementation(async (_traceId, options = {}) => {
      if (options.after === 'stale-cursor') {
        throw new ApiError(400, 'invalid_cursor', 'Invalid cursor');
      }
      if (options.after === undefined) {
        bootstraps += 1;
        return bootstraps === 1
          ? timelinePage({ events: [started], poll_cursor: 'stale-cursor' })
          : timelinePage({ events: [started, failed], poll_cursor: 'fresh-cursor' });
      }
      return timelinePage({ poll_cursor: options.after });
    });

    const { result } = renderHook(() => useTraceTimeline('trace-1'), { wrapper });

    await waitFor(() => {
      expect(result.current.events.map((event) => event.id)).toEqual([
        'alpha:span_started',
        'alpha:span_failed',
      ]);
    });
    await waitFor(() => {
      expect(fetchTimelineEventsMock).toHaveBeenCalledWith(
        'trace-1',
        expect.objectContaining({ after: 'fresh-cursor' })
      );
    });
    const staleCursorPolls = fetchTimelineEventsMock.mock.calls.filter(
      ([, options]) => options?.after === 'stale-cursor'
    );
    expect(staleCursorPolls).toHaveLength(1);
    expect(result.current.error).toBeNull();
    expect(result.current.isLive).toBe(true);
  });
});
