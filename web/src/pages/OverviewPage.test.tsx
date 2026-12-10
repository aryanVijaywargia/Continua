import { act, screen, waitFor, within } from '@testing-library/react';
import { focusManager } from '@tanstack/react-query';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { clearApiKey, setApiKey } from '../api/client';
import { TRACE_ONE, TRACE_THREE, TRACE_TWO, TRACE_ZETA } from '../test/traceFixtures';
import {
  buildFetchHandler,
  createSpan,
  getRequests,
  jsonResponse,
  renderTraceRoutes,
} from './testUtils';

let fetchMock: ReturnType<typeof vi.fn>;

/** Serves each overview list query by its filter, the way the API would. */
function listByFilter(
  overrides: {
    all?: () => Response;
    failed?: () => Response;
    running?: () => Response;
    withErrors?: () => Response;
  } = {}
) {
  return (url: URL) => {
    if (url.searchParams.get('status') === 'failed') {
      return overrides.failed?.() ?? jsonResponse({ traces: [TRACE_ONE], total: 1 });
    }
    if (url.searchParams.get('status') === 'running') {
      return overrides.running?.() ?? jsonResponse({ traces: [TRACE_TWO], total: 1 });
    }
    if (url.searchParams.has('has_errors')) {
      return overrides.withErrors?.() ?? jsonResponse({ traces: [TRACE_ONE, TRACE_ZETA], total: 2 });
    }
    return overrides.all?.() ?? jsonResponse({ traces: [TRACE_ONE, TRACE_TWO, TRACE_THREE], total: 3 });
  };
}

function spansByTrace(url: URL) {
  const traceId = url.pathname.split('/')[3];
  if (traceId === TRACE_ONE.id || traceId === TRACE_ZETA.id) {
    return jsonResponse({
      spans: [
        createSpan({
          trace_id: traceId,
          span_id: `${traceId}-llm`,
          kind: 'LLM',
          model: 'claude-sonnet',
          cost_usd: 0.12,
          tokens_in: 120,
          tokens_out: 80,
        }),
        createSpan({
          trace_id: traceId,
          span_id: `${traceId}-tool`,
          kind: 'TOOL',
          name: 'refund.create',
          status: 'FAILED',
          ended_at: '2026-03-14T10:00:01.000Z',
          error_message: 'StripeError: charge_already_refunded',
          output_truncated: true,
        }),
      ],
    });
  }
  if (traceId === TRACE_TWO.id) {
    return jsonResponse({
      spans: [1, 2, 3].map(() => createSpan({ trace_id: traceId })),
    });
  }
  return jsonResponse({ spans: [] });
}

/** A key-figure card is a link; find it by its label. */
async function findCard(figures: HTMLElement, label: string): Promise<HTMLElement> {
  const card = (await within(figures).findByText(label)).closest('a');
  expect(card).not.toBeNull();
  return card as HTMLElement;
}

beforeEach(() => {
  fetchMock = vi.fn();
  vi.stubGlobal('fetch', fetchMock);
  localStorage.clear();
  setApiKey('test-key');
});

afterEach(() => {
  clearApiKey();
  localStorage.clear();
  vi.unstubAllGlobals();
});

describe('OverviewPage', () => {
  it('shows key figures, failures grouped by failing step, and step-derived cards', async () => {
    fetchMock.mockImplementation(buildFetchHandler({ list: listByFilter(), spans: spansByTrace }));

    renderTraceRoutes(['/dashboard']);

    expect(await screen.findByRole('heading', { name: 'Overview' })).toBeInTheDocument();
    const figures = screen.getByRole('region', { name: 'Key figures' });
    const traces = await findCard(figures, 'Traces');
    expect(traces).toHaveAttribute('href', '/traces');
    expect(within(traces).getByText('3')).toBeInTheDocument();

    const failureRate = await findCard(figures, 'Failure rate');
    expect(failureRate).toHaveAttribute('href', '/traces?status=failed');
    expect(within(failureRate).getByText('33%')).toBeInTheDocument();
    expect(within(failureRate).getByText('1 trace')).toBeInTheDocument();

    const p95 = await findCard(figures, 'p95 duration');
    expect(p95).toHaveAttribute('href', '/traces?min_duration_ms=3000');
    expect(within(p95).getByText('3.00s')).toBeInTheDocument();
    expect(within(p95).getByText('p50 2.00s')).toBeInTheDocument();

    const cost = await findCard(figures, 'Cost');
    expect(within(cost).getByText('$0.16')).toBeInTheDocument();
    expect(within(cost).getByText('305 tokens')).toBeInTheDocument();
    expect(within(cost).getByText('$0.05 for each trace')).toBeInTheDocument();

    const attention = screen.getByRole('region', { name: 'Needs attention' });
    const step = await within(attention).findByRole('link', { name: /refund\.create/ });
    expect(step).toHaveAttribute('href', '/traces?has_errors=true&q=refund.create');
    expect(step).toHaveTextContent('TOOL');
    const row = step.closest('tr');
    expect(row).not.toBeNull();
    expect(within(row as HTMLElement).getByText('StripeError: charge_already_refunded')).toBeInTheDocument();
    expect(within(row as HTMLElement).getByText('2')).toBeInTheDocument();
    expect(within(attention).getByRole('link', { name: 'All failures' })).toHaveAttribute(
      'href',
      '/traces?has_errors=true'
    );

    const running = screen.getByRole('region', { name: 'Running now' });
    expect(within(running).getByRole('link', { name: 'Latency Trace' })).toHaveAttribute(
      'href',
      `/traces/${TRACE_TWO.id}`
    );
    expect(await within(running).findByText(/· 3 steps$/)).toBeInTheDocument();

    const durations = screen.getByRole('region', { name: 'Duration by trace' });
    expect(within(durations).getByText('Checkout Trace')).toBeInTheDocument();
    expect(within(durations).getByText('Alpha Trace')).toBeInTheDocument();
    // A running trace has no recorded duration, so it gets no bar.
    expect(within(durations).queryByText('Latency Trace')).not.toBeInTheDocument();

    const models = screen.getByRole('region', { name: 'Cost by model' });
    expect(await within(models).findByText('claude-sonnet')).toBeInTheDocument();
    expect(within(models).getByText('$0.12')).toBeInTheDocument();

    const coverage = screen.getByRole('region', { name: 'Data coverage' });
    expect(within(coverage).getByText('LLM steps with token counts').nextSibling).toHaveTextContent('100%');
    expect(within(coverage).getByText('Steps with truncated payloads').nextSibling).toHaveTextContent('20%');
    expect(within(coverage).getAllByText('Steps of all 3 traces in range.').length).toBeGreaterThan(0);
  });

  it('says nothing failed when no trace in range has a failure', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: listByFilter({
          failed: () => jsonResponse({ traces: [], total: 0 }),
          withErrors: () => jsonResponse({ traces: [], total: 0 }),
        }),
        spans: spansByTrace,
      })
    );

    renderTraceRoutes(['/dashboard']);

    const attention = await screen.findByRole('region', { name: 'Needs attention' });
    expect(
      await within(attention).findByText('No failed traces and no failed steps in this range.')
    ).toBeInTheDocument();
    const failureRate = await findCard(
      screen.getByRole('region', { name: 'Key figures' }),
      'Failure rate'
    );
    expect(within(failureRate).getByText('0%')).toBeInTheDocument();
  });

  it('stores the range in the URL and compares against the prior period', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler({ list: listByFilter(), spans: spansByTrace }));

    const { router } = renderTraceRoutes(['/dashboard']);
    expect(await screen.findByRole('heading', { name: 'Overview' })).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText('Date range'), '7d');

    expect(router.state.location.search).toBe('?range=7d');
    const figures = screen.getByRole('region', { name: 'Key figures' });
    expect((await findCard(figures, 'Traces')).getAttribute('href')).toMatch(
      /^\/traces\?start_time_from=/
    );
    expect(
      await within(figures).findAllByText('No change against the prior 7 days')
    ).not.toHaveLength(0);

    const traceRequests = getRequests(fetchMock, '/api/traces');
    expect(traceRequests.some((url) => url.searchParams.has('start_time_from'))).toBe(true);
    expect(traceRequests.some((url) => url.searchParams.has('start_time_to'))).toBe(true);
  });

  it('keeps the page visible when one query fails', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: listByFilter({
          failed: () => jsonResponse({ message: 'Failed traces unavailable' }, 500),
        }),
        spans: spansByTrace,
      })
    );

    renderTraceRoutes(['/dashboard']);

    expect(await screen.findByText(/Overview data is partially unavailable/i)).toBeInTheDocument();
    expect(screen.getByText(/Failed traces unavailable/)).toBeInTheDocument();
    const traces = await findCard(screen.getByRole('region', { name: 'Key figures' }), 'Traces');
    expect(within(traces).getByText('3')).toBeInTheDocument();
    expect(
      await within(screen.getByRole('region', { name: 'Needs attention' })).findByRole('link', {
        name: /refund\.create/,
      })
    ).toBeInTheDocument();
  });

  it('says when duration, cost, and the p95 change come from a sample', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: listByFilter({
          all: () => jsonResponse({ traces: [TRACE_ONE, TRACE_TWO, TRACE_THREE], total: 250 }),
        }),
        spans: spansByTrace,
      })
    );

    renderTraceRoutes(['/dashboard?range=24h']);

    expect(
      await screen.findByText(
        'Duration and cost use the 3 most recent of 250 traces in range. The trace and failure counts cover the whole range. The p95 change uses the 3 most recent of 250 traces in the prior 24 hours.'
      )
    ).toBeInTheDocument();
    const traces = await findCard(screen.getByRole('region', { name: 'Key figures' }), 'Traces');
    expect(within(traces).getByText('250')).toBeInTheDocument();
  });

  it('says when the trace list did not load instead of loading forever', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: listByFilter({
          all: () => jsonResponse({ message: 'Trace list unavailable' }, 500),
        }),
        spans: spansByTrace,
      })
    );

    renderTraceRoutes(['/dashboard']);

    for (const name of ['Duration by trace', 'Cost by model', 'Data coverage']) {
      expect(
        await within(screen.getByRole('region', { name })).findByText('Could not load traces.')
      ).toBeInTheDocument();
    }
  });

  it('moves the range end to now when the tab regains focus', async () => {
    fetchMock.mockImplementation(buildFetchHandler({ list: listByFilter(), spans: spansByTrace }));
    const rangeStarts = () =>
      getRequests(fetchMock, '/api/traces')
        .filter((url) => url.searchParams.get('limit') === '100' && !url.searchParams.has('start_time_to'))
        .map((url) => url.searchParams.get('start_time_from') ?? '');
    const spanRequests = () =>
      fetchMock.mock.calls.length - getRequests(fetchMock, '/api/traces').length;

    renderTraceRoutes(['/dashboard?range=24h']);
    const coverage = await screen.findByRole('region', { name: 'Data coverage' });
    await within(coverage).findByText('LLM steps with token counts');
    const [firstStart] = rangeStarts();
    const spanRequestsBefore = spanRequests();
    await new Promise((resolve) => setTimeout(resolve, 5));

    act(() => {
      focusManager.setFocused(false);
      focusManager.setFocused(true);
    });

    await waitFor(() => expect(new Set(rangeStarts()).size).toBe(2));
    expect(rangeStarts().every((start) => start >= firstStart)).toBe(true);
    // Steps already loaded are not reloaded on focus.
    expect(spanRequests()).toBe(spanRequestsBefore);
    act(() => focusManager.setFocused(undefined));
  });

  it('marks an engine run that waits instead of running', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: listByFilter({
          running: () =>
            jsonResponse({
              traces: [
                {
                  ...TRACE_TWO,
                  name: 'order_fulfilment',
                  engine: {
                    run_id: 'run-1',
                    definition_name: 'order_fulfilment',
                    definition_version: 'v3',
                    projection_state: 'up_to_date',
                    status: 'WAITING',
                  },
                },
              ],
              total: 7,
            }),
        }),
        spans: spansByTrace,
      })
    );

    renderTraceRoutes(['/dashboard']);

    const running = await screen.findByRole('region', { name: 'Running now' });
    expect(await within(running).findByText(/^waiting · /)).toBeInTheDocument();
    expect(within(running).getByRole('link', { name: 'All 7 running traces' })).toHaveAttribute(
      'href',
      '/traces?status=running'
    );
  });
});
