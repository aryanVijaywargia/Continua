import { act } from 'react';
import {
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { downloadJsonFile } from '../utils/downloadJson';
import { localDateToISOEnd, localDateToISOStart } from '../utils/tracesSearchParams';
import { TRACE_SAMPLE_LIMIT } from './traces/traceStats';
import {
  SESSION_EXTERNAL_ID,
  SESSION_ID,
  TRACE_ONE,
  TRACE_THREE,
  TRACE_TWO,
  TRACE_ZETA,
  buildFetchHandler,
  createDeferredResponse,
  getRequests,
  jsonResponse,
  readRequestUrl,
  renderTraceRoutes,
  resetTestEntityCounter,
} from './testUtils';

vi.mock('../utils/downloadJson', () => ({
  downloadJsonFile: vi.fn(),
}));

let fetchMock: ReturnType<typeof vi.fn>;

const SUMMARY_LIMITS = new Set(['1', String(TRACE_SAMPLE_LIMIT)]);

/** Requests for the table page; the KPI sample and view counts are left out. */
function getTraceListRequests(): URL[] {
  return getRequests(fetchMock, '/api/traces').filter(
    (url) => !SUMMARY_LIMITS.has(url.searchParams.get('limit') ?? '')
  );
}

function getSummaryRequests(): URL[] {
  return getRequests(fetchMock, '/api/traces').filter((url) =>
    SUMMARY_LIMITS.has(url.searchParams.get('limit') ?? '')
  );
}

function countTraceDetailRequests(): number {
  return fetchMock.mock.calls.filter(([input]) => {
    const url = new URL(readRequestUrl(input), 'http://localhost');
    return /^\/api\/traces\/[^/]+$/.test(url.pathname);
  }).length;
}

function getTraceRow(name: string): HTMLElement {
  const row = screen.getByRole('link', { name }).closest('tr');
  if (!row) {
    throw new Error(`Expected a table row for ${name}`);
  }
  return row;
}

async function waitForListFetch(search: string) {
  await waitFor(() => {
    const requests = getTraceListRequests();
    expect(requests.at(-1)?.search).toBe(search);
  });
}

async function waitForDebounce() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 350));
  });
}

beforeEach(() => {
  resetTestEntityCounter();
  fetchMock = vi.fn();
  vi.mocked(downloadJsonFile).mockReset();
  vi.stubGlobal('fetch', fetchMock);
  localStorage.clear();
});

afterEach(() => {
  localStorage.clear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  Object.defineProperty(window.navigator, 'clipboard', {
    configurable: true,
    value: undefined,
  });
});

describe('TracesPage', () => {
  it('traces query cache is scoped per project', async () => {
    const projectA = '11111111-1111-4111-8111-111111111111';
    const projectB = '22222222-2222-4222-8222-222222222222';
    const traceA = {
      ...TRACE_ONE,
      id: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa',
      name: 'Project A trace',
    };
    const traceB = {
      ...TRACE_TWO,
      id: 'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb',
      name: 'Project B trace',
    };
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: (url) => {
          const trace = url.searchParams.get('project_id') === projectB ? traceB : traceA;
          return jsonResponse({ traces: [trace], total: 1 });
        },
      })
    );

    const { router } = renderTraceRoutes([
      `/traces?project_id=${projectA}&q=checkout`,
    ]);
    expect(await screen.findByText('Project A trace')).toBeInTheDocument();

    await act(async () => {
      await router.navigate(`/traces?project_id=${projectB}&q=checkout`);
    });

    expect(await screen.findByText('Project B trace')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByText('Project A trace')).not.toBeInTheDocument();
    });
  });

  it('builds deterministic trace query cache keys from project and filters', async () => {
    const projectA = '33333333-3333-4333-8333-333333333333';
    const projectB = '44444444-4444-4444-8444-444444444444';
    fetchMock.mockImplementation(buildFetchHandler());

    const firstProjectAView = renderTraceRoutes([
      `/traces?project_id=${projectA}&q=checkout`,
    ]);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    const keyForProjectA = firstProjectAView.queryClient.getQueryCache().findAll({
      queryKey: ['traces'],
    })[0]?.queryKey;
    expect(keyForProjectA).toBeDefined();
    firstProjectAView.unmount();

    const secondProjectAView = renderTraceRoutes([
      `/traces?project_id=${projectA}&q=checkout`,
    ]);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    const equalKeyForProjectA = secondProjectAView.queryClient.getQueryCache().findAll({
      queryKey: ['traces'],
    })[0]?.queryKey;
    secondProjectAView.unmount();

    const projectBView = renderTraceRoutes([
      `/traces?project_id=${projectB}&q=checkout`,
    ]);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    const keyForProjectB = projectBView.queryClient.getQueryCache().findAll({
      queryKey: ['traces'],
    })[0]?.queryKey;

    expect(equalKeyForProjectA).toEqual(keyForProjectA);
    expect(keyForProjectB).not.toEqual(keyForProjectA);
  });

  it('loads the default trace list from /traces', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/traces']);

    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    expect(screen.getByLabelText('Search')).toHaveAccessibleDescription(
      'Search checks trace names and IDs, user IDs, session IDs, and step names. Press / to focus it.'
    );
    await waitForListFetch('?limit=20');
    await waitFor(() => {
      expect(countTraceDetailRequests()).toBe(0);
    });
    expect(screen.queryByRole('button', { name: /Clear \(/ })).not.toBeInTheDocument();
  });

  it('shows an engine badge for engine-backed traces', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () =>
          jsonResponse({
            traces: [
              {
                ...TRACE_ONE,
                engine: {
                  run_id: '123e4567-e89b-12d3-a456-426614174100',
                  definition_name: 'checkout_flow',
                  definition_version: 'v1',
                  projection_state: 'up_to_date',
                },
              },
            ],
            total: 1,
          }),
      })
    );

    renderTraceRoutes(['/traces']);

    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    expect(within(getTraceRow('Checkout Trace')).getByText('checkout_flow')).toBeInTheDocument();
  });

  it('exports the current trace page as JSON', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/traces?q=checkout&limit=50']);

    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Export' }));

    expect(downloadJsonFile).toHaveBeenCalledWith(
      'continua-traces.json',
      expect.objectContaining({
        source: '/traces?limit=50&q=checkout',
        total: 2,
        count: 2,
        filters: expect.objectContaining({
          q: 'checkout',
          limit: 50,
        }),
        traces: expect.arrayContaining([
          expect.objectContaining({ id: TRACE_ONE.id }),
        ]),
      })
    );
  });

  it('keeps non-engine trace rows visually unchanged', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/traces']);

    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    expect(
      within(getTraceRow('Checkout Trace')).queryByText('checkout_flow')
    ).not.toBeInTheDocument();
  });

  it('pre-populates controls from a deep link and issues the filtered request', async () => {
    const start = localDateToISOStart('2026-03-10');
    const end = localDateToISOEnd('2026-03-12');
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes([
      `/traces?session_id=${SESSION_ID}&q=checkout&status=failed&start_time_from=${encodeURIComponent(
        start
      )}&start_time_to=${encodeURIComponent(end)}&user_id=user-123&has_errors=true&min_duration_ms=1200`,
    ]);

    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    await waitForListFetch(
      `?limit=20&session_id=${SESSION_ID}&q=checkout&status=failed&start_time_from=${encodeURIComponent(
        start
      )}&start_time_to=${encodeURIComponent(
        end
      )}&user_id=user-123&has_errors=true&min_duration_ms=1200`
    );

    expect(screen.getByLabelText('Search')).toHaveValue('checkout');
    expect(screen.getByLabelText('Status')).toHaveValue('failed');
    expect(screen.getByRole('button', { name: /Advanced/ })).toHaveAttribute(
      'aria-expanded',
      'true'
    );
    expect(screen.getByLabelText('Start Date')).toHaveValue('2026-03-10');
    expect(screen.getByLabelText('End Date')).toHaveValue('2026-03-12');
    expect(screen.getByLabelText('User ID')).toHaveValue('user-123');
    expect(screen.getByLabelText('Min Duration (ms)')).toHaveValue(1200);
    expect(screen.getByLabelText('Only show traces with errors')).toBeChecked();
  });

  it('keeps engine filters behind the Advanced control and rehydrates them from the URL', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const firstView = renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    const advancedToggle = screen.getByRole('button', { name: /Advanced/ });
    expect(advancedToggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByLabelText('Engine Instance Key')).not.toBeInTheDocument();
    await user.click(advancedToggle);
    expect(advancedToggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('No engine definitions')).toBeInTheDocument();
    expect(screen.getByLabelText('Engine Instance Key')).toHaveValue('');
    firstView.unmount();

    renderTraceRoutes([
      '/traces?engine_definition_name=checkout&engine_run_status=waiting&engine_projection_state=summary_only',
    ]);

    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    await waitForListFetch(
      '?limit=20&engine_definition_name=checkout&engine_run_status=waiting&engine_projection_state=summary_only'
    );

    expect(screen.getByLabelText('Engine Definition')).toHaveValue('checkout');
    expect(screen.getByLabelText('Engine Status')).toHaveValue('waiting');
    expect(screen.getByLabelText('Projection State')).toHaveValue(
      'summary_only'
    );
    expect(
      screen.getByText(
        'Advanced operator filter for inspecting projection health across engine traces.'
      )
    ).toBeInTheDocument();
  });

  it('commits text filters after debounce and immediately on Enter', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    fetchMock.mockClear();
    const searchInput = screen.getByLabelText('Search');

    await user.type(searchInput, ' latency');
    expect(getTraceListRequests()).toHaveLength(0);

    await waitForDebounce();
    await waitForListFetch('?limit=20&q=latency');

    fetchMock.mockClear();
    await user.clear(searchInput);
    await user.type(searchInput, 'errors');
    await user.keyboard('{Enter}');
    await waitForListFetch('?limit=20&q=errors');
  });

  it('pushes one history entry for a new search and replaces it while typing continues', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/dashboard', '/traces'], {
      initialIndex: 1,
    });
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    const searchInput = screen.getByLabelText('Search');
    await user.type(searchInput, 'late');
    await waitForDebounce();
    await waitForListFetch('?limit=20&q=late');
    await user.type(searchInput, 'ncy');
    await waitForDebounce();
    await waitForListFetch('?limit=20&q=latency');

    await act(async () => {
      await router.navigate(-1);
    });

    expect(router.state.location.pathname).toBe('/traces');
    expect(router.state.location.search).toBe('');
    await waitFor(() => {
      expect(screen.getByLabelText('Search')).toHaveValue('');
    });
  });

  it('commits engine filters with lowercase query values and removable chips', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: /Advanced/ }));
    fetchMock.mockClear();
    const instanceKeyInput = screen.getByLabelText('Engine Instance Key');
    await user.type(instanceKeyInput, 'order-123');
    await waitForDebounce();
    await waitForListFetch('?limit=20&engine_instance_key=order-123');

    await user.selectOptions(screen.getByLabelText('Engine Status'), 'suspended');
    await waitForListFetch(
      '?limit=20&engine_instance_key=order-123&engine_run_status=suspended'
    );

    await user.selectOptions(
      screen.getByLabelText('Projection State'),
      'summary_only'
    );
    await waitForListFetch(
      '?limit=20&engine_instance_key=order-123&engine_run_status=suspended&engine_projection_state=summary_only'
    );

    expect(screen.getByText('Engine status')).toBeInTheDocument();
    expect(screen.getAllByText('Suspended').length).toBeGreaterThan(0);
    expect(
      screen.getByRole('button', { name: 'Clear Engine status filter' })
    ).toBeInTheDocument();

    await user.click(
      screen.getByRole('button', { name: 'Clear Engine status filter' })
    );
    await waitForListFetch(
      '?limit=20&engine_instance_key=order-123&engine_projection_state=summary_only'
    );
  });

  it('commits text filters after debounce even if focus moves away', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: /Advanced/ }));
    fetchMock.mockClear();
    const userIdInput = screen.getByLabelText('User ID');

    await user.type(userIdInput, 'owner-42');
    fireEvent.blur(userIdInput);
    await waitForDebounce();

    await waitForListFetch('?limit=20&user_id=owner-42');
    expect(router.state.location.search).toBe('?user_id=owner-42');
  });

  it('commits min duration after debounce and on Enter', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: /Advanced/ }));
    fetchMock.mockClear();
    const minDurationInput = screen.getByLabelText('Min Duration (ms)');

    await user.type(minDurationInput, '1500');
    await waitForDebounce();
    await waitForListFetch('?limit=20&min_duration_ms=1500');

    fetchMock.mockClear();
    await user.clear(minDurationInput);
    await user.type(minDurationInput, '2400');
    await user.keyboard('{Enter}');
    await waitForListFetch('?limit=20&min_duration_ms=2400');
  });

  it('commits min duration after debounce even if focus moves away', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: /Advanced/ }));
    fetchMock.mockClear();
    const minDurationInput = screen.getByLabelText('Min Duration (ms)');

    await user.type(minDurationInput, '1500');
    fireEvent.blur(minDurationInput);
    await waitForDebounce();

    await waitForListFetch('?limit=20&min_duration_ms=1500');
    expect(router.state.location.search).toBe('?min_duration_ms=1500');
  });

  it('composes filters and resets pagination when a filter changes', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: (url) =>
          jsonResponse({
            traces: url.searchParams.get('offset') === '20' ? [TRACE_TWO] : [TRACE_ONE],
            total: 42,
          }),
      })
    );

    const { router } = renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Next page' }));
    await waitForListFetch('?limit=20&offset=20');

    await user.click(screen.getByRole('tab', { name: /^Running/ }));
    await waitForListFetch('?limit=20&status=running');
    await waitFor(() => {
      expect(router.state.location.search).toBe('?status=running');
    });
  });

  it('repairs stale offsets with replace and refetches the last valid page', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: (url) => {
          const offset = url.searchParams.get('offset');

          if (offset === '40') {
            return jsonResponse({ traces: [], total: 21 });
          }
          if (offset === '20') {
            return jsonResponse({ traces: [TRACE_TWO], total: 21 });
          }

          return jsonResponse({ traces: [TRACE_ONE], total: 21 });
        },
      })
    );

    const { router } = renderTraceRoutes(['/traces?offset=40']);
    expect(await screen.findByText('Latency Trace')).toBeInTheDocument();

    await waitFor(() => {
      expect(getTraceListRequests().map((request) => request.search)).toEqual([
        '?limit=20&offset=40',
        '?limit=20&offset=20',
      ]);
    });
    expect(router.state.location.search).toBe('?offset=20');
  });

  it('validates inverted date ranges, suppresses the fetch, and clears stale counts', async () => {
    const end = localDateToISOEnd('2026-03-14');
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes([`/traces?start_time_to=${encodeURIComponent(end)}`]);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    await waitForListFetch(`?limit=20&start_time_to=${encodeURIComponent(end)}`);
    expect(await screen.findByRole('tab', { name: 'All traces 2' })).toBeInTheDocument();
    const summary = screen.getByRole('region', { name: 'Trace summary' });
    expect(within(summary).getAllByText('2').length).toBeGreaterThan(0);

    fetchMock.mockClear();
    fireEvent.change(screen.getByLabelText('Start Date'), {
      target: { value: '2026-03-15' },
    });

    expect(
      await screen.findByText('Start date must be on or before the end date.')
    ).toBeInTheDocument();
    expect(screen.getByText('Fix the date range to load traces.')).toBeInTheDocument();
    expect(getRequests(fetchMock, '/api/traces')).toHaveLength(0);
    expect(screen.getByRole('tab', { name: 'All traces' })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Failures' })).toBeInTheDocument();
    expect(within(summary).queryByText('2')).not.toBeInTheDocument();
    expect(within(summary).queryByRole('img')).not.toBeInTheDocument();
    expect(screen.queryByText('Refreshing…')).not.toBeInTheDocument();
  });

  it('honors session_id filters, clears chips individually, and clears all filters', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes([
      `/traces?offset=20&session_id=${SESSION_ID}&q=checkout&has_errors=true`,
    ]);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    await waitForListFetch(
      `?limit=20&offset=20&session_id=${SESSION_ID}&q=checkout&has_errors=true`
    );

    expect(screen.getAllByText(SESSION_ID).length).toBeGreaterThan(0);

    await user.click(screen.getByRole('button', { name: 'Clear search' }));
    await waitForListFetch(`?limit=20&session_id=${SESSION_ID}&has_errors=true`);

    await user.click(screen.getByRole('button', { name: 'Clear Session filter' }));
    await waitForListFetch('?limit=20&has_errors=true');

    await user.click(screen.getByRole('button', { name: 'Clear (1)' }));
    await waitForListFetch('?limit=20');
    await waitFor(() => {
      expect(router.state.location.search).toBe('');
    });
  });

  it('shows an error banner and retries without disabling the controls', async () => {
    const user = userEvent.setup();
    let shouldFail = true;

    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () =>
          shouldFail
            ? jsonResponse({ code: 'error', message: 'backend exploded' }, 500)
            : jsonResponse({ traces: [TRACE_ONE], total: 1 }),
      })
    );

    renderTraceRoutes(['/traces']);

    expect(await screen.findByText('Could not load traces')).toBeInTheDocument();
    expect(screen.getByLabelText('Search')).toBeEnabled();

    shouldFail = false;
    await user.click(screen.getByRole('button', { name: 'Retry' }));

    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    await waitFor(() => {
      expect(getTraceListRequests()).toHaveLength(2);
    });
  });

  it('keeps previous rows visible and shows updating while a refetch is pending', async () => {
    const user = userEvent.setup();
    const deferred = createDeferredResponse();

    fetchMock.mockImplementation(
      buildFetchHandler({
        list: (url) =>
          url.searchParams.get('status') === 'running' && url.searchParams.get('limit') === '20'
            ? deferred.promise
            : jsonResponse({ traces: [TRACE_ONE], total: 1 }),
      })
    );

    renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await user.click(screen.getByRole('tab', { name: /^Running/ }));

    expect(screen.getByText('Checkout Trace')).toBeInTheDocument();
    expect(screen.getByText('Refreshing…')).toBeInTheDocument();

    deferred.resolve(jsonResponse({ traces: [TRACE_TWO], total: 1 }));

    expect(await screen.findByText('Latency Trace')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByText('Updating...')).not.toBeInTheDocument();
    });
  });

  it('renders distinct empty states for onboarding and filtered no-match results', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () => jsonResponse({ traces: [], total: 0 }),
      })
    );

    const firstView = renderTraceRoutes(['/traces']);
    expect(await screen.findByText('No traces yet')).toBeInTheDocument();
    firstView.unmount();

    renderTraceRoutes(['/traces?q=missing']);
    expect(await screen.findByText('No matching traces')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Clear (1)' })).toBeInTheDocument();
  });

  it('preserves API response ordering when rendering rows', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () =>
          jsonResponse({
            traces: [TRACE_ZETA, TRACE_THREE],
            total: 2,
          }),
      })
    );

    renderTraceRoutes(['/traces?q=trace']);
    expect(await screen.findByText('Zeta Trace')).toBeInTheDocument();

    const links = screen.getAllByRole('link', {
      name: /(Zeta|Alpha) Trace/,
    });
    expect(links.map((link) => link.textContent)).toEqual([
      'Zeta Trace',
      'Alpha Trace',
    ]);
  });

  it('uses the filtered return URL in detail and falls back to /traces otherwise', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    const withState = renderTraceRoutes([
      {
        pathname: `/traces/${TRACE_ONE.id}`,
        state: { returnTo: '/traces?q=checkout&status=failed' },
      },
    ]);

    expect(
      await screen.findByRole('button', { name: /Trace Context/i })
    ).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '← Traces' })).toHaveAttribute(
      'href',
      '/traces?q=checkout&status=failed'
    );
    withState.unmount();

    const unrelatedState = renderTraceRoutes([
      {
        pathname: `/traces/${TRACE_ONE.id}`,
        state: { returnTo: '/sessions' },
      },
    ]);
    expect(
      await screen.findByRole('button', { name: /Trace Context/i })
    ).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '← Traces' })).toHaveAttribute(
      'href',
      '/traces'
    );
    unrelatedState.unmount();

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);
    expect(
      await screen.findByRole('button', { name: /Trace Context/i })
    ).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '← Traces' })).toHaveAttribute(
      'href',
      '/traces'
    );
  });

  it('keeps every filter control and chip dismiss button reachable', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes([
      `/traces?q=checkout&has_errors=true&session_id=${SESSION_ID}`,
    ]);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    for (const control of [
      screen.getByLabelText('Search'),
      screen.getByRole('button', { name: 'Clear search' }),
      screen.getByRole('button', { name: 'Live', pressed: true }),
      screen.getByLabelText('Time range'),
      screen.getByRole('button', { name: 'Columns' }),
      screen.getByLabelText('Status'),
      screen.getByLabelText('User ID'),
      screen.getByLabelText('Min Duration (ms)'),
      screen.getByLabelText('Only show traces with errors'),
      screen.getByLabelText('Engine Instance Key'),
      screen.getByRole('button', { name: 'Clear Errors filter' }),
      screen.getByRole('button', { name: 'Clear Session filter' }),
      screen.getByRole('button', { name: 'Clear (3)' }),
    ]) {
      expect(control).toBeEnabled();
    }
    expect(
      screen.queryByRole('button', { name: 'Clear Search filter' })
    ).not.toBeInTheDocument();
  });

  it('rehydrates draft text inputs on back and forward navigation', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/traces?q=alpha']);
    const searchInput = (await screen.findByLabelText('Search')) as HTMLInputElement;
    expect(searchInput.value).toBe('alpha');

    await act(async () => {
      await router.navigate('/traces?q=beta');
    });
    await waitFor(() => {
      expect(searchInput.value).toBe('beta');
    });

    await act(async () => {
      await router.navigate(-1);
    });
    await waitFor(() => {
      expect(searchInput.value).toBe('alpha');
    });

    await act(async () => {
      await router.navigate(1);
    });
    await waitFor(() => {
      expect(searchInput.value).toBe('beta');
    });
  });

  it('normalizes malformed session_id params away before fetching', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/traces?session_id=not-a-uuid']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await waitForListFetch('?limit=20');
    await waitFor(() => {
      expect(router.state.location.search).toBe('');
    });
    expect(
      screen.queryByRole('button', { name: 'Clear Session filter' })
    ).not.toBeInTheDocument();
  });

  it('normalizes whitespace-only q params away without rendering a ghost chip', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/traces?q=%20%20%20']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await waitForListFetch('?limit=20');
    await waitFor(() => {
      expect(router.state.location.search).toBe('');
    });
    expect(screen.getByLabelText('Search')).toHaveValue('');
    expect(
      screen.queryByRole('button', { name: 'Clear Search filter' })
    ).not.toBeInTheDocument();
  });

  it('toggles started sorting and resets offset when the page size changes', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: (url) =>
          jsonResponse({
            traces: url.searchParams.get('offset') === '20' ? [TRACE_TWO] : [TRACE_ONE],
            total: 60,
          }),
      })
    );

    const { router } = renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Started' }));
    await waitForListFetch('?limit=20&sort_by=started_at&sort_dir=asc');

    await user.click(screen.getByRole('button', { name: 'Next page' }));
    await waitForListFetch('?limit=20&offset=20&sort_by=started_at&sort_dir=asc');

    await user.selectOptions(screen.getByRole('combobox', { name: 'Rows per page' }), '50');
    await waitForListFetch('?limit=50&sort_by=started_at&sort_dir=asc');
    await waitFor(() => {
      expect(router.state.location.search).toBe('?limit=50&sort_by=started_at&sort_dir=asc');
    });
  });

  it('disables the started sort header while search is active', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/traces?q=checkout']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    expect(screen.queryByRole('button', { name: 'Started' })).not.toBeInTheDocument();
    expect(screen.getAllByText('Started').length).toBeGreaterThan(0);
  });

  it('shows view counts and summary KPIs for the filters without the view', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: (url) => {
          const status = url.searchParams.get('status');
          if (status === 'failed') {
            return jsonResponse({ traces: [TRACE_ONE], total: 1 });
          }
          if (status === 'running') {
            return jsonResponse({ traces: [TRACE_TWO], total: 1 });
          }
          return jsonResponse({ traces: [TRACE_ONE, TRACE_TWO, TRACE_THREE], total: 3 });
        },
      })
    );

    renderTraceRoutes(['/traces?q=trace']);

    expect(
      await screen.findByRole('tab', { name: 'All traces 3', selected: true })
    ).toBeInTheDocument();
    expect(await screen.findByRole('tab', { name: 'Failures 1' })).toBeInTheDocument();
    expect(await screen.findByRole('tab', { name: 'Running 1' })).toBeInTheDocument();
    expect(getSummaryRequests().map((request) => request.search).sort()).toEqual([
      '?limit=1&q=trace&status=failed',
      '?limit=1&q=trace&status=running',
      `?limit=${TRACE_SAMPLE_LIMIT}&q=trace`,
    ]);

    const summary = screen.getByRole('region', { name: 'Trace summary' });
    expect(within(summary).getByText('33.3%')).toBeInTheDocument();
    // p95 of the recorded 2s and 3s durations; the running trace has none yet.
    expect(within(summary).getByText('3.00s')).toBeInTheDocument();
    expect(within(summary).getByText('$0.16')).toBeInTheDocument();
    expect(within(summary).getByRole('img', { name: /^Traces over time/ })).toHaveAccessibleName(
      expect.stringContaining('3 traces, 1 failed')
    );
    expect(within(summary).queryByText(/p95, cost, and the chart use/)).not.toBeInTheDocument();

    const runningRow = getTraceRow('Latency Trace');
    expect(within(runningRow).getByTitle('Running; elapsed time so far.')).toBeInTheDocument();
  });

  it('counts the selected view from the table, which refreshes more often', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: (url) =>
          jsonResponse({
            traces: [TRACE_ONE, TRACE_TWO],
            // The table page has seen one more trace than the slower summary queries.
            total: url.searchParams.get('limit') === '20' ? 5 : 4,
          }),
      })
    );

    renderTraceRoutes(['/traces?status=failed']);

    expect(
      await screen.findByRole('tab', { name: 'Failures 5', selected: true })
    ).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'All traces 4' })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Running 4' })).toBeInTheDocument();
  });

  it('says when the KPIs come from one page of a larger result', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () => jsonResponse({ traces: [TRACE_ONE, TRACE_THREE], total: 1500 }),
      })
    );

    renderTraceRoutes(['/traces']);

    expect(
      await screen.findByText('p95, cost, and the chart use the newest 2 of 1,500 traces.')
    ).toBeInTheDocument();
  });

  it('starts a partial sample chart at its oldest trace, not at the filter start', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () => jsonResponse({ traces: [TRACE_ONE, TRACE_THREE], total: 1500 }),
      })
    );
    const from = localDateToISOStart('2026-03-01');
    const to = localDateToISOEnd('2026-03-14');

    renderTraceRoutes([
      `/traces?start_time_from=${encodeURIComponent(from)}&start_time_to=${encodeURIComponent(to)}`,
    ]);

    // The two sampled traces span hours, so the axis reads clock times, not March 1 onward.
    expect(
      await screen.findByRole('img', { name: /^Traces over time, \w{3} \d{2}:\d{2} to / })
    ).toBeInTheDocument();
  });

  it.each([
    ['an empty', ''],
    ['a white-space-only', '   '],
  ])('gives a trace with %s name a visible, named link to its detail', async (_kind, name) => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () => jsonResponse({ traces: [{ ...TRACE_ONE, name }], total: 1 }),
      })
    );

    renderTraceRoutes(['/traces']);

    const link = await screen.findByRole('link', { name: 'Unnamed trace checkout' });
    expect(link).toHaveTextContent(/^Unnamed trace$/);
    expect(within(link).getByText('Unnamed trace')).toHaveClass('text-fg-3');
    expect(link).toHaveAttribute('href', `/traces/${TRACE_ONE.id}`);
  });

  it('shows no duration instead of running for terminal traces without an end time', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () =>
          jsonResponse({
            traces: [
              { ...TRACE_ONE, status: 'COMPLETED', ended_at: undefined },
              { ...TRACE_TWO, status: 'FAILED', ended_at: undefined },
            ],
            total: 2,
          }),
      })
    );

    renderTraceRoutes(['/traces']);

    for (const name of [TRACE_ONE.name, TRACE_TWO.name]) {
      const row = (await screen.findByRole('link', { name })).closest('tr') as HTMLElement;
      expect(within(row).queryByText('running')).not.toBeInTheDocument();
      expect(within(row).getByText('No end time')).toHaveAttribute(
        'title',
        'No end time recorded, so the duration is unavailable.'
      );
    }
  });

  it('renders the trace ID under the name and links the session', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    const row = getTraceRow('Checkout Trace');
    expect(within(row).getByText('checkout')).toHaveAttribute('title', TRACE_ONE.id);
    expect(within(row).getByRole('link', { name: SESSION_EXTERNAL_ID })).toHaveAttribute(
      'href',
      `/sessions/${SESSION_ID}`
    );
    expect(within(row).getByText('2 failed')).toBeInTheDocument();
  });

  it('links a session with a white-space-only external ID as "Unnamed session" (#674)', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () =>
          jsonResponse({ traces: [{ ...TRACE_ONE, session_external_id: '   ' }], total: 1 }),
      })
    );

    renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    const link = within(getTraceRow('Checkout Trace')).getByRole('link', { name: 'Unnamed session' });
    expect(link).toHaveAttribute('href', `/sessions/${SESSION_ID}`);
    expect(link).toHaveAttribute('title', SESSION_ID);
    expect(within(link).getByText('Unnamed session')).toHaveClass('text-fg-3');
  });

  it('shows the random end of UUIDv7 trace and session IDs, so rows from one minute differ', async () => {
    // UUIDv7 IDs from the same minute share their first 8 characters.
    const firstTraceId = '01a276da-fbbc-795a-9071-2bf46a533100';
    const secondTraceId = '01a276da-fbd8-760a-a3ce-1a1637c94708';
    const firstSessionId = '01a276da-fb90-7c11-8e2f-5d0c1e2f3a4b';
    const secondSessionId = '01a276da-fba4-7d22-9f30-6e1d2f304b5c';
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () =>
          jsonResponse({
            traces: [
              {
                ...TRACE_ONE,
                id: firstTraceId,
                session_id: firstSessionId,
                session_external_id: undefined,
              },
              {
                ...TRACE_TWO,
                id: secondTraceId,
                session_id: secondSessionId,
                session_external_id: undefined,
              },
            ],
            total: 2,
          }),
      })
    );

    renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    const firstRow = getTraceRow('Checkout Trace');
    expect(within(firstRow).getByText('6a533100')).toHaveAttribute('title', firstTraceId);
    expect(within(firstRow).getByRole('link', { name: '1e2f3a4b' })).toHaveAttribute(
      'title',
      firstSessionId
    );
    const secondRow = getTraceRow('Latency Trace');
    expect(within(secondRow).getByText('37c94708')).toHaveAttribute('title', secondTraceId);
    expect(within(secondRow).getByRole('link', { name: '2f304b5c' })).toHaveAttribute(
      'title',
      secondSessionId
    );
  });

  it('opens a trace from anywhere on its row and keeps the list as the return URL', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/traces?q=checkout']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await user.click(within(getTraceRow('Checkout Trace')).getByText('$0.12'));

    await waitFor(() => {
      expect(router.state.location.pathname).toBe(`/traces/${TRACE_ONE.id}`);
    });
    expect(router.state.location.state).toEqual({ returnTo: '/traces?q=checkout' });
  });

  it('follows the session link instead of opening the trace', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await user.click(
      within(getTraceRow('Checkout Trace')).getByRole('link', { name: SESSION_EXTERNAL_ID })
    );

    await waitFor(() => {
      expect(router.state.location.pathname).toBe(`/sessions/${SESSION_ID}`);
    });
  });

  it('moves row focus with J and K and opens the focused trace with Enter', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await user.keyboard('j');
    expect(getTraceRow('Checkout Trace')).toHaveFocus();
    await user.keyboard('j');
    expect(getTraceRow('Latency Trace')).toHaveFocus();
    await user.keyboard('j');
    expect(getTraceRow('Latency Trace')).toHaveFocus();
    await user.keyboard('k');
    expect(getTraceRow('Checkout Trace')).toHaveFocus();

    await user.keyboard('{Enter}');
    await waitFor(() => {
      expect(router.state.location.pathname).toBe(`/traces/${TRACE_ONE.id}`);
    });
  });

  it('focuses the search box with / and ignores J and K while typing', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();

    await user.keyboard('/');
    const searchInput = screen.getByLabelText('Search');
    expect(searchInput).toHaveFocus();
    expect(searchInput).toHaveValue('');

    await user.keyboard('jk');
    expect(searchInput).toHaveFocus();
    expect(searchInput).toHaveValue('jk');
  });

  it('switches views through URL presets and keeps the other filters', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes([`/traces?q=checkout&session_id=${SESSION_ID}`]);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: /^All traces/ })).toHaveAttribute(
      'aria-selected',
      'true'
    );

    await user.click(screen.getByRole('tab', { name: /^Failures/ }));
    await waitFor(() => {
      expect(router.state.location.search).toBe(
        `?session_id=${SESSION_ID}&q=checkout&status=failed`
      );
    });
    expect(screen.getByRole('tab', { name: /^Failures/ })).toHaveAttribute(
      'aria-selected',
      'true'
    );
    expect(screen.getByRole('tabpanel')).toHaveAttribute(
      'aria-labelledby',
      'traces-view-tab-failed'
    );
    expect(screen.queryByRole('button', { name: 'Clear Status filter' })).not.toBeInTheDocument();

    await user.click(screen.getByRole('tab', { name: 'Slower than 10s' }));
    await waitFor(() => {
      expect(router.state.location.search).toBe(
        `?session_id=${SESSION_ID}&q=checkout&min_duration_ms=10000`
      );
    });
    expect(screen.getByRole('button', { name: /Advanced/ })).toHaveAttribute(
      'aria-expanded',
      'false'
    );

    await act(async () => {
      await router.navigate('/traces?status=completed');
    });
    for (const tab of screen.getAllByRole('tab')) {
      expect(tab).toHaveAttribute('aria-selected', 'false');
    }
    expect(screen.getByRole('button', { name: 'Clear Status filter' })).toBeInTheDocument();
  });

  it('applies a rolling time range and switches to custom dates', async () => {
    const user = userEvent.setup();
    const dayMs = 24 * 60 * 60 * 1000;
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    expect(screen.queryByLabelText('Start Date')).not.toBeInTheDocument();

    fetchMock.mockClear();
    const before = Date.now();
    await user.selectOptions(screen.getByLabelText('Time range'), '24h');

    await waitFor(() => {
      expect(router.state.location.search).toBe('?range=24h');
    });
    await waitFor(() => {
      expect(getTraceListRequests().length).toBeGreaterThan(0);
    });
    const from = Date.parse(
      getTraceListRequests().at(-1)?.searchParams.get('start_time_from') ?? ''
    );
    expect(from).toBeGreaterThanOrEqual(before - dayMs);
    expect(from).toBeLessThanOrEqual(Date.now() - dayMs);
    expect(screen.getByRole('button', { name: 'Clear Time filter' })).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText('Time range'), 'custom');
    await waitFor(() => {
      expect(router.state.location.search).toMatch(/^\?start_time_from=/);
    });
    expect(screen.getByLabelText('Start Date')).not.toHaveValue('');
    expect(screen.getByLabelText('End Date')).toHaveValue('');
  });

  it('hides a column from the Columns menu and remembers it in this browser', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const firstView = renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: 'Tokens' })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Columns' }));
    await user.click(screen.getByRole('checkbox', { name: 'Tokens' }));

    expect(screen.queryByRole('columnheader', { name: 'Tokens' })).not.toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('checkbox', { name: 'Tokens' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Columns' })).toHaveFocus();
    firstView.unmount();

    renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    expect(screen.queryByRole('columnheader', { name: 'Tokens' })).not.toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: 'Cost' })).toBeInTheDocument();
  });

  it('stops polling every trace query while Live is off', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { queryClient } = renderTraceRoutes(['/traces']);
    expect(await screen.findByText('Checkout Trace')).toBeInTheDocument();
    const intervals = () =>
      queryClient
        .getQueryCache()
        .getAll()
        .flatMap((query) => query.observers.map((observer) => observer.options.refetchInterval));

    // The table refreshes every 5 seconds; the view counts and KPI sample every 30.
    expect(new Set(intervals())).toEqual(new Set([5000, 30_000]));

    await user.click(screen.getByRole('button', { name: 'Live' }));

    expect(screen.getByRole('button', { name: 'Live' })).toHaveAttribute('aria-pressed', 'false');
    await waitFor(() => {
      expect(new Set(intervals())).toEqual(new Set([false]));
    });
  });
});
