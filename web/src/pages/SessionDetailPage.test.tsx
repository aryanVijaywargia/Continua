import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { downloadJsonFile } from '../utils/downloadJson';
import {
  RUNNING_SESSION_NARRATIVE,
  SESSION_EXTERNAL_ID,
  SESSION_ID,
  SESSION_NARRATIVE,
  SESSION_ONE,
  TRACE_ONE,
  TRACE_TWO,
  TRUNCATED_SESSION_NARRATIVE,
  buildFetchHandler,
  createSessionNarrativeTrace,
  createDeferredResponse,
  createSpan,
  getRequests,
  jsonResponse,
  readRequestUrl,
  renderTraceRoutes,
  type RequestInput,
} from './testUtils';

vi.mock('../utils/downloadJson', () => ({
  downloadJsonFile: vi.fn(),
}));

let fetchMock: ReturnType<typeof vi.fn>;

function getTraceListRequests(): URL[] {
  return getRequests(fetchMock, '/api/traces');
}

function getSessionNarrativeRequests(): URL[] {
  return getRequests(fetchMock, `/api/sessions/${SESSION_ID}/narrative`);
}

async function waitForSessionTraceFetch(search: string) {
  await waitFor(() => {
    expect(getTraceListRequests().at(-1)?.search).toBe(search);
  });
}

beforeEach(() => {
  fetchMock = vi.fn();
  vi.mocked(downloadJsonFile).mockReset();
  vi.stubGlobal('fetch', fetchMock);
  localStorage.clear();
});

afterEach(() => {
  localStorage.clear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('SessionDetailPage', () => {
  const journeyBaselineId = '423e4567-e89b-12d3-a456-426614174000';
  const journeyCandidateId = '423e4567-e89b-12d3-a456-426614174001';
  const journeyNarrative = {
    ...SESSION_NARRATIVE,
    traces: [
      createSessionNarrativeTrace({
        ...SESSION_NARRATIVE.traces[0],
        id: journeyBaselineId,
        name: 'Alpha Narrative',
        status: 'COMPLETED',
      }),
      createSessionNarrativeTrace({
        ...SESSION_NARRATIVE.traces[1],
        id: journeyCandidateId,
        name: 'Checkout Narrative',
        status: 'FAILED',
      }),
    ],
  };

  it('renders the header, view tabs, one card for each turn, and the summary panel', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect(await screen.findByRole('heading', { name: 'Checkout Session' })).toBeInTheDocument();
    expect(screen.getByText('Last turn failed')).toBeInTheDocument();
    expect(screen.getByText('user-123', { selector: 'span.font-mono' })).toBeInTheDocument();

    const stats = screen.getByText('Turns').closest('dl') as HTMLElement;
    expect(within(stats).getByText('1 failed', { exact: false })).toBeInTheDocument();
    expect(within(stats).getByText('Elapsed')).toBeInTheDocument();
    expect(within(stats).getByText('1h 00m')).toBeInTheDocument();
    expect(within(stats).getByText('Agent time')).toBeInTheDocument();
    expect(within(stats).getByText('5.00s')).toBeInTheDocument();
    expect(within(stats).getByText('Tokens')).toBeInTheDocument();
    expect(within(stats).getByText('Cost')).toBeInTheDocument();

    expect(screen.getByRole('tab', { name: 'Thread' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('tab', { name: 'Timeline' })).toHaveAttribute('aria-selected', 'false');

    const firstTurn = await screen.findByRole('article', { name: 'Turn 1' });
    expect(within(firstTurn).getByRole('link', { name: 'Alpha Narrative' })).toBeInTheDocument();
    expect(within(firstTurn).getByText('Pick alpha path')).toBeInTheDocument();
    expect(await within(firstTurn).findByText('hello')).toBeInTheDocument();
    expect(within(firstTurn).getByText('world')).toBeInTheDocument();
    const secondTurn = screen.getByRole('article', { name: 'Turn 2' });
    expect(within(secondTurn).getByRole('link', { name: 'Checkout Narrative' })).toBeInTheDocument();
    expect(within(secondTurn).getByText('Inferred link to turn 1')).toBeInTheDocument();

    const panel = screen.getByRole('complementary', { name: 'Session summary' });
    expect(within(panel).getByText('Turns in time')).toBeInTheDocument();
    expect(within(panel).getByText('Cost by turn')).toBeInTheDocument();
    expect(within(panel).getByText(SESSION_EXTERNAL_ID)).toBeInTheDocument();
    expect(within(panel).getByText('Checkout Session')).toBeInTheDocument();
    expect(within(panel).getByText('14174000')).toHaveAttribute('title', SESSION_ID);
    expect(
      within(panel).getByText('The longest wait was 59m 57s, between turn 1 and turn 2.')
    ).toBeInTheDocument();

    expect(screen.queryByRole('button', { name: /Ask/ })).not.toBeInTheDocument();
    expect(screen.queryByLabelText('Search')).not.toBeInTheDocument();
    await waitForSessionTraceFetch(`?limit=20&session_id=${SESSION_ID}`);
  });

  it('shows the steps of a turn and opens its failed step', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: (url) =>
          url.pathname.includes(TRACE_ONE.id)
            ? jsonResponse({
                spans: [
                  createSpan({ span_id: 'root', name: 'support_agent.run', kind: 'AGENT' }),
                  createSpan({
                    span_id: 'classify',
                    parent_span_id: 'root',
                    name: 'classify_intent',
                    kind: 'LLM',
                    latency_ms: 980,
                    started_at: '2026-03-14T10:00:00.100Z',
                  }),
                  createSpan({
                    span_id: 'refund-1',
                    parent_span_id: 'root',
                    name: 'refund.create',
                    kind: 'TOOL',
                    status: 'FAILED',
                    error_message: 'StripeError: charge_already_refunded',
                    started_at: '2026-03-14T10:00:01.000Z',
                    ended_at: '2026-03-14T10:00:01.200Z',
                  }),
                  createSpan({
                    span_id: 'refund-2',
                    parent_span_id: 'root',
                    name: 'refund.create',
                    kind: 'TOOL',
                    status: 'FAILED',
                    error_message: 'StripeError: charge_already_refunded',
                    started_at: '2026-03-14T10:00:01.500Z',
                    ended_at: '2026-03-14T10:00:01.900Z',
                  }),
                ],
              })
            : jsonResponse({ spans: [] }),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    const failedTurn = await screen.findByRole('article', { name: 'Turn 2' });
    const classify = await within(failedTurn).findByRole('link', { name: /classify_intent/ });
    expect(classify).toHaveAttribute('href', `/traces/${TRACE_ONE.id}?span=classify`);
    expect(classify).toHaveTextContent('LLM');
    expect(within(failedTurn).getByRole('link', { name: /refund\.create/ })).toHaveTextContent(
      'failed ×2'
    );
    expect(within(failedTurn).queryByRole('link', { name: /support_agent\.run/ })).toBeNull();
    expect(within(failedTurn).getByText('StripeError: charge_already_refunded')).toBeInTheDocument();
    expect(within(failedTurn).getByRole('link', { name: 'Open the failed step' })).toHaveAttribute(
      'href',
      `/traces/${TRACE_ONE.id}?span=refund-1`
    );
  });

  it.each(['', '   '])(
    'labels a turn step named %j "Unnamed step" and lists no name for a session with that name (#674)',
    async (name) => {
      fetchMock.mockImplementation(
        buildFetchHandler({
          sessionDetail: () => jsonResponse({ ...SESSION_ONE, name }),
          spans: (url) =>
            jsonResponse({
              spans: url.pathname.includes(TRACE_ONE.id)
                ? [
                    createSpan({ span_id: 'root', name: 'support_agent.run', kind: 'AGENT' }),
                    createSpan({
                      span_id: 'blank',
                      parent_span_id: 'root',
                      name,
                      kind: 'TOOL',
                      status: 'FAILED',
                      error_message: 'StripeError: charge_already_refunded',
                    }),
                  ]
                : [],
            }),
        })
      );

      renderTraceRoutes([`/sessions/${SESSION_ID}`]);

      expect(
        await screen.findByRole('heading', { level: 1, name: SESSION_EXTERNAL_ID })
      ).toBeInTheDocument();
      const panel = screen.getByRole('complementary', { name: 'Session summary' });
      expect(within(panel).getByText('external_id')).toBeInTheDocument();
      expect(within(panel).queryByText('name')).not.toBeInTheDocument();

      const failedTurn = await screen.findByRole('article', { name: 'Turn 2' });
      const step = await within(failedTurn).findByRole('link', { name: /Unnamed step/ });
      expect(within(step).getByText('Unnamed step')).toHaveClass('text-fg-3');
      expect(within(failedTurn).getByText('Failed step:').textContent).toBe(
        'Failed step: Unnamed step'
      );
    }
  );

  it('shows the digits of a large integer in a turn without text (#695)', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () =>
          new Response(
            JSON.stringify({ ...TRACE_ONE, input: { account: 0 } }).replace(
              '"account":0',
              '"account":9007199254740993'
            ),
            { headers: { 'Content-Type': 'application/json' } }
          ),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect((await screen.findAllByText('{"account":9007199254740993}')).length).toBeGreaterThan(0);
  });

  it('titles a session with a blank name and external ID "Unnamed session" (#674)', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionDetail: () => jsonResponse({ ...SESSION_ONE, name: undefined, external_id: '   ' }),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    const heading = await screen.findByRole('heading', { level: 1, name: 'Unnamed session' });
    expect(within(heading).getByText('Unnamed session')).toHaveClass('text-fg-3');
    const breadcrumb = screen.getByRole('navigation', { name: 'Breadcrumb' });
    expect(within(breadcrumb).getByText('Unnamed session')).toHaveClass('text-fg-3');
  });

  it('links Compare to the two most recent finished traces when nothing is selected', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionNarrative: () => jsonResponse(journeyNarrative),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect(await screen.findByRole('link', { name: 'Alpha Narrative' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Compare' })).toHaveAttribute(
      'href',
      `/sessions/${SESSION_ID}/compare?baseline_trace_id=${journeyBaselineId}&candidate_trace_id=${journeyCandidateId}`
    );
  });

  it('shows the external ID and states why Compare is off for a one-trace session', async () => {
    const singleTrace = createSessionNarrativeTrace({
      ...SESSION_NARRATIVE.traces[0],
      name: 'Catalog review workflow',
      total_cost_usd: 0,
      total_tokens_in: 0,
      total_tokens_out: 0,
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionDetail: () =>
          jsonResponse({ ...SESSION_ONE, name: undefined, user_id: undefined, metadata: {} }),
        sessionNarrative: () =>
          jsonResponse({
            summary: {
              ...SESSION_NARRATIVE.summary,
              total_trace_count: 1,
              returned_trace_count: 1,
              completed_trace_count: 1,
              failed_trace_count: 0,
              total_cost_usd: 0,
              total_tokens_in: 0,
              total_tokens_out: 0,
              inferred_link_count: 0,
              unlinked_trace_count: 1,
            },
            traces: [singleTrace],
          }),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect(
      await screen.findByRole('heading', { name: SESSION_EXTERNAL_ID })
    ).toBeInTheDocument();
    expect(await screen.findByText('Last turn OK')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Compare' })).toBeDisabled();
    expect(screen.getByText('Needs two traces — this session has one')).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Compare' })).not.toBeInTheDocument();

    const stats = screen.getByText('Turns').closest('dl') as HTMLElement;
    expect(within(stats).getAllByTitle(/Token and cost fields read 0/)).toHaveLength(2);

    const panel = screen.getByRole('complementary', { name: 'Session summary' });
    expect(within(panel).getByText('Not recorded')).toBeInTheDocument();
    expect(
      within(panel).getByText(/These turns recorded no token or cost usage/)
    ).toBeInTheDocument();
    expect(within(panel).queryByText('The longest wait', { exact: false })).toBeNull();
  });

  it('keeps narrative loading and error states local to the thread', async () => {
    const deferredNarrative = createDeferredResponse();
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionNarrative: () => deferredNarrative.promise,
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect(await screen.findByRole('heading', { name: 'Checkout Session' })).toBeInTheDocument();
    expect(screen.getByText('Loading session thread...')).toBeInTheDocument();

    deferredNarrative.resolve(jsonResponse(SESSION_NARRATIVE));
    expect(await screen.findByRole('link', { name: 'Alpha Narrative' })).toBeInTheDocument();

    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionNarrative: () => jsonResponse({ message: 'Narrative failed' }, 500),
      })
    );
  });

  it('shows an inline narrative error without breaking the shell', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionNarrative: () => jsonResponse({ message: 'Narrative failed' }, 500),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect(await screen.findByRole('heading', { name: 'Checkout Session' })).toBeInTheDocument();
    expect(await screen.findByText(/Error loading narrative:/)).toHaveTextContent(
      'Narrative failed'
    );
  });

  it('labels the links of traces with an empty or white-space-only name in both views', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionNarrative: () =>
          jsonResponse({
            ...SESSION_NARRATIVE,
            traces: [
              createSessionNarrativeTrace({ ...SESSION_NARRATIVE.traces[0], name: '' }),
              createSessionNarrativeTrace({ ...SESSION_NARRATIVE.traces[1], name: '   ' }),
            ],
          }),
        list: () =>
          jsonResponse({
            traces: [
              { ...TRACE_ONE, name: '' },
              { ...TRACE_TWO, name: '   ' },
            ],
            total: 2,
          }),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    for (const turnName of ['Turn 1', 'Turn 2']) {
      const turn = await screen.findByRole('article', { name: turnName });
      const link = within(turn).getByRole('link', { name: 'Unnamed trace' });
      expect(link).toHaveTextContent(/^Unnamed trace$/);
      expect(within(link).getByText('Unnamed trace')).toHaveClass('text-fg-3');
    }

    await user.click(screen.getByRole('tab', { name: 'Timeline' }));
    const table = await screen.findByRole('table');
    await waitFor(() =>
      expect(within(table).getAllByRole('link', { name: 'Unnamed trace' })).toHaveLength(2)
    );
    for (const link of within(table).getAllByRole('link', { name: 'Unnamed trace' })) {
      expect(within(link).getByText('Unnamed trace')).toHaveClass('text-fg-3');
    }
  });

  it('renders the Timeline view with URL-backed sort and pagination state', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: (url) =>
          jsonResponse({
            traces: url.searchParams.get('limit') === '50' ? [TRACE_TWO] : [TRACE_ONE],
            total: 60,
          }),
      })
    );

    const { router } = renderTraceRoutes([
      `/sessions/${SESSION_ID}?sort_by=started_at&sort_dir=asc&limit=50&offset=20`,
    ]);

    await screen.findByRole('heading', { name: 'Checkout Session' });
    await user.click(screen.getByRole('tab', { name: 'Timeline' }));
    expect(await screen.findByRole('link', { name: 'Latency Trace' })).toBeInTheDocument();
    expect(router.state.location.search).toBe(
      '?limit=50&offset=20&sort_by=started_at&sort_dir=asc&view=timeline'
    );
    await waitForSessionTraceFetch(
      `?limit=50&offset=20&session_id=${SESSION_ID}&sort_by=started_at&sort_dir=asc`
    );

    await user.click(screen.getByRole('button', { name: 'Started' }));
    await waitForSessionTraceFetch(
      `?limit=50&session_id=${SESSION_ID}&sort_by=started_at&sort_dir=desc`
    );
    await waitFor(() => {
      expect(router.state.location.search).toBe(
        '?limit=50&sort_by=started_at&sort_dir=desc&view=timeline'
      );
    });

    await user.selectOptions(screen.getByRole('combobox', { name: 'Rows per page' }), '20');
    await waitForSessionTraceFetch(
      `?limit=20&session_id=${SESSION_ID}&sort_by=started_at&sort_dir=desc`
    );
  });

  it('shows a different short ID for UUIDv7 traces from the same minute in the Timeline view', async () => {
    const firstTraceId = '01a276da-fbbc-795a-9071-2bf46a533100';
    const secondTraceId = '01a276da-fbd8-760a-a3ce-1a1637c94708';
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () =>
          jsonResponse({
            traces: [
              { ...TRACE_ONE, id: firstTraceId },
              { ...TRACE_TWO, id: secondTraceId },
            ],
            total: 2,
          }),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}?view=timeline`]);

    expect(await screen.findByRole('link', { name: 'Latency Trace' })).toBeInTheDocument();
    expect(screen.getByText('6a533100')).toHaveAttribute('title', firstTraceId);
    expect(screen.getByText('37c94708')).toHaveAttribute('title', secondTraceId);
  });

  it('tracks compare selections from the thread in the URL and opens comparison', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionNarrative: () => jsonResponse(journeyNarrative),
      })
    );

    const { router } = renderTraceRoutes([
      `/sessions/${SESSION_ID}?sort_by=started_at&sort_dir=asc&offset=20`,
    ]);

    expect(await screen.findByRole('link', { name: 'Alpha Narrative' })).toBeInTheDocument();
    const alphaCard = screen.getByRole('link', { name: 'Alpha Narrative' }).closest('article');
    const checkoutCard = screen.getByRole('link', { name: 'Checkout Narrative' }).closest('article');
    if (!alphaCard || !checkoutCard) {
      throw new Error('Expected turn cards');
    }
    await user.click(within(alphaCard as HTMLElement).getByRole('button', { name: 'Set baseline' }));
    await user.click(within(checkoutCard as HTMLElement).getByRole('button', { name: 'Set candidate' }));

    await waitFor(() => {
      expect(router.state.location.search).toContain(`baseline_trace_id=${journeyBaselineId}`);
      expect(router.state.location.search).toContain(`candidate_trace_id=${journeyCandidateId}`);
      expect(router.state.location.search).toContain('sort_by=started_at');
      expect(router.state.location.search).toContain('sort_dir=asc');
      expect(router.state.location.search).toContain('offset=20');
    });

    expect(screen.getByRole('link', { name: 'Open comparison' })).toHaveAttribute(
      'href',
      `/sessions/${SESSION_ID}/compare?baseline_trace_id=${journeyBaselineId}&candidate_trace_id=${journeyCandidateId}`
    );
  });

  it('keeps compare buttons disabled for running traces', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionNarrative: () => jsonResponse(RUNNING_SESSION_NARRATIVE),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect(await screen.findByRole('link', { name: 'Alpha Narrative' })).toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: 'Set baseline' })[0]).toBeDisabled();
    expect(screen.getAllByRole('button', { name: 'Set candidate' })[0]).toBeDisabled();
  });

  it('keeps the status filter in the URL and applies it to both views', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes([`/sessions/${SESSION_ID}?limit=50&offset=20`]);

    expect(await screen.findByRole('link', { name: 'Alpha Narrative' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /^Failed/ }));

    expect(screen.queryByRole('link', { name: 'Alpha Narrative' })).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Checkout Narrative' })).toBeInTheDocument();
    expect(screen.getByRole('article', { name: 'Turn 2' })).toBeInTheDocument();
    expect(router.state.location.search).toBe('?limit=50&status=failed');
    expect(screen.getByRole('button', { name: /^Failed/ })).toHaveAttribute('aria-pressed', 'true');
    await waitForSessionTraceFetch(`?limit=50&session_id=${SESSION_ID}&status=failed`);

    await user.click(screen.getByRole('button', { name: /^All/ }));
    expect(router.state.location.search).toBe('?limit=50');
    expect(await screen.findByRole('link', { name: 'Alpha Narrative' })).toBeInTheDocument();
  });

  it('restores the view and status filter from the URL', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes([`/sessions/${SESSION_ID}?status=failed&view=timeline`]);

    expect(await screen.findByRole('tab', { name: 'Timeline' })).toHaveAttribute(
      'aria-selected',
      'true'
    );
    await waitForSessionTraceFetch(`?limit=20&session_id=${SESSION_ID}&status=failed`);
    expect(await screen.findByRole('button', { name: /^Failed/ })).toHaveAttribute(
      'aria-pressed',
      'true'
    );

    await user.click(screen.getByRole('tab', { name: 'Thread' }));
    expect(router.state.location.search).toBe('?status=failed');
    expect(await screen.findByRole('link', { name: 'Checkout Narrative' })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Alpha Narrative' })).not.toBeInTheDocument();
  });

  it('does not refetch loaded turns when the thread remounts', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    const firstTurn = await screen.findByRole('article', { name: 'Turn 1' });
    expect(await within(firstTurn).findByText('hello')).toBeInTheDocument();
    const turnRequestCount = () =>
      fetchMock.mock.calls.filter(([input]) =>
        /^\/api\/traces\/[^/]+(\/spans)?$/.test(
          new URL(readRequestUrl(input as RequestInput), 'http://localhost').pathname
        )
      ).length;
    const loadedCount = turnRequestCount();

    await user.click(screen.getByRole('tab', { name: 'Timeline' }));
    await user.click(screen.getByRole('tab', { name: 'Thread' }));
    await user.click(screen.getByRole('button', { name: /^Failed/ }));
    await user.click(screen.getByRole('button', { name: /^All/ }));

    const remounted = await screen.findByRole('article', { name: 'Turn 1' });
    expect(within(remounted).getByText('hello')).toBeInTheDocument();
    expect(turnRequestCount()).toBe(loadedCount);
  });

  it('dates the session from its trace times, not its ingest time', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionDetail: () => jsonResponse({ ...SESSION_ONE, created_at: '2026-12-11T08:00:00.000Z' }),
        sessionNarrative: () =>
          jsonResponse({
            summary: {
              ...SESSION_NARRATIVE.summary,
              started_at: '2026-12-01T09:00:00.000Z',
              last_activity_at: '2026-12-11T08:00:00.000Z',
            },
            traces: [
              createSessionNarrativeTrace({
                ...SESSION_NARRATIVE.traces[0],
                started_at: '2026-12-01T09:00:00.000Z',
                ended_at: '2026-12-01T09:00:03.000Z',
              }),
              createSessionNarrativeTrace({
                ...SESSION_NARRATIVE.traces[1],
                started_at: '2026-12-03T10:17:00.000Z',
                ended_at: '2026-12-03T10:17:03.000Z',
              }),
            ],
          }),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect(await screen.findByRole('link', { name: 'Alpha Narrative' })).toBeInTheDocument();
    const stats = screen.getByText('Turns').closest('dl') as HTMLElement;
    expect(within(stats).getByText('2d 1h 17m')).toBeInTheDocument();

    const panel = screen.getByRole('complementary', { name: 'Session summary' });
    const times = within(panel)
      .getAllByRole('time')
      .map((element) => element.getAttribute('datetime'));
    expect(times).toEqual([
      '2026-12-01T09:00:00.000Z',
      '2026-12-03T10:17:03.000Z',
      '2026-12-11T08:00:00.000Z',
    ]);
  });

  it('takes the last activity and last-turn status from the newest trace of a long session', async () => {
    const newestTrace = {
      ...TRACE_ONE,
      id: 'trace-newest',
      name: 'Newest Trace',
      status: 'COMPLETED' as const,
      started_at: '2026-03-15T12:00:00.000Z',
      ended_at: '2026-03-15T12:00:04.000Z',
    };
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionNarrative: () => jsonResponse(TRUNCATED_SESSION_NARRATIVE),
        list: (url) =>
          jsonResponse({
            traces: url.searchParams.get('sort_dir') === 'desc' ? [newestTrace] : [TRACE_ONE],
            total: 150,
          }),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect(await screen.findByText('Last turn OK')).toBeInTheDocument();
    expect(
      screen.getByText('Showing the first 100 of 150 turns. The Timeline lists every trace.')
    ).toBeInTheDocument();
    const stats = screen.getByText('Agent time').closest('div') as HTMLElement;
    expect(within(stats).getByText('· first 100')).toBeInTheDocument();
    const panel = screen.getByRole('complementary', { name: 'Session summary' });
    expect(within(panel).getAllByRole('time')[1]).toHaveAttribute(
      'datetime',
      newestTrace.ended_at
    );
  });

  it('refreshes the newest trace of a long session when its running turn ends', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let finished = false;
    const newestTrace = {
      ...TRACE_ONE,
      id: 'trace-newest',
      started_at: '2026-03-15T12:00:00.000Z',
    };
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionNarrative: () =>
          jsonResponse({
            ...TRUNCATED_SESSION_NARRATIVE,
            summary: {
              ...TRUNCATED_SESSION_NARRATIVE.summary,
              running_trace_count: finished ? 0 : 1,
            },
          }),
        list: (url) =>
          jsonResponse({
            traces:
              url.searchParams.get('sort_dir') === 'desc'
                ? [
                    finished
                      ? { ...newestTrace, status: 'COMPLETED', ended_at: '2026-03-15T12:00:04.000Z' }
                      : { ...newestTrace, status: 'RUNNING', ended_at: undefined },
                  ]
                : [TRACE_ONE],
            total: 150,
          }),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect(await screen.findByText('Last turn running')).toBeInTheDocument();
    finished = true;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });
    expect(await screen.findByText('Last turn OK')).toBeInTheDocument();
  }, 10_000);

  it('preserves returnTo when navigating from the thread to trace detail', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes([
      `/sessions/${SESSION_ID}?sort_by=started_at&sort_dir=asc&offset=20`,
    ]);

    expect(await screen.findByRole('link', { name: 'Checkout Narrative' })).toBeInTheDocument();
    await user.click(screen.getByRole('link', { name: 'Checkout Narrative' }));

    expect(await screen.findByRole('button', { name: /Trace Context/i })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '← Session' })).toHaveAttribute(
      'href',
      `/sessions/${SESSION_ID}?offset=20&sort_by=started_at&sort_dir=asc`
    );
  });

  it('renders metadata and feedback in the summary panel', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionDetail: () =>
          jsonResponse({
            ...SESSION_ONE,
            metadata: {
              plan: 'premium',
              feedback: [
                {
                  score: 'positive',
                  text: 'Checkout recovery worked after retry.',
                  trace: 'Checkout Narrative',
                  user: 'user-123',
                },
              ],
            },
          }),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect(await screen.findByRole('heading', { name: 'Checkout Session' })).toBeInTheDocument();
    const panel = screen.getByRole('complementary', { name: 'Session summary' });
    expect(within(panel).getByText('plan')).toBeInTheDocument();
    expect(within(panel).getByText('premium')).toBeInTheDocument();
    expect(within(panel).getByText('Checkout recovery worked after retry.')).toBeInTheDocument();
    expect(within(panel).getByText('Checkout Narrative')).toBeInTheDocument();
    expect(within(panel).getByText('positive')).toBeInTheDocument();
  });

  it('exports the current session, narrative, traces, and compare state as JSON', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionNarrative: () => jsonResponse(journeyNarrative),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}?baseline_trace_id=${journeyBaselineId}`]);

    expect(await screen.findByRole('link', { name: 'Alpha Narrative' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Export' }));

    expect(downloadJsonFile).toHaveBeenCalledWith(
      `continua-session-${SESSION_ID}.json`,
      expect.objectContaining({
        session: expect.objectContaining({ id: SESSION_ID }),
        narrative: expect.objectContaining({
          summary: expect.objectContaining({ total_trace_count: 2 }),
        }),
        traces: expect.arrayContaining([expect.objectContaining({ id: TRACE_ONE.id })]),
        compare: expect.objectContaining({ baseline_trace_id: journeyBaselineId }),
      })
    );
  });

  it('polls the narrative while running traces exist and stops when none remain', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionNarrative: () => jsonResponse(RUNNING_SESSION_NARRATIVE),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    expect(await screen.findByRole('link', { name: 'Alpha Narrative' })).toBeInTheDocument();
    await waitFor(() => {
      expect(getSessionNarrativeRequests()).toHaveLength(1);
    });

    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });
    await waitFor(() => {
      expect(getSessionNarrativeRequests()).toHaveLength(2);
    });
  }, 10_000);

  it('supports compare selection from the Timeline view', async () => {
    const user = userEvent.setup();
    const baselineTrace = {
      ...TRACE_ONE,
      id: '323e4567-e89b-12d3-a456-426614174000',
      session_id: SESSION_ID,
      name: 'Checkout Compare Trace',
      status: 'FAILED' as const,
    };
    const candidateTrace = {
      ...TRACE_ONE,
      id: '323e4567-e89b-12d3-a456-426614174001',
      session_id: SESSION_ID,
      name: 'Alpha Compare Trace',
      status: 'COMPLETED' as const,
    };
    fetchMock.mockImplementation(
      buildFetchHandler({
        list: () => jsonResponse({ traces: [baselineTrace, candidateTrace], total: 2 }),
      })
    );

    const { router } = renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    await screen.findByRole('heading', { name: 'Checkout Session' });
    await user.click(screen.getByRole('tab', { name: 'Timeline' }));
    expect(await screen.findByRole('link', { name: 'Checkout Compare Trace' })).toBeInTheDocument();

    const table = screen.getByRole('table');
    const baselineRow = within(table).getByRole('link', { name: 'Checkout Compare Trace' }).closest('tr');
    const candidateRow = within(table).getByRole('link', { name: 'Alpha Compare Trace' }).closest('tr');
    if (!baselineRow || !candidateRow) {
      throw new Error('Expected compare rows');
    }

    await user.click(within(baselineRow).getByRole('button', { name: 'Base' }));
    await user.click(within(candidateRow).getByRole('button', { name: 'Cand' }));

    await waitFor(() => {
      expect(router.state.location.search).toContain(`baseline_trace_id=${baselineTrace.id}`);
      expect(router.state.location.search).toContain(`candidate_trace_id=${candidateTrace.id}`);
    });
  });

  it('strips malformed compare params while preserving valid table params', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes([
      `/sessions/${SESSION_ID}?baseline_trace_id=bad&candidate_trace_id=also-bad&limit=50`,
    ]);

    expect(await screen.findByRole('heading', { name: 'Checkout Session' })).toBeInTheDocument();
    await waitFor(() => {
      expect(router.state.location.search).toBe('?limit=50');
    });
  });
});

describe('SessionDetailPage load states', () => {
  const PROJECT_ID = '11111111-1111-4111-8111-111111111111';
  const UNKNOWN_SESSION_ID = '99999999-9999-4999-8999-999999999999';

  it('shows a not-found state that links back to Sessions in the same project', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionDetail: () => jsonResponse({ code: 'not_found', message: 'Session not found' }, 404),
      })
    );

    renderTraceRoutes([`/sessions/${UNKNOWN_SESSION_ID}?project_id=${PROJECT_ID}`]);

    expect(await screen.findByRole('heading', { name: 'Session not found' })).toBeInTheDocument();
    expect(
      screen.getByText('This session does not exist in this project, or it was removed.')
    ).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Go to Sessions' })).toHaveAttribute(
      'href',
      `/sessions?project_id=${PROJECT_ID}`
    );
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(document.title).toBe('Session · Continua');
  });

  it('shows the not-found state for an id that is not a UUID', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionDetail: () =>
          new Response(
            "Invalid format for parameter id: error unmarshaling 'not-a-uuid' text as *uuid.UUID\n",
            { status: 400, headers: { 'Content-Type': 'text/plain; charset=utf-8' } }
          ),
      })
    );

    renderTraceRoutes(['/sessions/not-a-uuid']);

    expect(await screen.findByRole('heading', { name: 'Session not found' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Go to Sessions' })).toHaveAttribute(
      'href',
      '/sessions'
    );
    expect(screen.queryByText(/Unknown error/)).not.toBeInTheDocument();
  });

  it('shows a load error with Retry, and Retry loads the session', async () => {
    const user = userEvent.setup();
    let failing = true;
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionDetail: () =>
          failing
            ? jsonResponse({ code: 'internal_error', message: 'Database unavailable' }, 500)
            : jsonResponse(SESSION_ONE),
      })
    );

    renderTraceRoutes([`/sessions/${SESSION_ID}`]);

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('Error loading session: Database unavailable');

    failing = false;
    await user.click(within(alert).getByRole('button', { name: 'Retry' }));

    expect(await screen.findByRole('heading', { name: 'Checkout Session' })).toBeInTheDocument();
    expect(screen.queryByText(/Error loading session/)).not.toBeInTheDocument();
  });

  it('keeps a loaded session when a later refetch fails', async () => {
    let failing = false;
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionDetail: () =>
          failing
            ? jsonResponse({ code: 'not_found', message: 'Session not found' }, 404)
            : jsonResponse(SESSION_ONE),
      })
    );

    const { queryClient } = renderTraceRoutes([`/sessions/${SESSION_ID}`]);
    expect(await screen.findByRole('heading', { name: 'Checkout Session' })).toBeInTheDocument();

    failing = true;
    await act(() => queryClient.refetchQueries({ queryKey: ['session', SESSION_ID] }));

    expect(screen.getByRole('heading', { name: 'Checkout Session' })).toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Session not found' })).not.toBeInTheDocument();
  });
});
