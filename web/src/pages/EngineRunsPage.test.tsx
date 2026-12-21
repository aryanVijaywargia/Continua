import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  MemoryRouter,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from 'react-router-dom';
import {
  type EngineHistoryEvent,
  type EnginePendingWorkResponse,
  type Trace,
  type TraceDetail,
} from '../api/client';
import { TRACE_ONE } from '../test/traceFixtures';
import { ThemeProvider } from '../hooks/ThemeProvider';
import { formatRelativeTime } from '../utils/format';
import { DEFAULT_PAGE_SIZE } from '../utils/pagination';
import { jsonResponse, readRequestUrl, type RequestInput } from './testUtils';
import { EngineRunsPage } from './EngineRunsPage';

let fetchMock: ReturnType<typeof vi.fn>;

const ENGINE_TRACE: Trace = {
  ...TRACE_ONE,
  id: 'engine-trace-1',
  name: 'Darklaunch run',
  error_count: 0,
  engine: {
    run_id: '123e4567-e89b-12d3-a456-426614174100',
    definition_name: 'darklaunch.demo',
    definition_version: 'v1',
    projection_state: 'up_to_date',
    instance_key: 'darklaunch-1',
    status: 'QUEUED',
    pending_work: {
      pending_activity_tasks: 0,
      pending_inbox_items: 0,
    },
    updated_at: '2026-03-14T10:00:03.000Z',
  },
};

const QUARANTINED_ENGINE_TRACE: Trace = {
  ...ENGINE_TRACE,
  id: 'engine-trace-quarantined',
  engine: {
    ...ENGINE_TRACE.engine!,
    status: 'QUARANTINED',
    wait_state: {
      kind: 'replay_mismatch',
      expected_type: 'activity_scheduled',
      expected_key: 'charge-card',
      actual_type: 'timer_started',
      actual_key: 'timeout',
      detail: 'replay produced a different next event',
    },
  },
};

const RUNNING_ENGINE_TRACE: Trace = {
  ...ENGINE_TRACE,
  id: 'engine-trace-running',
  engine: {
    ...ENGINE_TRACE.engine!,
    run_id: '123e4567-e89b-12d3-a456-426614174110',
    definition_name: 'checkout',
    definition_version: 'v3',
    instance_key: 'order-42',
    status: 'RUNNING',
    wait_state: { kind: 'activity', activity_key: 'charge-1', activity_type: 'charge_card' },
    pending_work: { pending_activity_tasks: 1, pending_inbox_items: 0 },
  },
};

const FAILED_ENGINE_TRACE: Trace = {
  ...ENGINE_TRACE,
  id: 'engine-trace-failed',
  engine: {
    ...ENGINE_TRACE.engine!,
    run_id: '123e4567-e89b-12d3-a456-426614174120',
    instance_key: 'refund-7',
    status: 'FAILED',
  },
};

const HISTORY_EVENTS: EngineHistoryEvent[] = [
  {
    id: 1,
    sequence_no: 1,
    event_type: 'workflow.started',
    payload: {},
    created_at: '2026-03-14T10:00:00.000Z',
  },
  {
    id: 2,
    sequence_no: 2,
    event_type: 'activity.scheduled',
    payload: { activity_key: 'charge-1', activity_type: 'charge_card' },
    created_at: '2026-03-14T10:00:00.004Z',
  },
  {
    id: 3,
    sequence_no: 3,
    event_type: 'activity.retry_scheduled',
    payload: {
      activity_key: 'charge-1',
      activity_type: 'charge_card',
      failed_attempt: 1,
      error_code: 'timeout',
    },
    created_at: '2026-03-14T10:00:02.004Z',
  },
];

const DEFINITIONS = [
  {
    definition_name: 'defA',
    definition_version: 'v1',
    enabled: true,
    live: true,
    runtime_published_at: '2026-03-10T10:00:00.000Z',
    published_at: '2026-03-10T09:00:00.000Z',
  },
  {
    definition_name: 'defA',
    definition_version: 'v2',
    enabled: true,
    live: true,
    runtime_published_at: '2026-03-11T10:00:00.000Z',
    published_at: '2026-03-11T09:00:00.000Z',
  },
  {
    definition_name: 'defA',
    definition_version: 'v0',
    enabled: true,
    live: false,
    runtime_published_at: '2026-03-09T10:00:00.000Z',
    published_at: '2026-03-09T09:00:00.000Z',
  },
  {
    definition_name: 'defB',
    definition_version: 'v9',
    enabled: true,
    live: true,
    runtime_published_at: '2026-03-12T10:00:00.000Z',
    published_at: '2026-03-12T09:00:00.000Z',
  },
  {
    definition_name: 'legacy',
    definition_version: 'v0',
    enabled: true,
    live: false,
    runtime_published_at: '2026-03-09T10:00:00.000Z',
    published_at: '2026-03-09T09:00:00.000Z',
  },
];

function LocationProbe() {
  const location = useLocation();
  const navigate = useNavigate();
  const state = location.state as { returnTo?: string } | null;

  return (
    <>
      <div data-testid="probe-pathname">{location.pathname}</div>
      <div data-testid="probe-search">{location.search}</div>
      <div data-testid="probe-return-to">{state?.returnTo}</div>
      <button type="button" onClick={() => navigate(-1)}>
        Probe back
      </button>
    </>
  );
}

function renderEngineRunsPage(initialEntry = '/engine/runs') {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        gcTime: Infinity,
        retry: false,
      },
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ThemeProvider>
        <MemoryRouter initialEntries={[initialEntry]}>
          <Routes>
            <Route
              path="/engine/runs"
              element={
                <>
                  <EngineRunsPage />
                  <LocationProbe />
                </>
              }
            />
            <Route path="/traces/:traceId" element={<LocationProbe />} />
          </Routes>
        </MemoryRouter>
      </ThemeProvider>
    </QueryClientProvider>
  );
}

type Handler = (url: URL, init?: RequestInit) => Promise<Response> | Response;

/** The page asks for each tab count with limit=1; the list asks for a full page. */
function isListRequest(url: URL): boolean {
  return url.pathname === '/api/traces' && url.searchParams.get('limit') !== '1';
}

function requestedUrls(): URL[] {
  return fetchMock.mock.calls.map(
    ([input]) => new URL(readRequestUrl(input as RequestInput), 'http://localhost')
  );
}

function countRequests(): URL[] {
  return requestedUrls().filter(
    (url) => url.pathname === '/api/traces' && url.searchParams.get('limit') === '1'
  );
}

function pendingWorkFor(trace: Trace): EnginePendingWorkResponse {
  const wait = trace.engine?.wait_state;
  return {
    run_id: trace.engine!.run_id,
    current_wait: wait ?? null,
    activities:
      wait?.kind === 'activity'
        ? [
            {
              task_id: 'task-1',
              activity_key: wait.activity_key as string,
              activity_type: wait.activity_type as string,
              status: 'claimed',
              available_at: '2026-03-14T10:00:04.000Z',
              attempt_count: 2,
              execution_target: 'local',
              claimed_by: 'worker-7f2c',
            },
          ]
        : [],
    timers: [],
    signals: [],
    pending_activity_tasks: wait?.kind === 'activity' ? 1 : 0,
    pending_inbox_items: 0,
  };
}

function mockEngineRequests({
  traces = [ENGINE_TRACE],
  total = traces.length,
  details = {},
  list,
  definitions = () => jsonResponse({ definitions: DEFINITIONS }),
  history = () => jsonResponse({ events: HISTORY_EVENTS, has_more: false }),
  instance,
  start,
}: {
  traces?: Trace[];
  total?: number;
  details?: Record<string, TraceDetail>;
  list?: Handler;
  definitions?: Handler;
  history?: Handler;
  instance?: Handler;
  start?: Handler;
} = {}) {
  fetchMock.mockImplementation((input: RequestInput, init?: RequestInit) => {
    const url = new URL(readRequestUrl(input), 'http://localhost');
    const method = init?.method ?? 'GET';

    if (url.pathname === '/api/traces') {
      if (list && isListRequest(url)) {
        return list(url, init);
      }
      const status = url.searchParams.get('engine_run_status');
      const matched = status
        ? traces.filter((trace) => trace.engine?.status?.toLowerCase() === status)
        : traces;
      return jsonResponse({ traces: matched, total: status ? matched.length : total });
    }
    const traceMatch = url.pathname.match(/^\/api\/traces\/([^/]+)$/);
    if (traceMatch) {
      const trace = traces.find((item) => item.id === traceMatch[1]);
      const detail =
        details[traceMatch[1]] ??
        (trace ? { ...trace, engine: { ...trace.engine!, created_at: trace.started_at } } : null);
      return detail
        ? jsonResponse(detail)
        : jsonResponse({ code: 'not_found', message: 'Trace not found' }, 404);
    }
    if (url.pathname === '/v1/engine/health') {
      return jsonResponse({
        generated_at: '2026-03-14T10:00:05.000Z',
        projector: { lag_rows: 0, runs_catching_up: 0 },
        queues: { runs_ready: 0, activity_tasks_pending: 1, inbox_pending: 0 },
        workers: [
          {
            id: 'worker-7f2c',
            last_claim_at: '2026-03-14T10:00:04.000Z',
            active_leases: 1,
            expired_leases: 0,
            status: 'active',
          },
          {
            id: 'worker-91ab',
            last_claim_at: '2026-03-14T09:00:00.000Z',
            active_leases: 0,
            expired_leases: 0,
            status: 'stale',
          },
        ],
        retention: { summary_only_runs: 0, journal_expired_runs: 0 },
      });
    }
    const runMatch = url.pathname.match(/^\/v1\/engine\/runs\/([^/]+)\/(history|pending-work)$/);
    if (runMatch && method === 'GET') {
      if (runMatch[2] === 'history') {
        return history(url, init);
      }
      const trace = traces.find((item) => item.engine?.run_id === runMatch[1]);
      return trace
        ? jsonResponse(pendingWorkFor(trace))
        : jsonResponse({ code: 'not_found', message: 'Run not found' }, 404);
    }
    if (url.pathname === '/v1/engine/definitions' && method === 'GET') {
      return definitions(url, init);
    }
    if (/^\/v1\/engine\/instances\/[^/]+$/.test(url.pathname) && instance) {
      return instance(url, init);
    }
    if (url.pathname === '/v1/engine/runs' && method === 'POST' && start) {
      return start(url, init);
    }

    throw new Error(`Unhandled request: ${method} ${url.pathname}`);
  });
}

async function openStartDialog(user: ReturnType<typeof userEvent.setup>) {
  await screen.findByRole('table');
  await user.click(screen.getByRole('button', { name: 'Start run' }));
  return screen.findByRole('heading', { name: 'Start run' });
}

function selectedRunPanel() {
  return screen.findByRole('complementary', { name: 'Selected run' });
}

function currentSearch(): URLSearchParams {
  return new URLSearchParams(screen.getByTestId('probe-search').textContent ?? '');
}

beforeEach(() => {
  fetchMock = vi.fn();
  vi.stubGlobal('fetch', fetchMock);
  localStorage.clear();
});

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

describe('EngineRunsPage', () => {
  it('shows the journal runs, not this console, on a server without the Go engine (SQLite mode)', async () => {
    fetchMock.mockImplementation((input: RequestInput) => {
      const url = new URL(readRequestUrl(input), 'http://localhost');
      if (url.pathname.startsWith('/v1/engine')) {
        return jsonResponse(
          { code: 'engine_unavailable', message: 'Go workflows need Postgres.' },
          501
        );
      }
      return jsonResponse({ runs: [], total: 0 });
    });

    renderEngineRunsPage();

    expect(
      await screen.findByRole('heading', { name: 'No engine runs in this project' })
    ).toBeInTheDocument();
    expect(requestedUrls().map((url) => url.pathname)).toEqual(['/v1/engine/health', '/v1/runs']);
    expect(screen.queryByRole('button', { name: 'Start run' })).not.toBeInTheDocument();
  });

  it('keeps the Start run dialog and its input while engine health fails and is polled', async () => {
    mockEngineRequests();
    const serve = fetchMock.getMockImplementation()!;
    let healthRequests = 0;
    fetchMock.mockImplementation((input: RequestInput, init?: RequestInit) => {
      if (new URL(readRequestUrl(input), 'http://localhost').pathname !== '/v1/engine/health') {
        return serve(input, init);
      }
      healthRequests += 1;
      return healthRequests === 1
        ? jsonResponse({ code: 'internal_error', message: 'Failed to get engine health' }, 500)
        : new Promise(() => {}); // The next poll is still in flight.
    });
    const user = userEvent.setup();

    renderEngineRunsPage();
    await screen.findByRole('table');
    await openStartDialog(user);
    const input = screen.getByLabelText(/^Instance key/);
    await user.type(input, 'order-1');
    // The shell polls this query; a window focus starts the same request.
    act(() => {
      window.dispatchEvent(new Event('visibilitychange'));
    });

    await waitFor(() => expect(healthRequests).toBe(2));
    expect(input).toBeInTheDocument();
    expect(input).toHaveValue('order-1');
  });

  it('requests engine-only traces and renders engine status labels', async () => {
    mockEngineRequests();

    renderEngineRunsPage();

    const table = await screen.findByRole('table');
    expect(
      within(table).getByRole('link', { name: 'darklaunch.demo v1 darklaunch-1' })
    ).toBeInTheDocument();
    expect(within(table).getByText('Queued')).toBeInTheDocument();

    const listRequest = requestedUrls().find(isListRequest);
    expect(listRequest?.searchParams.get('engine_only')).toBe('true');
  });

  it('renders quarantined runs with a quarantined status label and mismatch wait summary', async () => {
    mockEngineRequests({ traces: [QUARANTINED_ENGINE_TRACE] });

    renderEngineRunsPage();

    const table = await screen.findByRole('table');
    const status = await within(table).findByText('Quarantined');
    const row = status.closest('tr');
    expect(row).not.toBeNull();
    const wait = within(row as HTMLTableRowElement).getByText(/Replay mismatch/);
    expect(wait).toHaveClass('text-err');
    expect(
      within(row as HTMLTableRowElement).queryByText(/Waiting on engine state/)
    ).not.toBeInTheDocument();
  });

  it('shows status tabs with counts and keeps rare statuses out until they have runs', async () => {
    mockEngineRequests({
      traces: [ENGINE_TRACE, RUNNING_ENGINE_TRACE, FAILED_ENGINE_TRACE, QUARANTINED_ENGINE_TRACE],
    });

    renderEngineRunsPage();

    const tablist = await screen.findByRole('tablist', { name: 'Run status' });
    await waitFor(() => {
      expect(within(tablist).getByRole('tab', { name: 'All 4' })).toBeInTheDocument();
    });
    expect(within(tablist).getByRole('tab', { name: 'All 4' })).toHaveAttribute(
      'aria-selected',
      'true'
    );
    await waitFor(() => {
      expect(
        within(tablist)
          .getAllByRole('tab')
          .map((tab) => tab.textContent)
      ).toEqual([
        'All 4',
        'Running 1',
        'Waiting 0',
        'Failed 1',
        'Completed 0',
        'Cancelled 0',
        'Queued 1',
        'Quarantined 1',
      ]);
    });
    expect(within(tablist).getByText('1', { selector: '#engine-runs-tab-failed span' })).toHaveClass(
      'text-err'
    );
    expect(countRequests()).toHaveLength(11);
  });

  it('counts the rarer statuses only while the common counts leave runs out', async () => {
    mockEngineRequests({ traces: [RUNNING_ENGINE_TRACE, FAILED_ENGINE_TRACE] });

    renderEngineRunsPage();

    const tablist = await screen.findByRole('tablist', { name: 'Run status' });
    await waitFor(() => {
      expect(within(tablist).getByRole('tab', { name: 'Cancelled 0' })).toBeInTheDocument();
    });
    expect(within(tablist).getAllByRole('tab')).toHaveLength(6);
    expect(countRequests().map((url) => url.searchParams.get('engine_run_status'))).toEqual([
      null,
      'running',
      'waiting',
      'failed',
      'completed',
      'cancelled',
    ]);
  });

  it('polls the tab counts every 30s and the selected list every 5s', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      mockEngineRequests({ traces: [RUNNING_ENGINE_TRACE, FAILED_ENGINE_TRACE] });

      renderEngineRunsPage('/engine/runs?engine_run_status=running');

      await screen.findByRole('table');
      await waitFor(() => expect(countRequests()).toHaveLength(6));
      expect(
        within(screen.getByRole('tablist', { name: 'Run status' })).getByRole('tab', {
          selected: true,
        })
      ).toHaveTextContent('Running 1');
      fetchMock.mockClear();

      await act(async () => {
        await vi.advanceTimersByTimeAsync(5_100);
      });
      expect(requestedUrls().filter(isListRequest).length).toBeGreaterThanOrEqual(1);
      expect(countRequests()).toHaveLength(0);

      await act(async () => {
        await vi.advanceTimersByTimeAsync(25_000);
      });
      expect(requestedUrls().filter(isListRequest).length).toBeGreaterThanOrEqual(5);
      expect(countRequests()).toHaveLength(6);
    } finally {
      vi.useRealTimers();
    }
  });

  it('filters runs by engine status through the URL-driven status tabs', async () => {
    const user = userEvent.setup();
    mockEngineRequests({
      traces: [ENGINE_TRACE, QUARANTINED_ENGINE_TRACE],
      total: DEFAULT_PAGE_SIZE + 1,
    });

    const firstRender = renderEngineRunsPage();

    await screen.findByRole('table');
    await user.click(screen.getByRole('button', { name: 'Next page' }));
    await waitFor(() => {
      expect(
        requestedUrls().some(
          (url) =>
            isListRequest(url) && url.searchParams.get('offset') === String(DEFAULT_PAGE_SIZE)
        )
      ).toBe(true);
    });

    await user.click(await screen.findByRole('tab', { name: /^Quarantined/ }));

    await waitFor(() => {
      const filteredRequest = requestedUrls().find(
        (url) =>
          isListRequest(url) && url.searchParams.get('engine_run_status') === 'quarantined'
      );
      expect(filteredRequest).toBeDefined();
      expect(['0', null]).toContain(filteredRequest?.searchParams.get('offset'));
    });
    expect(currentSearch().get('engine_run_status')).toBe('quarantined');
    expect(screen.getByRole('tab', { name: /^Quarantined/ })).toHaveAttribute(
      'aria-selected',
      'true'
    );

    await user.click(screen.getByRole('tab', { name: /^All/ }));
    await waitFor(() => {
      expect(currentSearch().has('engine_run_status')).toBe(false);
    });

    firstRender.unmount();
    fetchMock.mockClear();

    renderEngineRunsPage('/engine/runs?engine_run_status=quarantined');

    await waitFor(() => {
      const listRequest = requestedUrls().find(isListRequest);
      expect(listRequest?.searchParams.get('engine_run_status')).toBe('quarantined');
    });
    expect(await screen.findByRole('tab', { name: /^Quarantined/ })).toHaveAttribute(
      'aria-selected',
      'true'
    );
  });

  it('starts a status reached with Back at the first page', async () => {
    const user = userEvent.setup();
    mockEngineRequests({
      traces: [ENGINE_TRACE, QUARANTINED_ENGINE_TRACE],
      total: DEFAULT_PAGE_SIZE + 1,
    });

    renderEngineRunsPage('/engine/runs?engine_run_status=quarantined');

    await screen.findByRole('table');
    await user.click(screen.getByRole('tab', { name: /^All/ }));
    await user.click(await screen.findByRole('button', { name: 'Next page' }));
    await waitFor(() => {
      expect(
        requestedUrls().some(
          (url) =>
            isListRequest(url) && url.searchParams.get('offset') === String(DEFAULT_PAGE_SIZE)
        )
      ).toBe(true);
    });
    fetchMock.mockClear();

    await user.click(screen.getByRole('button', { name: 'Probe back' }));

    expect(currentSearch().get('engine_run_status')).toBe('quarantined');
    await screen.findByText('Showing 1-1 of 1');
    const listRequests = requestedUrls().filter(isListRequest);
    expect(listRequests.length).toBeGreaterThan(0);
    for (const url of listRequests) {
      expect(url.searchParams.get('offset')).toBeNull();
    }
  });

  it('sends engine_only with pagination params and renders the locked column order', async () => {
    mockEngineRequests();

    renderEngineRunsPage();

    await screen.findByRole('table');
    const requestUrl = requestedUrls().find(isListRequest);
    expect(requestUrl?.searchParams.get('engine_only')).toBe('true');
    expect(requestUrl?.searchParams.get('limit')).toBe(String(DEFAULT_PAGE_SIZE));
    expect(requestUrl?.searchParams.get('offset')).toBeNull();
    expect(
      screen.getAllByRole('columnheader').map((header) => header.textContent?.trim())
    ).toEqual(['Status', 'Run', 'Waits on', 'Pending work', 'Updated']);
  });

  it('summarizes the wait and pending work for each row', async () => {
    mockEngineRequests({ traces: [RUNNING_ENGINE_TRACE] });

    renderEngineRunsPage();

    const row = (await screen.findByText('order-42')).closest('tr') as HTMLElement;
    expect(within(row).getByText('activity charge_card')).toHaveAttribute(
      'title',
      'Waiting on activity: charge_card · charge-1'
    );
    expect(within(row).getByText('1 activity')).toHaveAttribute(
      'title',
      '1 pending activity task, 0 pending inbox items'
    );
  });

  it('shows engine health with active workers and links to the health page', async () => {
    const projectId = '123e4567-e89b-12d3-a456-426614174999';
    mockEngineRequests();

    renderEngineRunsPage(`/engine/runs?project_id=${projectId}`);

    const health = await screen.findByRole('link', { name: /Engine degraded/ });
    await waitFor(() => {
      expect(health).toHaveTextContent('1 worker · lag 0');
    });
    expect(health).toHaveAttribute('href', `/tools/engine-health?project_id=${projectId}`);
    expect(screen.getByRole('heading', { level: 1, name: 'Engine runs' })).toBeInTheDocument();
    expect(screen.getByText('Preview. Runs refresh every 5s.')).toBeInTheDocument();
  });

  it('renders relative update times with the ISO timestamp as a title', async () => {
    mockEngineRequests();

    renderEngineRunsPage();

    const row = (await screen.findByText('darklaunch-1')).closest('tr') as HTMLElement;
    const time = row.querySelector('time');
    expect(time).toHaveAttribute('dateTime', '2026-03-14T10:00:03.000Z');
    expect(time).toHaveAttribute('title', '2026-03-14T10:00:03.000Z');
    expect(time).toHaveTextContent(formatRelativeTime('2026-03-14T10:00:03.000Z'));
  });

  it('shows the empty-project state and opens the start dialog from it', async () => {
    const user = userEvent.setup();
    mockEngineRequests({ traces: [] });

    renderEngineRunsPage();

    const emptyHeading = await screen.findByRole('heading', {
      name: 'No engine runs in this project',
    });
    const emptyState = emptyHeading.closest('[data-state="empty-project"]');
    expect(emptyState).not.toBeNull();
    const scoped = within(emptyState as HTMLElement);
    expect(scoped.getByText(/Durable workflows are authored in Go/)).toBeInTheDocument();
    expect(scoped.getByText(/No filter is applied\./)).toBeInTheDocument();
    expect(scoped.getByRole('link', { name: /Read the engine guide/ })).toHaveAttribute(
      'href',
      'https://www.continua.in/docs/concepts/engine-foundation'
    );
    expect(scoped.queryByRole('button', { name: 'Clear filter' })).not.toBeInTheDocument();
    await user.click(scoped.getByRole('button', { name: 'Start run' }));

    expect(await screen.findByRole('heading', { name: 'Start run' })).toBeInTheDocument();
    expect(screen.getByLabelText(/^Instance key/)).toBeInTheDocument();
  });

  it.each([
    {
      scenario: 'the project has other runs',
      traces: [ENGINE_TRACE],
      body: 'This project has engine runs, but none are quarantined right now.',
    },
    {
      scenario: 'the project has no runs at all',
      traces: [],
      body: 'This project has no engine runs yet, so none are quarantined.',
    },
  ])('explains a status filter with no matches when $scenario', async ({ traces, body }) => {
    mockEngineRequests({ traces });

    renderEngineRunsPage('/engine/runs?engine_run_status=quarantined');

    const heading = await screen.findByRole('heading', { name: 'No runs match this filter' });
    const state = heading.closest('[data-state="filter-no-matches"]') as HTMLElement;
    expect(state).not.toBeNull();
    expect(await within(state).findByText(body)).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Quarantined 0' })).toHaveAttribute(
      'aria-selected',
      'true'
    );
    expect(
      screen.queryByRole('heading', { name: 'No engine runs in this project' })
    ).not.toBeInTheDocument();
  });

  it('clears the status filter from the no-matches state', async () => {
    const user = userEvent.setup();
    mockEngineRequests();

    renderEngineRunsPage('/engine/runs?engine_run_status=quarantined&project_id=11111111-1111-4111-8111-111111111111');

    await user.click(await screen.findByRole('button', { name: 'Clear filter' }));

    await waitFor(() => {
      expect(screen.getByTestId('probe-search')).not.toHaveTextContent('engine_run_status');
    });
    expect(screen.getByTestId('probe-search')).toHaveTextContent('project_id=11111111-1111-4111-8111-111111111111');
    expect(await screen.findByText('darklaunch-1')).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: /^All/ })).toHaveAttribute('aria-selected', 'true');
  });

  it('shows the failed request with method, path, and status and retries it', async () => {
    const user = userEvent.setup();
    let listCalls = 0;
    mockEngineRequests({
      list: () => {
        listCalls += 1;
        return listCalls === 1
          ? jsonResponse({ code: 'server_error', message: 'database unavailable' }, 503)
          : jsonResponse({ traces: [ENGINE_TRACE], total: 1 });
      },
    });

    renderEngineRunsPage();

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('Could not load engine runs');
    expect(alert).toHaveTextContent('GET /api/traces · 503 · database unavailable');

    await user.click(within(alert).getByRole('button', { name: 'Retry' }));

    expect(await screen.findByText('darklaunch-1')).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });
});

describe('EngineRunsPage selected run', () => {
  it('selects a run when any part of its row is clicked', async () => {
    const user = userEvent.setup();
    mockEngineRequests({ traces: [ENGINE_TRACE, RUNNING_ENGINE_TRACE] });

    renderEngineRunsPage('/engine/runs?engine_run_status=running');

    const row = (await screen.findByText('order-42')).closest('tr') as HTMLElement;
    expect(screen.queryByRole('complementary', { name: 'Selected run' })).not.toBeInTheDocument();

    await user.click(within(row).getByText('1 activity'));

    expect(currentSearch().get('trace')).toBe(RUNNING_ENGINE_TRACE.id);
    expect(currentSearch().get('engine_run_status')).toBe('running');
    const panel = await selectedRunPanel();
    expect(within(panel).getByRole('heading', { name: 'checkout v3' })).toBeInTheDocument();
    expect(within(panel).getByText(RUNNING_ENGINE_TRACE.engine!.run_id)).toBeInTheDocument();
    expect(
      within(row).getByRole('link', { name: 'checkout v3 order-42' })
    ).toHaveAttribute('aria-current', 'true');
  });

  it('selects a run from the keyboard through the run link', async () => {
    const user = userEvent.setup();
    mockEngineRequests();

    renderEngineRunsPage();

    const link = await screen.findByRole('link', { name: 'darklaunch.demo v1 darklaunch-1' });
    expect(link).toHaveAttribute('href', `/engine/runs?trace=${ENGINE_TRACE.id}`);
    link.focus();
    await user.keyboard('{Enter}');

    expect(currentSearch().get('trace')).toBe(ENGINE_TRACE.id);
    expect(await selectedRunPanel()).toBeInTheDocument();
  });

  it('shows the current wait, pending attempt, and history offsets', async () => {
    mockEngineRequests({ traces: [RUNNING_ENGINE_TRACE] });

    renderEngineRunsPage(`/engine/runs?trace=${RUNNING_ENGINE_TRACE.id}`);

    const panel = await selectedRunPanel();
    const wait = await within(panel).findByRole('region', { name: 'Current wait' });
    expect(within(wait).getByRole('heading', { name: 'Waiting on activity' })).toBeInTheDocument();
    expect(within(wait).getByText('charge_card')).toBeInTheDocument();
    expect(
      await within(wait).findByText('Attempt 2 is running on worker-7f2c.')
    ).toBeInTheDocument();
    expect(within(wait).getByText(/^Waiting since/)).toBeInTheDocument();

    const history = within(panel).getByRole('region', { name: 'History' });
    expect(await within(history).findByText('3 events')).toBeInTheDocument();
    const rows = within(history).getAllByRole('listitem');
    expect(rows).toHaveLength(3);
    expect(rows[0]).toHaveTextContent('workflow started');
    expect(rows[0].querySelector('time')).toHaveAttribute('dateTime', '2026-03-14T10:00:00.000Z');
    expect(rows[1]).toHaveTextContent('activity scheduled charge_card');
    expect(rows[1]).toHaveTextContent('+4ms');
    expect(rows[2]).toHaveTextContent('activity retry scheduled');
    expect(rows[2]).toHaveTextContent('+2.00s');

    const historyRequest = requestedUrls().find((url) => url.pathname.endsWith('/history'));
    expect(historyRequest?.pathname).toBe(
      `/v1/engine/runs/${RUNNING_ENGINE_TRACE.engine!.run_id}/history`
    );
  });

  it('offers signal, trace, and cancel actions for a live run', async () => {
    const user = userEvent.setup();
    const projectId = '123e4567-e89b-12d3-a456-426614174999';
    mockEngineRequests({ traces: [RUNNING_ENGINE_TRACE] });

    renderEngineRunsPage(
      `/engine/runs?project_id=${projectId}&engine_run_status=running&trace=${RUNNING_ENGINE_TRACE.id}`
    );

    const panel = await selectedRunPanel();
    expect(await within(panel).findByRole('button', { name: 'Send signal' })).toBeEnabled();

    await user.click(within(panel).getByRole('button', { name: 'Cancel run' }));
    expect(await screen.findByRole('dialog', { name: 'Cancel run' })).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(within(panel).getByRole('button', { name: 'Cancel run' })).toHaveFocus();

    const openTrace = within(panel).getByRole('link', { name: 'Open trace' });
    expect(openTrace).toHaveAttribute(
      'href',
      `/traces/${RUNNING_ENGINE_TRACE.id}?project_id=${projectId}`
    );
    await user.click(openTrace);

    expect(screen.getByTestId('probe-pathname')).toHaveTextContent(
      `/traces/${RUNNING_ENGINE_TRACE.id}`
    );
    expect(screen.getByTestId('probe-return-to')).toHaveTextContent(
      `/engine/runs?project_id=${projectId}&engine_run_status=running&trace=${RUNNING_ENGINE_TRACE.id}`
    );
  });

  it('loads a selected run that is not on the current page and shows its failure', async () => {
    const failedDetail: TraceDetail = {
      ...FAILED_ENGINE_TRACE,
      engine: {
        run_id: FAILED_ENGINE_TRACE.engine!.run_id,
        instance_key: 'refund-7',
        definition_name: 'darklaunch.demo',
        definition_version: 'v1',
        projection_state: 'up_to_date',
        status: 'FAILED',
        created_at: '2026-03-14T09:59:58.000Z',
        updated_at: '2026-03-14T10:00:03.000Z',
        pending_work: { pending_activity_tasks: 0, pending_inbox_items: 0 },
        failure: {
          error_code: 'activity_failed',
          error_message: 'charge_card failed after 5 attempts',
          status: 'failed',
        },
      },
    };
    mockEngineRequests({
      traces: [ENGINE_TRACE],
      details: { [FAILED_ENGINE_TRACE.id]: failedDetail },
    });

    renderEngineRunsPage(`/engine/runs?trace=${FAILED_ENGINE_TRACE.id}`);

    const panel = await selectedRunPanel();
    const failure = await within(panel).findByRole('region', { name: 'Failure' });
    expect(within(failure).getByText('activity_failed')).toBeInTheDocument();
    expect(within(failure).getByText('charge_card failed after 5 attempts')).toBeInTheDocument();
    expect(within(panel).getByText('refund-7')).toBeInTheDocument();
    expect(panel.querySelector('time[datetime="2026-03-14T09:59:58.000Z"]')).not.toBeNull();
    expect(within(panel).queryByRole('button', { name: 'Send signal' })).not.toBeInTheDocument();
    expect(within(panel).queryByRole('button', { name: 'Cancel run' })).not.toBeInTheDocument();
    expect(within(panel).getByRole('link', { name: 'Open trace' })).toBeInTheDocument();
    expect(requestedUrls().some((url) => url.pathname.endsWith('/pending-work'))).toBe(false);
  });

  it('warns in the panel when the run projection is not up to date', async () => {
    const catchingUp: Trace = {
      ...RUNNING_ENGINE_TRACE,
      engine: { ...RUNNING_ENGINE_TRACE.engine!, projection_state: 'catching_up' },
    };
    mockEngineRequests({ traces: [catchingUp, ENGINE_TRACE] });

    renderEngineRunsPage(`/engine/runs?trace=${catchingUp.id}`);

    const panel = await selectedRunPanel();
    expect(await within(panel).findByText('Catching up')).toHaveClass('text-warn');
  });

  it('says when the selected trace cannot be loaded', async () => {
    mockEngineRequests();

    renderEngineRunsPage('/engine/runs?trace=missing-trace');

    const panel = await selectedRunPanel();
    expect(
      await within(panel).findByText('The run could not be loaded. Resource not found')
    ).toBeInTheDocument();
  });

  it('closes the panel and drops only the selection from the URL', async () => {
    const user = userEvent.setup();
    mockEngineRequests();

    renderEngineRunsPage(`/engine/runs?engine_run_status=queued&trace=${ENGINE_TRACE.id}`);

    const panel = await selectedRunPanel();
    await within(panel).findByRole('heading', { name: 'darklaunch.demo v1' });
    await user.click(within(panel).getByRole('button', { name: 'Close panel' }));

    expect(screen.queryByRole('complementary', { name: 'Selected run' })).not.toBeInTheDocument();
    expect(currentSearch().has('trace')).toBe(false);
    expect(currentSearch().get('engine_run_status')).toBe('queued');
  });
});


describe('StartEngineRunDialog', () => {
  it('generates an editable UUID idempotency key', async () => {
    const user = userEvent.setup();
    mockEngineRequests();
    renderEngineRunsPage();

    await openStartDialog(user);
    const requestKey = screen.getByLabelText(/^Idempotency key/) as HTMLInputElement;
    expect(requestKey.value).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
    );

    await user.clear(requestKey);
    await user.type(requestKey, 'custom-request-key');
    expect(requestKey).toHaveValue('custom-request-key');
  });

  it('treats instance preflight 404 as available', async () => {
    const user = userEvent.setup();
    mockEngineRequests({
      instance: () =>
        jsonResponse({ code: 'not_found', message: 'Instance not found' }, 404),
    });
    renderEngineRunsPage();

    await openStartDialog(user);
    await user.type(screen.getByLabelText(/^Instance key/), 'available-key');
    await user.click(screen.getByRole('button', { name: 'Check' }));

    expect(await screen.findByText('Instance key is available.')).toBeInTheDocument();
  });

  it('warns when preflight finds an active instance', async () => {
    const user = userEvent.setup();
    mockEngineRequests({
      instance: () =>
        jsonResponse({
          instance_id: 'instance-id-1',
          instance_key: 'active-key',
          definition_name: 'checkout',
          status: 'active',
          current_run: {
            run_id: '123e4567-e89b-12d3-a456-426614174101',
            instance_key: 'active-key',
            definition_name: 'checkout',
            definition_version: 'v1',
            projection_state: 'up_to_date',
            status: 'RUNNING',
            created_at: '2026-03-14T10:00:00.000Z',
            updated_at: '2026-03-14T10:00:03.000Z',
            pending_work: {
              pending_activity_tasks: 0,
              pending_inbox_items: 0,
            },
          },
        }),
    });
    renderEngineRunsPage();

    await openStartDialog(user);
    await user.type(screen.getByLabelText(/^Instance key/), 'active-key');
    await user.click(screen.getByRole('button', { name: 'Check' }));

    expect(
      await screen.findByText('Active instance exists for checkout (RUNNING).')
    ).toBeInTheDocument();
  });

  it('keeps submit enabled when preflight fails', async () => {
    const user = userEvent.setup();
    mockEngineRequests({
      instance: () => jsonResponse({ code: 'server_error', message: 'Unavailable' }, 500),
    });
    renderEngineRunsPage();

    const dialogHeading = await openStartDialog(user);
    await user.type(screen.getByLabelText(/^Instance key/), 'unknown-key');
    await user.click(screen.getByRole('button', { name: 'Check' }));

    expect(
      await screen.findByText(/^Preflight unavailable\. Submit remains enabled\./)
    ).toBeInTheDocument();
    const form = dialogHeading.closest('form');
    expect(form).not.toBeNull();
    expect(
      within(form as HTMLFormElement).getByRole('button', { name: 'Start run' })
    ).not.toBeDisabled();
  });

  it('scopes version suggestions to the selected definition and resets version on name change', async () => {
    const user = userEvent.setup();
    const traces: Trace[] = [
      {
        ...ENGINE_TRACE,
        id: 'trace-def-a-v1',
        engine: { ...ENGINE_TRACE.engine!, definition_name: 'defA', definition_version: 'v1' },
      },
      {
        ...ENGINE_TRACE,
        id: 'trace-def-a-v2',
        engine: { ...ENGINE_TRACE.engine!, definition_name: 'defA', definition_version: 'v2' },
      },
      {
        ...ENGINE_TRACE,
        id: 'trace-def-b-v9',
        engine: { ...ENGINE_TRACE.engine!, definition_name: 'defB', definition_version: 'v9' },
      },
    ];
    mockEngineRequests({ traces });
    renderEngineRunsPage();

    await openStartDialog(user);
    await user.click(screen.getByRole('button', { name: 'Enter manually' }));
    const definitionName = screen.getByLabelText(/^Definition name/);
    const definitionVersion = screen.getByLabelText(/^Definition version/);
    await user.type(definitionName, 'defA');

    expect(
      Array.from(document.querySelectorAll('#engine-definition-versions option')).map(
        (option) => (option as HTMLOptionElement).value
      )
    ).toEqual(expect.arrayContaining(['v1', 'v2']));
    expect(document.querySelectorAll('#engine-definition-versions option')).toHaveLength(2);

    await user.type(definitionVersion, 'v1');
    await user.clear(definitionName);
    await user.type(definitionName, 'defB');

    expect(definitionVersion).toHaveValue('');
    expect(
      Array.from(document.querySelectorAll('#engine-definition-versions option')).map(
        (option) => (option as HTMLOptionElement).value
      )
    ).toEqual(['v9']);
  });

  it('submits the start request and navigates to the projected trace', async () => {
    const user = userEvent.setup();
    const startedRunId = '123e4567-e89b-12d3-a456-426614174102';
    const startedTrace: Trace = {
      ...ENGINE_TRACE,
      id: 'trace-uuid-new-1',
      engine: {
        ...ENGINE_TRACE.engine!,
        run_id: startedRunId,
        instance_key: 'checkout-42',
      },
    };
    mockEngineRequests({
      traces: [ENGINE_TRACE, startedTrace],
      instance: () =>
        jsonResponse({ code: 'not_found', message: 'Instance not found' }, 404),
      start: () =>
        jsonResponse({
          run_id: startedRunId,
          instance_key: 'checkout-42',
          trace_id: 'trace-new-1',
        }),
    });
    renderEngineRunsPage();

    const dialogHeading = await openStartDialog(user);
    await user.click(screen.getByRole('button', { name: 'Enter manually' }));
    const form = dialogHeading.closest('form');
    expect(form).not.toBeNull();
    const dialog = within(form as HTMLFormElement);
    const requestKey = (dialog.getByLabelText(/^Idempotency key/) as HTMLInputElement).value;
    await user.type(dialog.getByLabelText(/^Instance key/), 'checkout-42');
    await user.type(dialog.getByLabelText(/^Definition name/), 'checkout');
    await user.type(dialog.getByLabelText(/^Definition version/), 'v3');
    await user.click(dialog.getByRole('button', { name: 'Start run' }));

    await waitFor(() => {
      expect(screen.getByTestId('probe-pathname')).toHaveTextContent(
        '/traces/trace-uuid-new-1'
      );
    });
    const postCall = fetchMock.mock.calls.find(([input, init]) => {
      const url = new URL(readRequestUrl(input as RequestInput), 'http://localhost');
      return url.pathname === '/v1/engine/runs' && (init as RequestInit | undefined)?.method === 'POST';
    });
    expect(postCall).toBeDefined();
    const [postInput, postInit] = postCall as [RequestInput, RequestInit];
    expect((postInit.method ?? 'GET').toUpperCase()).toBe('POST');
    expect(new URL(readRequestUrl(postInput), 'http://localhost').pathname).toBe(
      '/v1/engine/runs'
    );
    expect(JSON.parse(postInit.body as string)).toEqual({
      instance_key: 'checkout-42',
      definition_name: 'checkout',
      definition_version: 'v3',
      request_key: requestKey,
    });
    const resolutionCall = fetchMock.mock.calls.find(([input]) => {
      const url = new URL(readRequestUrl(input as RequestInput), 'http://localhost');
      return url.searchParams.get('engine_run_id') === startedRunId;
    });
    expect(resolutionCall).toBeDefined();
    expect(screen.getByTestId('probe-return-to')).toHaveTextContent('/engine/runs');
  });
});

describe('StartEngineRunDialog definition picker', () => {
  it('gives the focus back to its button when the start dialog closes', async () => {
    const user = userEvent.setup();
    mockEngineRequests();
    renderEngineRunsPage();
    await openStartDialog(user);

    expect(screen.getByRole('dialog', { name: 'Start run' })).toBeInTheDocument();
    expect(screen.getByLabelText(/^Instance key/)).toHaveFocus();
    await user.keyboard('{Escape}');

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Start run' })).toHaveFocus();
  });

  it('fetches live definitions when the dialog opens and lists them in the picker', async () => {
    const user = userEvent.setup();
    mockEngineRequests();
    renderEngineRunsPage();

    await openStartDialog(user);

    await waitFor(() => {
      expect(
        fetchMock.mock.calls.some(([input, init]) => {
          const url = new URL(readRequestUrl(input as RequestInput), 'http://localhost');
          return (
            url.pathname === '/v1/engine/definitions' &&
            ((init as RequestInit | undefined)?.method ?? 'GET') === 'GET'
          );
        })
      ).toBe(true);
    });

    const definitionName = await screen.findByRole('combobox', {
      name: /^Definition name/,
    });
    expect(definitionName.tagName).toBe('SELECT');
    const picker = within(definitionName);
    expect(picker.getByRole('option', { name: /^defA(?:\s|$)/ })).toBeEnabled();
    expect(picker.getByRole('option', { name: /^defB(?:\s|$)/ })).toBeEnabled();
    expect(picker.getByRole('option', { name: /legacy.*not live/i })).toBeDisabled();
  });

  it('disables picker submission while definitions are loading', async () => {
    const user = userEvent.setup();
    mockEngineRequests({
      definitions: () => new Promise<Response>(() => undefined),
    });
    renderEngineRunsPage();

    const dialogHeading = await openStartDialog(user);
    const form = dialogHeading.closest('form');
    expect(form).not.toBeNull();
    const dialog = within(form as HTMLFormElement);

    expect(dialog.getByText('Loading registered definitions…')).toBeInTheDocument();
    expect(dialog.getByRole('button', { name: 'Start run' })).toBeDisabled();
  });

  it('scopes the version dropdown to the selected definition and resets it on change', async () => {
    const user = userEvent.setup();
    mockEngineRequests();
    renderEngineRunsPage();

    await openStartDialog(user);
    const definitionName = screen.getByLabelText(/^Definition name/);
    await screen.findByRole('option', { name: /^defA(?:\s|$)/ });
    await user.selectOptions(definitionName, 'defA');

    const definitionVersion = screen.getByLabelText(/^Definition version/);
    const defAVersionOptions = within(definitionVersion).getAllByRole('option');
    expect(
      defAVersionOptions
        .map((option) => (option as HTMLOptionElement).value)
        .filter(Boolean)
    ).toEqual(['v1', 'v2', 'v0']);
    expect(
      defAVersionOptions.find(
        (option) => (option as HTMLOptionElement).value === 'v0'
      )
    ).toBeDisabled();

    await user.selectOptions(definitionVersion, 'v2');
    expect(definitionVersion).toHaveValue('v2');
    await user.selectOptions(definitionName, 'defB');

    expect(definitionVersion).toHaveValue('');
    expect(
      within(definitionVersion)
        .getAllByRole('option')
        .map((option) => (option as HTMLOptionElement).value)
        .filter(Boolean)
    ).toEqual(['v9']);
  });

  it('builds the start payload from the picker selection', async () => {
    const user = userEvent.setup();
    const startedRunId = '123e4567-e89b-12d3-a456-426614174102';
    const startedTrace: Trace = {
      ...ENGINE_TRACE,
      id: 'trace-picker-1',
      engine: {
        ...ENGINE_TRACE.engine!,
        run_id: startedRunId,
        instance_key: 'picker-instance',
      },
    };
    mockEngineRequests({
      traces: [ENGINE_TRACE, startedTrace],
      instance: () =>
        jsonResponse({ code: 'not_found', message: 'Instance not found' }, 404),
      start: () =>
        jsonResponse({
          run_id: startedRunId,
          instance_key: 'picker-instance',
          trace_id: 'trace-picker-1',
        }),
    });
    renderEngineRunsPage();

    const dialogHeading = await openStartDialog(user);
    const form = dialogHeading.closest('form');
    expect(form).not.toBeNull();
    const dialog = within(form as HTMLFormElement);
    await screen.findByRole('option', { name: /^defA(?:\s|$)/ });
    await user.selectOptions(dialog.getByLabelText(/^Definition name/), 'defA');
    await user.selectOptions(dialog.getByLabelText(/^Definition version/), 'v2');
    await user.type(dialog.getByLabelText(/^Instance key/), 'picker-instance');
    await user.click(dialog.getByRole('button', { name: 'Check' }));
    expect(await screen.findByText('Instance key is available.')).toBeInTheDocument();
    const requestKey = (dialog.getByLabelText(/^Idempotency key/) as HTMLInputElement)
      .value;
    await user.click(dialog.getByRole('button', { name: 'Start run' }));

    let postCall: ReturnType<typeof fetchMock>['mock']['calls'][number] | undefined;
    await waitFor(() => {
      postCall = fetchMock.mock.calls.find(([input, init]) => {
        const url = new URL(readRequestUrl(input as RequestInput), 'http://localhost');
        return (
          url.pathname === '/v1/engine/runs' &&
          (init as RequestInit | undefined)?.method === 'POST'
        );
      });
      expect(postCall).toBeDefined();
    });
    expect(JSON.parse((postCall?.[1] as RequestInit).body as string)).toEqual({
      instance_key: 'picker-instance',
      definition_name: 'defA',
      definition_version: 'v2',
      request_key: requestKey,
    });
    await waitFor(() => {
      expect(screen.getByTestId('probe-pathname')).toHaveTextContent(
        '/traces/trace-picker-1'
      );
    });
    expect(screen.getByTestId('probe-return-to')).toHaveTextContent('/engine/runs');
  });

  it('cannot start a non-live definition through the picker', async () => {
    const user = userEvent.setup();
    mockEngineRequests();
    renderEngineRunsPage();

    const dialogHeading = await openStartDialog(user);
    const form = dialogHeading.closest('form');
    expect(form).not.toBeNull();
    const dialog = within(form as HTMLFormElement);
    expect(
      await dialog.findByRole('option', { name: /legacy.*not live/i })
    ).toBeDisabled();
    await user.type(dialog.getByLabelText(/^Instance key/), 'blocked-instance');
    await user.click(dialog.getByRole('button', { name: 'Start run' }));

    expect(
      await dialog.findByText(/(?:select|choose) a live definition/i)
    ).toBeInTheDocument();
    expect(
      fetchMock.mock.calls.some(([input, init]) => {
        const url = new URL(readRequestUrl(input as RequestInput), 'http://localhost');
        return url.pathname === '/v1/engine/runs' && init?.method === 'POST';
      })
    ).toBe(false);
  });

  it('shows liveness and last-published metadata for stale definitions', async () => {
    const user = userEvent.setup();
    mockEngineRequests();
    renderEngineRunsPage();

    await openStartDialog(user);

    expect(await screen.findByText(/legacy.*not live/i)).toBeInTheDocument();
    expect(await screen.findAllByText(/last published/i)).not.toHaveLength(0);
  });

  it('manual entry fallback still allows free-text definitions', async () => {
    const user = userEvent.setup();
    const startedRunId = '123e4567-e89b-12d3-a456-426614174103';
    const startedTrace: Trace = {
      ...ENGINE_TRACE,
      id: 'trace-manual-1',
      engine: {
        ...ENGINE_TRACE.engine!,
        run_id: startedRunId,
        instance_key: 'manual-instance',
      },
    };
    mockEngineRequests({
      traces: [ENGINE_TRACE, startedTrace],
      instance: () =>
        jsonResponse({ code: 'not_found', message: 'Instance not found' }, 404),
      start: () =>
        jsonResponse({
          run_id: startedRunId,
          instance_key: 'manual-instance',
          trace_id: 'trace-manual-1',
        }),
    });
    renderEngineRunsPage();

    const dialogHeading = await openStartDialog(user);
    await user.click(screen.getByRole('button', { name: 'Enter manually' }));
    const form = dialogHeading.closest('form');
    expect(form).not.toBeNull();
    const dialog = within(form as HTMLFormElement);
    const definitionName = dialog.getByLabelText(/^Definition name/);
    const definitionVersion = dialog.getByLabelText(/^Definition version/);
    expect(definitionName.tagName).toBe('INPUT');
    expect(definitionVersion.tagName).toBe('INPUT');
    await user.type(dialog.getByLabelText(/^Instance key/), 'manual-instance');
    await user.type(definitionName, 'custom-def');
    await user.type(definitionVersion, 'v42');
    const requestKey = (dialog.getByLabelText(/^Idempotency key/) as HTMLInputElement)
      .value;
    await user.click(dialog.getByRole('button', { name: 'Start run' }));

    let postCall: ReturnType<typeof fetchMock>['mock']['calls'][number] | undefined;
    await waitFor(() => {
      postCall = fetchMock.mock.calls.find(([input, init]) => {
        const url = new URL(readRequestUrl(input as RequestInput), 'http://localhost');
        return (
          url.pathname === '/v1/engine/runs' &&
          (init as RequestInit | undefined)?.method === 'POST'
        );
      });
      expect(postCall).toBeDefined();
    });
    expect(JSON.parse((postCall?.[1] as RequestInit).body as string)).toEqual({
      instance_key: 'manual-instance',
      definition_name: 'custom-def',
      definition_version: 'v42',
      request_key: requestKey,
    });
    await waitFor(() => {
      expect(screen.getByTestId('probe-pathname')).toHaveTextContent(
        '/traces/trace-manual-1'
      );
    });
  });

  it.each([
    {
      scenario: 'the definitions endpoint fails',
      definitions: () =>
        jsonResponse({ code: 'server_error', message: 'boom' }, 500),
    },
    {
      scenario: 'the definitions catalog is empty',
      definitions: () => jsonResponse({ definitions: [] }),
    },
  ])('falls back to manual entry when $scenario', async ({ definitions }) => {
    const user = userEvent.setup();
    mockEngineRequests({ definitions });
    renderEngineRunsPage();

    await openStartDialog(user);

    expect(
      await screen.findByText(
        /definitions.*(?:unavailable|failed)|(?:could not|unable to) load.*definitions/i
      )
    ).toBeInTheDocument();
    const definitionName = screen.getByLabelText(/^Definition name/);
    const definitionVersion = screen.getByLabelText(/^Definition version/);
    expect(definitionName.tagName).toBe('INPUT');
    expect(definitionVersion.tagName).toBe('INPUT');
    await user.type(definitionName, 'fallback-def');
    await user.type(definitionVersion, 'v7');
    expect(definitionName).toHaveValue('fallback-def');
    expect(definitionVersion).toHaveValue('v7');
  });
});
