import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  type Span,
  type SpanPayload,
  type TimelineEvent,
  type TraceDetail,
} from '../api/client';
import { setMatchMediaMatches } from '../test/matchMedia';
import { downloadJsonFile } from '../utils/downloadJson';
import { getReasonExplanation } from '../utils/retrySafety';
import { SELECT_STEP_HINT } from './traceDetail/TraceInspector';
import {
  RUNNING_SPANS_REFRESH_INTERVAL_MS,
  TIMELINE_POLL_INTERVAL_MS,
} from './useTraceTimeline';
import {
  SESSION_ID,
  TRACE_DETAIL,
  TRACE_ONE,
  buildFetchHandler,
  createDeferredResponse,
  createSpan,
  createSpanChain,
  createTimelineEvent,
  getRequests,
  jsonResponse,
  mockClipboard,
  readRequestUrl,
  renderTraceRoutes,
  resetTestEntityCounter,
} from './testUtils';

vi.mock('../utils/downloadJson', () => ({
  downloadJsonFile: vi.fn(),
}));

let fetchMock: ReturnType<typeof vi.fn>;

function getTraceDetailRequests(): URL[] {
  return getRequests(fetchMock, `/api/traces/${TRACE_ONE.id}`);
}

function countRequests(pattern: RegExp, withParam?: string): number {
  return fetchMock.mock.calls.filter(([input]) => {
    const url = new URL(readRequestUrl(input), 'http://localhost');
    return pattern.test(url.pathname) && (!withParam || url.searchParams.has(withParam));
  }).length;
}

function countSpanRequests(): number {
  return countRequests(/^\/api\/traces\/[^/]+\/spans$/);
}

function getSpanPayloadRequests(): URL[] {
  return fetchMock.mock.calls
    .map(([input]) => new URL(readRequestUrl(input), 'http://localhost'))
    .filter((url) => url.pathname.endsWith('/payload'));
}

/** Serves span payloads by span UUID, as GET /spans/{span_uuid}/payload does. */
function payloadsBySpanUuid(payloads: Record<string, SpanPayload>) {
  return (url: URL) => jsonResponse(payloads[url.pathname.split('/')[5]] ?? {});
}

function createEngineTraceDetail(
  overrides: Partial<TraceDetail> = {}
): TraceDetail {
  return {
    ...TRACE_DETAIL,
    status: 'RUNNING',
    ended_at: undefined,
    error_count: 0,
    engine: {
      run_id: '123e4567-e89b-12d3-a456-426614174103',
      instance_key: 'instance-1',
      definition_name: 'checkout',
      definition_version: 'v1',
      projection_state: 'summary_only',
      status: 'WAITING',
      created_at: '2026-03-14T10:00:00.000Z',
      updated_at: '2026-03-14T10:00:05.000Z',
      pending_work: {
        pending_activity_tasks: 1,
        pending_inbox_items: 2,
      },
      wait_state: {
        kind: 'signal',
        signal_name: 'approval',
      },
    },
    ...overrides,
  };
}

/** support_agent.run → plan, then refund.create failing twice. */
function createFailedRefundSpans() {
  const at = (seconds: string) => `2026-03-14T10:00:${seconds}Z`;
  const refundError = 'StripeError: charge_already_refunded';
  return [
    createSpan({
      span_id: 'root',
      name: 'support_agent.run',
      kind: 'AGENT',
      status: 'FAILED',
      started_at: at('00.000'),
      ended_at: at('05.000'),
    }),
    createSpan({
      span_id: 'plan',
      name: 'plan',
      kind: 'LLM',
      parent_span_id: 'root',
      model: 'claude-sonnet',
      started_at: at('01.000'),
      ended_at: at('02.000'),
    }),
    createSpan({
      span_id: 'refund-1',
      name: 'refund.create',
      kind: 'TOOL',
      parent_span_id: 'root',
      status: 'FAILED',
      error_message: refundError,
      started_at: at('02.000'),
      ended_at: at('02.500'),
    }),
    createSpan({
      span_id: 'refund-2',
      name: 'refund.create',
      kind: 'TOOL',
      parent_span_id: 'root',
      status: 'FAILED',
      error_message: refundError,
      started_at: at('03.000'),
      ended_at: at('03.500'),
    }),
  ];
}

function createPendingWorkResponse() {
  return {
    run_id: '123e4567-e89b-12d3-a456-426614174103',
    current_wait: {
      kind: 'signal',
      signal_name: 'approval',
    },
    activities: [
      {
        task_id: 'task-1',
        activity_key: 'charge-card',
        activity_type: 'payments.charge',
        status: 'scheduled',
        available_at: '2026-03-14T10:01:00.000Z',
        attempt_count: 2,
      },
    ],
    timers: [
      {
        inbox_id: 'timer-1',
        timer_key: 'approval-timeout',
        status: 'scheduled',
        available_at: '2026-03-14T10:02:00.000Z',
      },
    ],
    signals: [
      {
        inbox_id: 'signal-1',
        signal_name: 'manual_override',
        status: 'queued',
        available_at: '2026-03-14T10:03:00.000Z',
      },
    ],
    pending_activity_tasks: 1,
    pending_inbox_items: 2,
  };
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
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
  Object.defineProperty(window.navigator, 'clipboard', {
    configurable: true,
    value: undefined,
  });
});

describe('TraceDetailPage', () => {
  it('renders the debugger-kit trace header, waterfall workspace, and inspector', async () => {
    const rootSpan = createSpan({ span_id: 'root', name: 'Root span', has_input: true });
    const childSpan = createSpan({
      span_id: 'child',
      name: 'Child span',
      parent_span_id: 'root',
      has_output: true,
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [rootSpan, childSpan] }),
        spanPayload: payloadsBySpanUuid({
          [rootSpan.id]: { input: { cart_id: 'cart_123' } },
          [childSpan.id]: { output: { ok: true } },
        }),
        timeline: () =>
          jsonResponse({
            events: [
              createTimelineEvent({
                id: 'event-child',
                span_id: 'child',
                span_name: 'Child span',
                event_type: 'effect',
                message: 'Called checkout tool',
              }),
            ],
            trace_status: 'COMPLETED',
            has_more: false,
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    expect(await screen.findByRole('heading', { name: 'Checkout Trace' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Replay' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Export JSON' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Trace Context' })).toBeInTheDocument();
    expect(screen.getByRole('region', { name: 'Execution steps' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Focus slow steps/ })).toBeInTheDocument();
    const header = screen.getByRole('heading', { name: 'Checkout Trace' }).closest('header') as HTMLElement;
    expect(within(header).getByText('Tokens').nextElementSibling).toHaveTextContent('200');
    expect(within(header).getByText('Cost').nextElementSibling).toHaveTextContent('$0.12');
    expect(within(header).getByText('User').nextElementSibling).toHaveTextContent('user-123');
    expect(within(header).getByText('external-trace-checkout')).toBeInTheDocument();
    expect(screen.queryByText('Usage not verified')).not.toBeInTheDocument();
    expect(screen.getByText(SELECT_STEP_HINT)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Select step Root span' })).toBeInTheDocument();
    expect(await screen.findByRole('button', { name: 'Select step Child span' })).toBeInTheDocument();
    expect(getSpanPayloadRequests()).toHaveLength(0);

    await userEvent.click(screen.getByRole('button', { name: 'Select step Child span' }));
    expect(screen.getByRole('heading', { name: 'Child span' })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Payload' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByText('No input payload was recorded for this step.')).toBeInTheDocument();
    expect(await screen.findByText('ok')).toBeInTheDocument();
    expect(getSpanPayloadRequests().map((url) => url.pathname)).toEqual([
      `/api/traces/${TRACE_ONE.id}/spans/${childSpan.id}/payload`,
    ]);
    await userEvent.click(screen.getByRole('button', { name: 'Raw JSON' }));
    expect(screen.getByRole('button', { name: 'Raw JSON' })).toHaveAttribute('aria-pressed', 'true');

    const sectionTabs = screen.getByRole('tablist', { name: 'Trace detail sections' });
    await userEvent.click(within(sectionTabs).getByRole('tab', { name: /Events/i }));
    expect(screen.getAllByRole('heading', { name: 'Timeline' }).length).toBeGreaterThan(0);
    expect(within(sectionTabs).getByRole('tab', { name: /Events/i })).toHaveAttribute(
      'aria-selected',
      'true'
    );

    await userEvent.click(screen.getByRole('button', { name: 'Logs and errors' }));
    expect(screen.getByText(/Explicit logs, errors, exceptions/i)).toBeInTheDocument();
    expect(screen.getByText('Called checkout tool')).toBeInTheDocument();

    await userEvent.click(within(sectionTabs).getByRole('tab', { name: /Metrics/i }));
    expect(screen.getByRole('heading', { name: 'Metrics' })).toBeInTheDocument();
    expect(screen.getByText('Latency by span')).toBeInTheDocument();
    expect(screen.getByText('Span signals')).toBeInTheDocument();

    expect(within(sectionTabs).queryByRole('tab', { name: 'Replay' })).not.toBeInTheDocument();

    await userEvent.click(within(sectionTabs).getByRole('tab', { name: 'Execution' }));
    expect(screen.getByRole('region', { name: 'Execution steps' })).toBeInTheDocument();
  });

  it.each([
    ['an empty', 'desktop', '', true],
    ['an empty', 'narrow', '', false],
    ['a white-space-only', 'desktop', '   ', true],
    ['a white-space-only', 'narrow', '   ', false],
  ])('titles a trace with %s name "Unnamed trace" in the %s layout', async (_kind, _layout, name, wide) => {
    setMatchMediaMatches(wide);
    fetchMock.mockImplementation(
      buildFetchHandler({ detail: () => jsonResponse({ ...TRACE_DETAIL, name }) })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const heading = await screen.findByRole('heading', { level: 1, name: 'Unnamed trace' });
    expect(heading).toHaveTextContent(/^Unnamed trace$/);
    expect(within(heading).getByText('Unnamed trace')).toHaveClass('text-fg-3');
  });

  it('links a session with a white-space-only external ID as "Unnamed session" (#674)', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse({ ...TRACE_DETAIL, session_external_id: '   ' }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const link = await screen.findByRole('link', { name: 'Open session Unnamed session' });
    expect(link).toHaveAttribute('href', `/sessions/${SESSION_ID}`);
    expect(within(link).getByText('Unnamed session')).toHaveClass('text-fg-3');
  });

  it.each([
    ['an empty', ''],
    ['a white-space-only', '   '],
  ])('labels a failed step with %s name "Unnamed step" (#674)', async (_kind, name) => {
    const spans = createFailedRefundSpans().map((span) =>
      span.name === 'refund.create' ? { ...span, name } : span
    );
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans }),
        timeline: () => jsonResponse({ events: [], trace_status: 'FAILED', has_more: false }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    // A failed trace opens on its failing step.
    const heading = await screen.findByRole('heading', { level: 2, name: 'Unnamed step' });
    expect(within(heading).getByText('Unnamed step')).toHaveClass('text-fg-3');
    const steps = screen.getByRole('region', { name: 'Execution steps' });
    expect(within(steps).getAllByRole('button', { name: 'Select step Unnamed step' })).toHaveLength(2);
    const banner = screen.getByRole('region', { name: 'Failure' });
    expect(banner).toHaveTextContent('Unnamed step → StripeError: charge_already_refunded · 2 attempts');
    expect(within(banner).getByText('Unnamed step')).toHaveClass('text-fg-3');
  });

  it('opens a trace whose steps nest 10,000 levels deep (#320)', async () => {
    const spans = createSpanChain(10_000);
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans }),
        timeline: () => jsonResponse({ events: [], trace_status: 'COMPLETED', has_more: false }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    expect(await screen.findByRole('heading', { name: 'Checkout Trace' })).toBeInTheDocument();
    expect(
      await screen.findByRole('button', { name: `Select step ${spans[0].name}` })
    ).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  }, 30_000);

  it('opens a failed trace on the failing step under a failure banner, on its Events tab', async () => {
    const user = userEvent.setup();
    const spans = createFailedRefundSpans();
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans }),
        timeline: () =>
          jsonResponse({
            events: [
              createTimelineEvent({
                span_id: 'refund-1',
                span_name: 'refund.create',
                event_type: 'exception',
                level: 'error',
                message: 'Stripe refused the refund',
              }),
            ],
            trace_status: 'FAILED',
            has_more: false,
          }),
      })
    );

    const { router } = renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const banner = await screen.findByRole('region', { name: 'Failure' });
    expect(banner).toHaveTextContent('Failed at step 3 of 4');
    // Retry safety shows once the events have loaded.
    await waitFor(() =>
      expect(banner).toHaveTextContent(
        'refund.create → StripeError: charge_already_refunded · 2 attempts · retry safety unknown'
      )
    );
    const header = screen.getByRole('heading', { name: 'Checkout Trace' }).closest('header') as HTMLElement;
    expect(within(header).getByText('Steps').nextElementSibling).toHaveTextContent('4 · 3 failed');
    expect(within(header).getByText('Models').nextElementSibling).toHaveTextContent('claude-sonnet');

    expect(await screen.findByRole('heading', { level: 2, name: 'refund.create' })).toBeInTheDocument();
    const inspector = screen.getByRole('complementary', { name: 'Inspector' });
    expect(within(inspector).getByRole('tab', { name: 'Events 1' })).toHaveAttribute(
      'aria-selected',
      'true'
    );
    expect(within(inspector).getByText('Stripe refused the refund')).toBeInTheDocument();

    await user.click(within(inspector).getByRole('tab', { name: 'Error' }));
    expect(screen.getByText(getReasonExplanation('no_effect_events'))).toBeInTheDocument();
    expect(screen.getByText(/This step ran 2 times/)).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Select step plan' }));
    await waitFor(() => expect(router.state.location.search).toContain('span=plan'));
    await user.click(within(banner).getByRole('button', { name: 'Jump to failure' }));
    await waitFor(() => expect(router.state.location.search).toContain('span=refund-1'));
  });

  it('filters steps to errors or a span kind and shows them as a tree', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: createFailedRefundSpans() }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    expect(await screen.findByRole('button', { name: 'Select step plan' })).toBeInTheDocument();
    const errorsOnly = screen.getByRole('button', { name: 'Errors only 3' });
    await user.click(errorsOnly);
    expect(errorsOnly).toHaveAttribute('aria-pressed', 'true');
    expect(screen.queryByRole('button', { name: 'Select step plan' })).not.toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: 'Select step refund.create' })).toHaveLength(2);
    expect(screen.getByText(/3 of 4 steps/)).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Show all' }));
    const kinds = screen.getByRole('group', { name: 'Step kinds' });
    await user.click(within(kinds).getByRole('button', { name: 'LLM' }));
    expect(screen.getByRole('button', { name: 'Select step plan' })).toBeInTheDocument();
    // The auto-selected failed step stays visible; its retry does not.
    const refundRows = screen.getAllByRole('button', { name: 'Select step refund.create' });
    expect(refundRows).toHaveLength(1);
    expect(refundRows[0]).toHaveAttribute('aria-current', 'true');

    await user.click(screen.getByRole('button', { name: 'Tree' }));
    const tree = screen.getByRole('list', { name: 'Span tree' });
    expect(within(tree).getByRole('button', { name: 'Select span plan' })).toBeInTheDocument();
    expect(within(tree).getByRole('button', { name: 'Select span support_agent.run' })).toBeInTheDocument();
  });

  it('keeps the execution view and filters in the URL', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: createFailedRefundSpans() }),
      })
    );

    const { router } = renderTraceRoutes([`/traces/${TRACE_ONE.id}?span=plan&view=tree&errors=1`]);

    const tree = await screen.findByRole('list', { name: 'Span tree' });
    expect(screen.getByRole('button', { name: 'Errors only 3' })).toHaveAttribute('aria-pressed', 'true');
    expect(within(tree).getAllByRole('button', { name: 'Select span refund.create' })).toHaveLength(2);

    await user.click(screen.getByRole('button', { name: 'Errors only 3' }));
    await user.click(within(screen.getByRole('group', { name: 'Step kinds' })).getByRole('button', { name: 'LLM' }));
    await user.click(screen.getByRole('button', { name: 'Waterfall' }));

    const search = new URLSearchParams(router.state.location.search);
    expect(search.get('span')).toBe('plan');
    expect(search.get('kinds')).toBe('LLM');
    expect(search.has('errors')).toBe(false);
    expect(search.has('view')).toBe(false);
    expect(router.state.historyAction).toBe('REPLACE');
  });

  it('shows a chat payload as messages by role', async () => {
    const span = createSpan({ span_id: 'llm', name: 'classify', kind: 'LLM', has_input: true });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [span] }),
        spanPayload: () =>
          jsonResponse({
            input: {
              messages: [
                { role: 'system', content: 'Classify the message.' },
                { role: 'user', content: 'I was charged twice.' },
              ],
            },
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}?span=llm`]);

    const messages = await screen.findByRole('list', { name: 'Messages' });
    expect(within(messages).getByText('system')).toBeInTheDocument();
    expect(within(messages).getByText('I was charged twice.')).toBeInTheDocument();
  });

  describe('long trace request and result', () => {
    const longDetail: TraceDetail = {
      ...TRACE_DETAIL,
      status: 'COMPLETED',
      input: {
        blob: 'The customer asked for a refund on order 1042 after the second charge.\n'
          .repeat(1_000)
          .slice(0, 65_536),
      },
      output: { rows: Array.from({ length: 2_000 }, (_, index) => ({ id: index, name: `row ${index}` })) },
    };

    // jsdom has no layout: text over 1,000 characters is taller than the clamp.
    beforeEach(() => {
      vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockImplementation(function (this: Element) {
        return (this.textContent?.length ?? 0) > 1_000 ? 5_000 : 100;
      });
      vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(160);
    });

    function clampedRegion(button: HTMLElement): HTMLElement {
      return document.getElementById(button.getAttribute('aria-controls') ?? '') as HTMLElement;
    }

    it('clamps a long request and result and shows all of a value on request', async () => {
      const user = userEvent.setup();
      fetchMock.mockImplementation(buildFetchHandler({ detail: () => jsonResponse(longDetail) }));

      renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

      const inspector = await screen.findByRole('complementary', { name: 'Inspector' });
      const showRequest = await within(inspector).findByRole('button', {
        name: 'Show all of the trace request',
      });
      const showResult = within(inspector).getByRole('button', { name: 'Show all of the result' });
      expect(showRequest).toHaveAttribute('aria-expanded', 'false');
      expect(showResult).toHaveAttribute('aria-expanded', 'false');
      expect(clampedRegion(showRequest)).toHaveClass('max-h-40', 'overflow-hidden');
      const requestEdge = within(clampedRegion(showRequest)).getByTestId('clamp-edge');
      expect(requestEdge).toHaveAttribute('aria-hidden', 'true');
      expect(requestEdge).toHaveClass('pointer-events-none');
      expect(clampedRegion(showRequest)).toHaveTextContent('blob');
      expect(clampedRegion(showResult)).toHaveTextContent('rows[0].name');
      expect(within(inspector).getByText('Trace ID')).toBeInTheDocument();

      await user.click(showRequest);
      expect(showRequest).toHaveAttribute('aria-expanded', 'true');
      expect(showRequest).toHaveAccessibleName('Show less of the trace request');
      expect(clampedRegion(showRequest)).not.toHaveClass('max-h-40');
      expect(within(clampedRegion(showRequest)).queryByTestId('clamp-edge')).not.toBeInTheDocument();
      expect(clampedRegion(showResult)).toHaveClass('max-h-40');

      showRequest.focus();
      await user.keyboard('{Enter}');
      expect(showRequest).toHaveAttribute('aria-expanded', 'false');
      expect(showRequest).toHaveAccessibleName('Show all of the trace request');
      expect(clampedRegion(showRequest)).toHaveClass('max-h-40');
      expect(within(clampedRegion(showRequest)).getByTestId('clamp-edge')).toBeInTheDocument();
    });

    it('shows a short request and result with no clamp control', async () => {
      fetchMock.mockImplementation(buildFetchHandler());

      renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

      const inspector = await screen.findByRole('complementary', { name: 'Inspector' });
      expect(await within(inspector).findByText('hello')).toBeInTheDocument();
      expect(within(inspector).getByText('world')).toBeInTheDocument();
      expect(within(inspector).queryByRole('button', { name: /^Show (all|less)/ })).not.toBeInTheDocument();
      expect(within(inspector).queryByTestId('clamp-edge')).not.toBeInTheDocument();
    });

    it('clamps a long input of a selected step', async () => {
      const span = createSpan({ span_id: 'big', name: 'big step', has_input: true, has_output: true });
      fetchMock.mockImplementation(
        buildFetchHandler({
          spans: () => jsonResponse({ spans: [span] }),
          spanPayload: () =>
            jsonResponse({ input: longDetail.input, output: { answer: 'short' } }),
        })
      );

      renderTraceRoutes([`/traces/${TRACE_ONE.id}?span=big`]);

      const showInput = await screen.findByRole('button', { name: 'Show all of the input' });
      expect(showInput).toHaveAttribute('aria-expanded', 'false');
      expect(screen.getByText('short')).toBeInTheDocument();
      expect(screen.queryByRole('button', { name: 'Show all of the output' })).not.toBeInTheDocument();
    });
  });

  it('shows truncation metadata inside the active span inspector', async () => {
    const truncatedSpan = createSpan({
      span_id: 'truncated',
      name: 'Truncated payload span',
      has_input: true,
      input_truncated: true,
      input_original_size_bytes: 70_000,
      input_truncation_reason: 'max_bytes_exceeded',
      has_output: true,
      output_truncated: true,
      output_original_size_bytes: 80_000,
      output_truncation_reason: 'max_bytes_exceeded',
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [truncatedSpan] }),
        spanPayload: () =>
          jsonResponse({ input: { prompt: 'shortened' }, output: { answer: 'shortened' } }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}?span=truncated`]);

    expect(await screen.findByRole('heading', { name: 'Truncated payload span' })).toBeInTheDocument();
    expect(await screen.findByText('Input payload was truncated before storage.')).toBeInTheDocument();
    expect(screen.getByText('Output payload was truncated before storage.')).toBeInTheDocument();
  });

  it('shows truncation metadata for a truncated trace request and result', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () =>
          jsonResponse({
            ...TRACE_DETAIL,
            input_truncated: true,
            input_original_size_bytes: 70_000,
            input_truncation_reason: 'size_limit',
            output_truncated: false,
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    expect(await screen.findByText('Trace request was truncated before storage.')).toBeInTheDocument();
    expect(screen.getByText(/Reason: size limit/)).toBeInTheDocument();
    expect(screen.queryByText('Result was truncated before storage.')).not.toBeInTheDocument();
  });

  it('exposes the replay preview only when the explicit feature flag is enabled', async () => {
    vi.stubEnv('VITE_CONTINUA_REPLAY_PREVIEW', '1');
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    expect(await screen.findByRole('heading', { name: 'Checkout Trace' })).toBeInTheDocument();
    const sectionTabs = screen.getByRole('tablist', { name: 'Trace detail sections' });
    expect(within(sectionTabs).getByRole('tab', { name: 'Replay' })).toBeInTheDocument();

    await userEvent.click(within(sectionTabs).getByRole('tab', { name: 'Replay' }));
    expect(screen.getByText('Replay is coming soon')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Run replay' })).toBeDisabled();
    expect(screen.getByText('Replay source')).toBeInTheDocument();
    expect(screen.getByText('Determinism overrides')).toBeInTheDocument();
  });

  it('selects a span from ?span= and keeps URL-backed selection synchronized', async () => {
    const user = userEvent.setup();
    const rootSpan = createSpan({ span_id: 'root', name: 'Root span' });
    const childSpan = createSpan({
      span_id: 'child',
      name: 'Child span',
      parent_span_id: 'root',
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [rootSpan, childSpan] }),
      })
    );

    const { router } = renderTraceRoutes([`/traces/${TRACE_ONE.id}?span=child&debug=1`]);

    expect(await screen.findByRole('heading', { name: 'Child span' })).toBeInTheDocument();
    expect(router.state.location.search).toContain('span=child');

    await user.click(screen.getByRole('button', { name: 'Select step Root span' }));
    await waitFor(() => {
      expect(router.state.location.search).toContain('span=root');
      expect(router.state.location.search).toContain('debug=1');
    });
    expect(screen.getByRole('heading', { name: 'Root span' })).toBeInTheDocument();
  });

  it('keeps the back destination after a span is selected', async () => {
    const user = userEvent.setup();
    const rootSpan = createSpan({ span_id: 'root', name: 'Root span' });
    const childSpan = createSpan({
      span_id: 'child',
      name: 'Child span',
      parent_span_id: 'root',
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [rootSpan, childSpan] }),
      })
    );
    const returnTo = `/sessions/${SESSION_ID}?project_id=p1`;

    const { router } = renderTraceRoutes([
      { pathname: `/traces/${TRACE_ONE.id}`, state: { returnTo } },
    ]);

    await user.click(await screen.findByRole('button', { name: 'Select step Child span' }));
    await waitFor(() => {
      expect(router.state.location.search).toContain('span=child');
    });
    expect(screen.getByRole('link', { name: '← Session' })).toHaveAttribute('href', returnTo);
  });

  it("shows a state diff for the selected step's state_change events", async () => {
    const user = userEvent.setup();
    const span = createSpan({ span_id: 'planner', name: 'Planner' });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [span] }),
        timeline: () =>
          jsonResponse({
            events: [
              createTimelineEvent({
                span_id: 'planner',
                span_name: 'Planner',
                event_type: 'state_change',
                payload: { key: 'status', old_value: 'draft', new_value: 'ready' },
              }),
            ],
            trace_status: 'COMPLETED',
            has_more: false,
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}?span=planner`]);

    await user.click(await screen.findByRole('tab', { name: 'State diff 1' }));
    const stateSection = screen.getByRole('heading', { name: 'State' }).closest('section') as HTMLElement;
    expect(within(stateSection).getByText('status')).toBeInTheDocument();
    expect(within(stateSection).getByText('draft')).toBeInTheDocument();
    expect(within(stateSection).getByText('ready')).toBeInTheDocument();
  });

  it('clears an invalid ?span= once spans load and does not treat it as selected', async () => {
    const span = createSpan({ span_id: 'real', name: 'Real span' });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [span] }),
      })
    );

    const { router } = renderTraceRoutes([
      `/traces/${TRACE_ONE.id}?span=ghost&debug=1`,
    ]);

    // span data renders...
    expect(
      await screen.findByRole('button', { name: 'Select step Real span' })
    ).toBeInTheDocument();

    // ...and the invalid param is stripped while unrelated params survive.
    await waitFor(() => {
      expect(router.state.location.search).not.toContain('span=ghost');
    });
    expect(router.state.location.search).toContain('debug=1');

    // the phantom span is not selected: inspector shows the empty prompt
    expect(screen.getByText(SELECT_STEP_HINT)).toBeInTheDocument();
  });

  it('copies the effective trace URL and exports trace JSON', async () => {
    const user = userEvent.setup();
    const writeText = mockClipboard();
    const span = createSpan({ span_id: 'copy-span', name: 'Copy span' });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [span] }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}?debug=1`]);

    expect(await screen.findByRole('button', { name: 'Select step Copy span' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Select step Copy span' }));
    await user.click(screen.getByRole('button', { name: 'Copy Trace URL' }));

    expect(writeText).toHaveBeenCalledWith(
      expect.stringContaining(`/traces/${TRACE_ONE.id}?debug=1&span=copy-span`)
    );

    await user.click(screen.getByRole('button', { name: 'Export JSON' }));
    expect(downloadJsonFile).toHaveBeenCalledWith(
      `continua-trace-${TRACE_ONE.id}.json`,
      expect.objectContaining({
        trace: expect.objectContaining({ id: TRACE_ONE.id }),
        spans: [expect.objectContaining({ span_id: 'copy-span' })],
        selected_span_id: 'copy-span',
      })
    );
  });

  it('opens the trace context drawer with copyable identity and session links', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    expect(await screen.findByRole('heading', { name: 'Checkout Trace' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Trace Context' }));

    const dialog = await screen.findByRole('dialog', { name: 'Trace context' });
    expect(within(dialog).getByText('Trace Context')).toBeInTheDocument();
    expect(within(dialog).getByText('External Trace ID')).toBeInTheDocument();
    expect(within(dialog).getByRole('link', { name: /conv-checkout-123/i })).toHaveAttribute(
      'href',
      `/sessions/${SESSION_ID}`
    );
    expect(screen.getByRole('button', { name: 'Trace Context' })).toHaveAttribute(
      'aria-expanded',
      'true'
    );
  });

  it.each([
    ['drawer', true],
    ['sheet', false],
  ])('gives the focus back to its button when the trace context %s closes', async (_name, wide) => {
    setMatchMediaMatches(wide);
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());
    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);
    const opener = await screen.findByRole('button', { name: 'Trace Context' });

    await user.click(opener);
    expect(screen.getByRole('dialog', { name: 'Trace context' })).toHaveFocus();
    await user.keyboard('{Escape}');

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(opener).toHaveFocus();
  });

  it('shows an unavailable end and duration for a completed trace without an end time', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse({ ...TRACE_DETAIL, status: 'COMPLETED', ended_at: undefined }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const heading = await screen.findByRole('heading', { name: 'Checkout Trace' });
    expect(
      within(heading.closest('header') as HTMLElement).getByTitle(
        'No end time recorded, so the duration is unavailable.'
      )
    ).toHaveTextContent('No end time');
    const inspector = screen.getByRole('complementary', { name: 'Inspector' });
    expect(within(inspector).queryByText('Still running')).not.toBeInTheDocument();
    expect(within(inspector).getByText('Ended').nextElementSibling).toHaveTextContent('—');
  });

  it('shows an unavailable metrics duration for a completed trace without an end time', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse({ ...TRACE_DETAIL, status: 'COMPLETED', ended_at: undefined }),
        spans: () => jsonResponse({ spans: [createSpan({ latency_ms: 1500 })] }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const sectionTabs = await screen.findByRole('tablist', { name: 'Trace detail sections' });
    await userEvent.click(within(sectionTabs).getByRole('tab', { name: /Metrics/i }));
    const metrics = screen.getByRole('tabpanel');
    const durationCard = within(metrics).getByText('Duration').closest('div')!.parentElement as HTMLElement;
    expect(within(durationCard).queryByText('Trace still running')).not.toBeInTheDocument();
    expect(within(durationCard).queryByText('1.50s')).not.toBeInTheDocument();
    expect(within(durationCard).getByText('No end time recorded')).toBeInTheDocument();
  });

  it('derives metrics latency from span timestamps when latency_ms is not recorded', async () => {
    const derivedSpan = (name: string, endedAt: string) => ({
      ...createSpan({ name, started_at: '2026-03-14T10:00:00.000Z', ended_at: endedAt }),
      latency_ms: undefined,
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () =>
          jsonResponse({
            spans: [
              derivedSpan('Plan', '2026-03-14T10:00:02.000Z'),
              derivedSpan('Act', '2026-03-14T10:00:07.000Z'),
            ],
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const sectionTabs = await screen.findByRole('tablist', { name: 'Trace detail sections' });
    await userEvent.click(within(sectionTabs).getByRole('tab', { name: /Metrics/i }));
    expect(await screen.findByText('9.00s span time')).toBeInTheDocument();
    const signals = screen.getByText('Avg span latency').parentElement as HTMLElement;
    expect(within(signals).getByText('4.50s')).toBeInTheDocument();
  });

  it('bounds the timeline of a completed trace without an end time by its last recorded activity', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse({ ...TRACE_DETAIL, status: 'COMPLETED', ended_at: undefined }),
        timeline: () =>
          jsonResponse({
            events: [createTimelineEvent({ timestamp: '2026-03-14T10:00:03.000Z' })],
            trace_status: 'COMPLETED',
            has_more: false,
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const sectionTabs = await screen.findByRole('tablist', { name: 'Trace detail sections' });
    await userEvent.click(within(sectionTabs).getByRole('tab', { name: /Events/i }));
    expect(await screen.findByText('3.00s · last activity')).toHaveAttribute(
      'title',
      'No end time recorded. The range ends at the last recorded span or event.'
    );
  });

  it('renders engine projection, wait summary, tabs, and control actions', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse(createEngineTraceDetail()),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    expect((await screen.findAllByText('checkout')).length).toBeGreaterThan(0);
    await user.click(screen.getByRole('tab', { name: 'Engine' }));

    expect(screen.getByRole('tab', { name: 'Overview 0' })).toHaveAttribute(
      'aria-selected',
      'true'
    );
    expect(screen.getByRole('tab', { name: 'Pending 0' })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Engine history 0' })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Result 0' })).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Summary retained' })).toBeInTheDocument();
    expect(screen.getByText('Waiting on signal')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Signal' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Suspend' })).toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: 'Signal' })).toHaveLength(1);

    await user.click(screen.getByRole('tab', { name: 'Pending 0' }));
    expect(screen.getAllByRole('button', { name: 'Signal' })).toHaveLength(1);
  });

  it('shows the pinned definition version in the engine run header', async () => {
    const user = userEvent.setup();
    const base = createEngineTraceDetail();
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () =>
          jsonResponse(
            createEngineTraceDetail({
              engine: {
                ...base.engine!,
                definition_version: 'v3',
              },
            })
          ),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await user.click(await screen.findByRole('tab', { name: 'Engine' }));
    const runHeader = screen.getByRole('region', { name: 'Engine run' });
    expect(within(runHeader).getByText(base.engine!.run_id)).toBeInTheDocument();
    expect(within(runHeader).getByText('v3')).toBeInTheDocument();
  });

  it('renders workflow.version_marker history events legibly', async () => {
    const user = userEvent.setup();
    const detail = createEngineTraceDetail();
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse(detail),
        engineHistory: () =>
          jsonResponse({
            events: [
              {
                id: 1,
                sequence_no: 1,
                event_type: 'workflow.version_marker',
                payload: { change_id: 'new-pricing', version: 2 },
                created_at: '2026-03-14T10:00:01.000Z',
              },
            ],
            has_more: false,
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await user.click(await screen.findByRole('tab', { name: 'Engine' }));
    await user.click(await screen.findByRole('tab', { name: 'Engine history 1' }));

    const eventType = await screen.findByText('workflow.version_marker');
    const historyRow = eventType.closest('.grid');
    expect(historyRow).not.toBeNull();
    const payloadInspector = within(historyRow as HTMLElement)
      .getByRole('button', { name: 'Collapse payload' })
      .closest('.mt-2');
    expect(payloadInspector).not.toBeNull();

    const changeMatches = within(historyRow as HTMLElement).getAllByText(/new-pricing/i);
    expect(
      changeMatches.some((element) =>
        !(payloadInspector as HTMLElement).contains(element)
      )
    ).toBe(true);
    const versionMatches = within(historyRow as HTMLElement).getAllByText(/version\s*2|v2/i);
    expect(
      versionMatches.some((element) =>
        !(payloadInspector as HTMLElement).contains(element)
      )
    ).toBe(true);
  });

  it('explains a quarantined engine run and enables resume from the engine section', async () => {
    const user = userEvent.setup();
    const base = createEngineTraceDetail();
    const errorMessage =
      'expected activity_scheduled charge-card but history has timer_started timeout';
    const detail = createEngineTraceDetail({
      engine: {
        ...base.engine!,
        status: 'QUARANTINED',
        failure: {
          error_code: 'replay_mismatch',
          error_message: errorMessage,
          status: 'QUARANTINED',
        },
        wait_state: {
          kind: 'replay_mismatch',
          expected_type: 'activity_scheduled',
          expected_key: 'charge-card',
          actual_type: 'timer_started',
          actual_key: 'timeout',
          detail: 'replay produced a different next event',
        },
      },
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse(detail),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await user.click(await screen.findByRole('tab', { name: 'Engine' }));

    const bannerHeading = screen.getByRole('heading', { name: 'Run quarantined' });
    const quarantineBanner = bannerHeading.closest('section, [role="alert"]');
    expect(quarantineBanner).not.toBeNull();
    expect(
      within(quarantineBanner as HTMLElement).getByText(/replay_mismatch/)
    ).toBeInTheDocument();
    expect(
      within(quarantineBanner as HTMLElement).getByText(new RegExp(errorMessage))
    ).toBeInTheDocument();
    expect(
      within(quarantineBanner as HTMLElement).getByText(
        /rolling back the workflow code/i
      )
    ).toHaveTextContent(/Resume/i);
    expect(screen.getByRole('button', { name: 'Resume' })).toBeEnabled();
    expect(screen.getByRole('button', { name: 'Suspend' })).toBeDisabled();
  });

  it('counts continued-as-new engine result panes and marks the state closed', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () =>
          jsonResponse(
            createEngineTraceDetail({
              engine: {
                ...createEngineTraceDetail().engine!,
                status: 'CONTINUED_AS_NEW',
                failure: undefined,
              },
            })
          ),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await user.click(await screen.findByRole('tab', { name: 'Engine' }));
    expect(screen.getByRole('tab', { name: 'Result 1' })).toBeInTheDocument();
    expect(screen.getAllByText('Closed').length).toBeGreaterThan(0);
    expect(screen.queryAllByText('Closing')).toHaveLength(0);
  });

  it('counts the retained engine history events on the Engine history tab', async () => {
    const user = userEvent.setup();
    const historyEvent = (sequence_no: number) => ({
      id: sequence_no,
      sequence_no,
      event_type: 'activity.completed',
      created_at: '2026-03-14T10:00:01.000Z',
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse(createEngineTraceDetail()),
        engineHistory: () =>
          jsonResponse({
            events: [historyEvent(1), historyEvent(2), historyEvent(3)],
            has_more: true,
            next_after: 3,
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await user.click(await screen.findByRole('tab', { name: 'Engine' }));
    expect(await screen.findByRole('tab', { name: 'Engine history 3+' })).toBeInTheDocument();
  });

  it('renders expired engine history in the Engine history tab', async () => {
    const user = userEvent.setup();
    const detail = createEngineTraceDetail();
    const runId = detail.engine!.run_id;
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse(detail),
        engineHistory: () =>
          jsonResponse({ events: [], has_more: false, expired: true }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await user.click(await screen.findByRole('tab', { name: 'Engine' }));
    await user.click(await screen.findByRole('tab', { name: 'Engine history 0' }));

    expect(
      await screen.findByText(
        'History expired. Retained history for this run has been purged.'
      )
    ).toBeInTheDocument();
    const historyRequests = getRequests(fetchMock, `/v1/engine/runs/${runId}/history`);
    expect(historyRequests).toHaveLength(1);
    expect(historyRequests[0].searchParams.get('limit')).toBe('50');
  });

  it('renders the completed result payload in the Result tab', async () => {
    const user = userEvent.setup();
    const base = createEngineTraceDetail();
    const detail = createEngineTraceDetail({
      status: 'COMPLETED',
      ended_at: '2026-03-14T10:00:10.000Z',
      engine: {
        ...base.engine!,
        status: 'COMPLETED',
        completed_at: '2026-03-14T10:00:10.000Z',
      },
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse(detail),
        engineResult: () =>
          jsonResponse({
            run_id: detail.engine!.run_id,
            status: 'COMPLETED',
            result: { output: 42 },
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await user.click(await screen.findByRole('tab', { name: 'Engine' }));
    await user.click(screen.getByRole('tab', { name: 'Result 1' }));

    expect(await screen.findByText('Completed result')).toBeInTheDocument();
    expect(screen.getByText('"output"')).toBeInTheDocument();
    expect(screen.getByText('42')).toBeInTheDocument();
  });

  it('renders the failure shell for failed runs', async () => {
    const user = userEvent.setup();
    const base = createEngineTraceDetail();
    const detail = createEngineTraceDetail({
      status: 'FAILED',
      ended_at: '2026-03-14T10:00:10.000Z',
      engine: {
        ...base.engine!,
        status: 'FAILED',
        completed_at: '2026-03-14T10:00:10.000Z',
      },
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse(detail),
        engineResult: () =>
          jsonResponse({
            run_id: detail.engine!.run_id,
            status: 'FAILED',
            result: null,
            failure: { error_code: 'boom', error_message: 'exploded' },
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await user.click(await screen.findByRole('tab', { name: 'Engine' }));
    await user.click(screen.getByRole('tab', { name: 'Result 1' }));

    expect(await screen.findByText('FAILED result shell')).toBeInTheDocument();
    expect(screen.getByText('boom')).toBeInTheDocument();
    expect(screen.getByText('exploded')).toBeInTheDocument();
  });

  it('keeps the result unavailable for non-terminal runs', async () => {
    const user = userEvent.setup();
    const detail = createEngineTraceDetail();
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse(detail),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await user.click(await screen.findByRole('tab', { name: 'Engine' }));
    await user.click(screen.getByRole('tab', { name: 'Result 0' }));

    expect(
      screen.getByText(
        'Result is not available until the run reaches a terminal state.'
      )
    ).toBeInTheDocument();
    expect(
      getRequests(fetchMock, `/v1/engine/runs/${detail.engine!.run_id}/result`)
    ).toHaveLength(0);
  });

  it('shows pending engine work in the mobile summary workspace', async () => {
    setMatchMediaMatches(false);
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse(createEngineTraceDetail()),
        enginePendingWork: () => jsonResponse(createPendingWorkResponse()),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    expect(await screen.findByRole('heading', { name: 'Engine wait state and queued work' })).toBeInTheDocument();
    expect(await screen.findByText('payments.charge · charge-card')).toBeInTheDocument();
    expect(screen.getByText('approval-timeout')).toBeInTheDocument();
    expect(screen.getByText('manual_override')).toBeInTheDocument();
  });

  it('lists mobile steps by duration and opens a step inspector', async () => {
    const user = userEvent.setup();
    setMatchMediaMatches(false);
    const rootSpan = createSpan({ span_id: 'root', name: 'Root span', latency_ms: 2000 });
    const childSpan = createSpan({
      span_id: 'child',
      name: 'Needle child',
      parent_span_id: 'root',
      latency_ms: 500,
    });
    const fastSpan = createSpan({
      span_id: 'fast',
      name: 'Fast child',
      parent_span_id: 'root',
      latency_ms: 2,
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [rootSpan, childSpan, fastSpan] }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const stepButtons = await screen.findAllByRole('button', { name: /^Select step / });
    expect(stepButtons.map((button) => button.getAttribute('aria-label'))).toEqual([
      'Select step Root span',
      'Select step Needle child',
    ]);
    await user.click(screen.getByRole('button', { name: '1 step under 10 ms — show all' }));
    expect(screen.getByRole('button', { name: 'Select step Fast child' })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Select step Needle child' }));
    expect(screen.getByRole('heading', { name: 'Needle child' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Back to steps' }));
    expect(screen.getByRole('button', { name: 'Select step Needle child' })).toBeInTheDocument();
  });

  it('uses Steps, Events, and Metrics tabs at narrow width', async () => {
    setMatchMediaMatches(false);
    fetchMock.mockImplementation(
      buildFetchHandler({
        timeline: () =>
          jsonResponse({
            events: [
              createTimelineEvent({
                event_type: 'span_started',
                message: 'checkout started',
              }),
            ],
            trace_status: 'RUNNING',
            has_more: false,
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const sectionTabs = await screen.findByRole('tablist', { name: 'Trace detail sections' });
    expect(within(sectionTabs).getByRole('tab', { name: 'Steps' })).toBeInTheDocument();
    expect(within(sectionTabs).getByRole('tab', { name: /Metrics/ })).toBeInTheDocument();
    expect(within(sectionTabs).queryByRole('tab', { name: 'Summary' })).not.toBeInTheDocument();
    expect(within(sectionTabs).queryByRole('tab', { name: 'Execution' })).not.toBeInTheDocument();

    await userEvent.click(within(sectionTabs).getByRole('tab', { name: /Events/i }));
    expect(screen.getByRole('heading', { name: 'Timeline' })).toBeInTheDocument();
  });

  it('surfaces failure-first guidance in the mobile summary workspace', async () => {
    setMatchMediaMatches(false);
    const failedSpan = createSpan({
      span_id: 'failed',
      name: 'Failed tool',
      kind: 'TOOL',
      status: 'FAILED',
      error_message: 'Tool timeout',
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [failedSpan] }),
        timeline: () =>
          jsonResponse({
            events: [
              createTimelineEvent({
                span_id: 'failed',
                span_name: 'Failed tool',
                event_type: 'effect',
                message: 'Tool timed out',
              }),
            ],
            trace_status: 'FAILED',
            has_more: false,
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    expect(await screen.findByRole('heading', { name: 'Failure Summary' })).toBeInTheDocument();
    expect(screen.getAllByText('Failed tool').length).toBeGreaterThan(0);
    expect(screen.getAllByText('Tool timeout').length).toBeGreaterThan(0);
  });

  it('refreshes live spans when a timeline poll has new events, not on every poll', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const firstSpan = createSpan({
      span_id: 'first',
      name: 'First live span',
      status: 'STARTED',
      ended_at: undefined,
    });
    const secondSpan = createSpan({
      span_id: 'second',
      name: 'Second live span',
      status: 'STARTED',
      ended_at: undefined,
    });
    let spans = [firstSpan];
    let pollEvents: TimelineEvent[] = [];
    const countTimelinePolls = () => countRequests(/\/events$/, 'after');
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () =>
          jsonResponse({
            ...TRACE_DETAIL,
            status: 'RUNNING',
            ended_at: undefined,
          }),
        spans: () => jsonResponse({ spans }),
        timeline: (url) =>
          jsonResponse({
            events: url.searchParams.has('after') ? pollEvents : [],
            trace_status: 'RUNNING',
            has_more: false,
            poll_cursor: 'cursor-running',
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    expect((await screen.findAllByRole('button', { name: /First live span/i })).length).toBeGreaterThan(0);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(TIMELINE_POLL_INTERVAL_MS * 4);
    });
    await waitFor(() => {
      expect(countTimelinePolls()).toBeGreaterThanOrEqual(3);
    });
    expect(countSpanRequests()).toBe(1);

    spans = [firstSpan, secondSpan];
    pollEvents = [
      createTimelineEvent({ span_id: 'second', event_type: 'span_started', source: 'synthetic' }),
    ];
    await act(async () => {
      await vi.advanceTimersByTimeAsync(TIMELINE_POLL_INTERVAL_MS + 100);
    });

    expect((await screen.findAllByRole('button', { name: /Second live span/i })).length).toBeGreaterThan(0);
  }, 10_000);

  it('does not refetch trace data when only span selection changes', async () => {
    const user = userEvent.setup();
    const rootSpan = createSpan({ span_id: 'root', name: 'Root span' });
    const childSpan = createSpan({
      span_id: 'child',
      name: 'Child span',
      parent_span_id: 'root',
    });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [rootSpan, childSpan] }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    expect(await screen.findByRole('button', { name: 'Select step Root span' })).toBeInTheDocument();
    await waitFor(() => {
      expect(getTraceDetailRequests()).toHaveLength(1);
    });

    await user.click(screen.getByRole('button', { name: 'Select step Child span' }));
    await user.click(screen.getByRole('button', { name: 'Select step Root span' }));

    expect(getTraceDetailRequests()).toHaveLength(1);
  });
});

describe('TraceDetailPage load states', () => {
  const PROJECT_ID = '11111111-1111-4111-8111-111111111111';
  const UNKNOWN_TRACE_ID = '99999999-9999-4999-8999-999999999999';

  function serverError(): Response {
    return jsonResponse({ code: 'internal_error', message: 'Database unavailable' }, 500);
  }

  it('shows a not-found state that links back to Traces in the same project', async () => {
    const notFound = () => jsonResponse({ code: 'not_found', message: 'Trace not found' }, 404);
    fetchMock.mockImplementation(buildFetchHandler({ detail: notFound, spans: notFound }));

    renderTraceRoutes([`/traces/${UNKNOWN_TRACE_ID}?project_id=${PROJECT_ID}`]);

    expect(await screen.findByRole('heading', { name: 'Trace not found' })).toBeInTheDocument();
    expect(
      screen.getByText('This trace does not exist in this project, or it was removed.')
    ).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Go to Traces' })).toHaveAttribute(
      'href',
      `/traces?project_id=${PROJECT_ID}`
    );
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(document.title).toBe('Trace · Continua');
  });

  it('shows the not-found state for an id that is not a UUID', async () => {
    const invalidId = () =>
      new Response(
        "Invalid format for parameter id: error unmarshaling 'not-a-uuid' text as *uuid.UUID\n",
        { status: 400, headers: { 'Content-Type': 'text/plain; charset=utf-8' } }
      );
    fetchMock.mockImplementation(
      buildFetchHandler({ detail: invalidId, spans: invalidId, timeline: invalidId })
    );

    renderTraceRoutes(['/traces/not-a-uuid']);

    expect(await screen.findByRole('heading', { name: 'Trace not found' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Go to Traces' })).toHaveAttribute('href', '/traces');
    expect(screen.queryByText(/Unknown error/)).not.toBeInTheDocument();
  });

  it('shows a load error with Retry, and Retry loads the trace and its timeline', async () => {
    const user = userEvent.setup();
    let failing = true;
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => (failing ? serverError() : jsonResponse(TRACE_DETAIL)),
        timeline: () =>
          failing
            ? serverError()
            : jsonResponse({
                events: [createTimelineEvent({ event_type: 'log', message: 'Charged card' })],
                trace_status: 'COMPLETED',
                has_more: false,
              }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('Error loading trace: Database unavailable');
    expect(screen.queryByRole('heading', { name: 'Trace not found' })).not.toBeInTheDocument();

    failing = false;
    await user.click(within(alert).getByRole('button', { name: 'Retry' }));

    expect(await screen.findByRole('heading', { name: 'Checkout Trace' })).toBeInTheDocument();
    expect(screen.queryByText(/Error loading trace/)).not.toBeInTheDocument();
    expect(await screen.findByRole('tab', { name: 'Events 1' })).toBeInTheDocument();
  });

  it('keeps a loaded trace when a later refetch fails', async () => {
    let failing = false;
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () =>
          failing
            ? jsonResponse({ code: 'not_found', message: 'Trace not found' }, 404)
            : jsonResponse(TRACE_DETAIL),
        spans: () =>
          failing
            ? serverError()
            : jsonResponse({ spans: [createSpan({ span_id: 'root', name: 'Root span' })] }),
      })
    );

    const { queryClient } = renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);
    expect(await screen.findByRole('button', { name: 'Select step Root span' })).toBeInTheDocument();

    failing = true;
    await act(() => queryClient.refetchQueries({ queryKey: ['trace', TRACE_ONE.id] }));
    await act(() => queryClient.refetchQueries({ queryKey: ['spans', TRACE_ONE.id] }));

    expect(screen.getByRole('heading', { name: 'Checkout Trace' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Select step Root span' })).toBeInTheDocument();
    expect(screen.queryByText(/Error loading/)).not.toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Trace not found' })).not.toBeInTheDocument();
  });

  function eventsTab() {
    const sectionTabs = screen.getByRole('tablist', { name: 'Trace detail sections' });
    return within(sectionTabs).getByRole('tab', { name: /^Events/ });
  }

  function chargedCardTimeline(traceStatus = 'COMPLETED') {
    return jsonResponse({
      events: [createTimelineEvent({ event_type: 'log', message: 'Charged card' })],
      trace_status: traceStatus,
      has_more: false,
      poll_cursor: 'cursor-1',
    });
  }

  it('shows the events load error with Retry in both Events views, and Retry loads the events', async () => {
    const user = userEvent.setup();
    let failing = true;
    fetchMock.mockImplementation(
      buildFetchHandler({
        timeline: () =>
          failing
            ? jsonResponse({ code: 'internal', message: 'boom' }, 500)
            : chargedCardTimeline(),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}?tab=events`]);

    expect(await screen.findByRole('alert')).toHaveTextContent('Error loading events: boom');
    expect(screen.queryByText(/No events recorded/)).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^All/ })).not.toBeInTheDocument();
    expect(eventsTab()).toHaveAccessibleName('Events');

    await user.click(screen.getByRole('button', { name: 'Logs and errors' }));
    const alert = screen.getByRole('alert');
    expect(alert).toHaveTextContent('Error loading events: boom');
    expect(screen.queryByText(/No explicit log events/)).not.toBeInTheDocument();

    failing = false;
    await user.click(within(alert).getByRole('button', { name: 'Retry' }));

    expect(await screen.findByText('Charged card')).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(eventsTab()).toHaveAccessibleName('Events 1');
  });

  it('shows a loading line, not "no events", while the events load', async () => {
    const user = userEvent.setup();
    const timeline = createDeferredResponse();
    fetchMock.mockImplementation(buildFetchHandler({ timeline: () => timeline.promise }));

    renderTraceRoutes([`/traces/${TRACE_ONE.id}?tab=events`]);

    expect(await screen.findByText('Loading events...')).toBeInTheDocument();
    expect(screen.queryByText(/No events recorded/)).not.toBeInTheDocument();
    expect(eventsTab()).toHaveAccessibleName('Events');
    await user.click(screen.getByRole('button', { name: 'Logs and errors' }));
    expect(screen.getByText('Loading events...')).toBeInTheDocument();
    expect(screen.queryByText(/No explicit log events/)).not.toBeInTheDocument();

    timeline.resolve(jsonResponse({ events: [], trace_status: 'COMPLETED', has_more: false }));

    expect(
      await screen.findByText('No explicit log events recorded for this trace.')
    ).toBeInTheDocument();
    expect(eventsTab()).toHaveAccessibleName('Events 0');
  });

  it('keeps the loaded events when a later poll fails', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse({ ...TRACE_DETAIL, status: 'RUNNING', ended_at: undefined }),
        timeline: (url) =>
          url.searchParams.has('after')
            ? jsonResponse({ code: 'internal', message: 'boom' }, 500)
            : chargedCardTimeline('RUNNING'),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}?tab=events&events_view=logs`]);

    expect(await screen.findByText('Charged card')).toBeInTheDocument();
    // A second poll starts only after the first one failed.
    await waitFor(() => {
      expect(countRequests(/\/events$/, 'after')).toBeGreaterThanOrEqual(2);
    });
    expect(screen.getByText('Charged card')).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(eventsTab()).toHaveAccessibleName('Events 1');
  });

  describe('events that are not loaded are not zero events (#673)', () => {
    /**
     * A decision on plan, then an error and an unsafe effect on refund-1: three
     * explicit events, one of them an error. The effect makes refund-1 "retry unsafe".
     */
    function refundTimeline(traceStatus = 'FAILED') {
      return jsonResponse({
        events: [
          createTimelineEvent({
            span_id: 'plan',
            span_name: 'plan',
            event_type: 'decision',
            payload: { question: 'Which tool runs next?', chosen: 'refund' },
          }),
          createTimelineEvent({
            span_id: 'refund-1',
            span_name: 'refund.create',
            event_type: 'error',
            message: 'charge_already_refunded',
          }),
          createTimelineEvent({
            span_id: 'refund-1',
            span_name: 'refund.create',
            event_type: 'effect',
            payload: { effect_kind: 'api_call', has_external_side_effect: true, idempotent: false },
          }),
        ],
        trace_status: traceStatus,
        has_more: false,
      });
    }

    /** The value beside a label in a stat list (Span signals, Failure Summary). */
    function statValue(label: string) {
      return screen.getByText(label).nextElementSibling;
    }

    function reasoningPanel() {
      return screen.getByRole('heading', { name: 'Reasoning' }).closest('section') as HTMLElement;
    }

    function traceHeader() {
      return screen.getByRole('heading', { name: 'Checkout Trace' }).closest('header') as HTMLElement;
    }

    function exportedTimeline() {
      const [, data] = vi.mocked(downloadJsonFile).mock.calls[0];
      return (data as { timeline: TimelineEvent[] }).timeline;
    }

    it('shows "not loaded" in Metrics and the Failure Summary, and Retry shows the true counts', async () => {
      const user = userEvent.setup();
      let failing = true;
      fetchMock.mockImplementation(
        buildFetchHandler({
          spans: () => jsonResponse({ spans: createFailedRefundSpans() }),
          timeline: () =>
            failing ? jsonResponse({ code: 'internal', message: 'boom' }, 500) : refundTimeline(),
        })
      );

      renderTraceRoutes([`/traces/${TRACE_ONE.id}?tab=metrics`]);
      await screen.findByRole('heading', { name: 'Reasoning' });

      const alert = await within(reasoningPanel()).findByRole('alert');
      expect(alert).toHaveTextContent('Error loading events: boom');
      expect(screen.queryByText(/No reasoning decisions/)).not.toBeInTheDocument();
      expect(statValue('Explicit events')).toHaveTextContent('Not loaded');
      expect(statValue('Error events')).toHaveTextContent('Not loaded');
      // Retry safety reads the effect events, so it gives no verdict yet.
      const banner = screen.getByRole('region', { name: 'Failure' });
      expect(banner).not.toHaveTextContent(/retry/i);
      expect(screen.queryByText('Trace retry safety')).not.toBeInTheDocument();
      expect(
        screen.queryByText(getReasonExplanation('no_effect_events'))
      ).not.toBeInTheDocument();

      failing = false;
      await user.click(within(alert).getByRole('button', { name: 'Retry' }));

      expect(
        await screen.findByRole('button', { name: /Which tool runs next\?/ })
      ).toBeInTheDocument();
      expect(within(reasoningPanel()).queryByRole('alert')).not.toBeInTheDocument();
      expect(statValue('Explicit events')).toHaveTextContent('3 · 1 error');
      expect(statValue('Error events')).toHaveTextContent('1');
      expect(banner).toHaveTextContent('retry unsafe');
      expect(screen.getByText('Trace retry safety')).toBeInTheDocument();
      expect(
        screen.getByText(getReasonExplanation('mutating_non_idempotent'))
      ).toBeInTheDocument();
    });

    it('gives no retry safety verdict for a failed step while the events are not loaded', async () => {
      const user = userEvent.setup();
      fetchMock.mockImplementation(
        buildFetchHandler({
          spans: () => jsonResponse({ spans: createFailedRefundSpans() }),
          timeline: () => jsonResponse({ code: 'internal', message: 'boom' }, 500),
        })
      );

      renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

      // The failed step opens in the inspector, on its Error tab.
      const errorTab = await screen.findByRole('tab', { name: 'Error' });
      const inspector = screen.getByRole('complementary', { name: 'Inspector' });
      await user.click(within(inspector).getByRole('tab', { name: 'Events' }));
      expect(await within(inspector).findByRole('alert')).toHaveTextContent(
        'Error loading events: boom'
      );

      await user.click(errorTab);
      expect(
        within(inspector).getByText('Retry safety is not known until the events load.')
      ).toBeInTheDocument();
      expect(
        screen.queryByText(getReasonExplanation('no_effect_events'))
      ).not.toBeInTheDocument();
      expect(screen.queryByText(/assessed only when the whole trace failed/)).not.toBeInTheDocument();
      expect(screen.getByRole('region', { name: 'Failure' })).not.toHaveTextContent(/retry/i);
    });

    it('shows a loading line in Metrics while the events load, and the empty texts for a trace with no events', async () => {
      const timeline = createDeferredResponse();
      fetchMock.mockImplementation(
        buildFetchHandler({
          spans: () => jsonResponse({ spans: createFailedRefundSpans() }),
          timeline: () => timeline.promise,
        })
      );

      renderTraceRoutes([`/traces/${TRACE_ONE.id}?tab=metrics`]);
      await screen.findByRole('heading', { name: 'Reasoning' });

      expect(within(reasoningPanel()).getByText('Loading events...')).toBeInTheDocument();
      expect(screen.queryByText(/No reasoning decisions/)).not.toBeInTheDocument();
      expect(statValue('Explicit events')).toHaveTextContent('Not loaded');
      expect(statValue('Error events')).toHaveTextContent('Not loaded');

      timeline.resolve(jsonResponse({ events: [], trace_status: 'FAILED', has_more: false }));

      expect(
        await screen.findByText('No reasoning decisions recorded for this trace.')
      ).toBeInTheDocument();
      expect(statValue('Explicit events')).toHaveTextContent('0 · 0 error');
      expect(statValue('Error events')).toHaveTextContent('0');
    });

    it('does not export an empty timeline after a failed load, and exports the events once they load', async () => {
      const user = userEvent.setup();
      let failing = true;
      fetchMock.mockImplementation(
        buildFetchHandler({
          timeline: () =>
            failing ? jsonResponse({ code: 'internal', message: 'boom' }, 500) : refundTimeline(),
        })
      );

      renderTraceRoutes([`/traces/${TRACE_ONE.id}?tab=events`]);
      expect(await screen.findByRole('alert')).toHaveTextContent('Error loading events: boom');

      // Export loads the events again; that load fails too.
      const exportButton = screen.getByRole('button', { name: 'Export JSON' });
      exportButton.focus();
      await user.keyboard('{Enter}');

      expect(await within(traceHeader()).findByRole('alert')).toHaveTextContent(
        'Not exported. Error loading events: boom'
      );
      expect(downloadJsonFile).not.toHaveBeenCalled();
      // The button was never disabled, so keyboard focus stayed on it.
      expect(exportButton).toHaveFocus();
      expect(exportButton).toHaveAccessibleName('Export JSON');

      failing = false;
      await user.keyboard('{Enter}');

      await waitFor(() => expect(downloadJsonFile).toHaveBeenCalledTimes(1));
      expect(exportedTimeline()).toEqual([
        expect.objectContaining({ event_type: 'decision' }),
        expect.objectContaining({ event_type: 'error' }),
        expect.objectContaining({ event_type: 'effect' }),
      ]);
      expect(within(traceHeader()).queryByRole('alert')).not.toBeInTheDocument();
      // The export's load is the page's load: the Events tab shows the events too.
      expect(eventsTab()).toHaveAccessibleName('Events 3');
    });

    it('waits for the events that are loading before it exports', async () => {
      const user = userEvent.setup();
      const timeline = createDeferredResponse();
      fetchMock.mockImplementation(buildFetchHandler({ timeline: () => timeline.promise }));

      renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);
      await screen.findByRole('heading', { name: 'Checkout Trace' });

      await user.click(screen.getByRole('button', { name: 'Export JSON' }));

      const exporting = screen.getByRole('button', { name: 'Exporting…' });
      expect(exporting).toHaveAttribute('aria-disabled', 'true');
      expect(downloadJsonFile).not.toHaveBeenCalled();
      // A second activation while the export waits does nothing.
      await user.click(exporting);

      timeline.resolve(refundTimeline());

      expect(await screen.findByRole('button', { name: 'Export JSON' })).not.toHaveAttribute(
        'aria-disabled'
      );
      expect(downloadJsonFile).toHaveBeenCalledTimes(1);
      expect(exportedTimeline()).toHaveLength(3);
      // The export joined the load in progress; it did not start a second one.
      expect(countRequests(/\/events$/)).toBe(1);
    });

    it('exports an empty timeline for a trace that has no events', async () => {
      const user = userEvent.setup();
      fetchMock.mockImplementation(buildFetchHandler());

      renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);
      await waitFor(() => expect(eventsTab()).toHaveAccessibleName('Events 0'));

      await user.click(screen.getByRole('button', { name: 'Export JSON' }));

      expect(downloadJsonFile).toHaveBeenCalledTimes(1);
      expect(exportedTimeline()).toEqual([]);
    });
  });
});

describe('TraceDetailPage tab in the URL', () => {
  const PROJECT_ID = '123e4567-e89b-12d3-a456-426614174999';

  function sectionTab(name: string | RegExp) {
    return within(screen.getByRole('tablist', { name: 'Trace detail sections' })).getByRole('tab', {
      name,
    });
  }

  function currentSearch(router: ReturnType<typeof renderTraceRoutes>['router']) {
    return new URLSearchParams(router.state.location.search);
  }

  it('opens the tab and the Events view from the URL, and a copied link keeps them', async () => {
    const user = userEvent.setup();
    const writeText = mockClipboard();
    fetchMock.mockImplementation(
      buildFetchHandler({
        timeline: () =>
          jsonResponse({
            events: [createTimelineEvent({ event_type: 'effect', message: 'Called checkout tool' })],
            trace_status: 'COMPLETED',
            has_more: false,
          }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}?tab=events&events_view=logs`]);

    expect(await screen.findByText(/Explicit logs, errors, exceptions/i)).toBeInTheDocument();
    expect(sectionTab(/Events/)).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('button', { name: 'Logs and errors' })).toHaveAttribute(
      'aria-pressed',
      'true'
    );
    expect(screen.queryByRole('region', { name: 'Execution steps' })).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Copy Trace URL' }));
    expect(writeText).toHaveBeenCalledWith(
      expect.stringContaining(`/traces/${TRACE_ONE.id}?tab=events&events_view=logs`)
    );
  });

  it('writes the tab and the Events view to the URL and keeps the other params and the Back destination', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: createFailedRefundSpans() }),
      })
    );
    const returnTo = `/sessions/${SESSION_ID}?project_id=${PROJECT_ID}`;

    const { router } = renderTraceRoutes([
      {
        pathname: `/traces/${TRACE_ONE.id}`,
        search: `?project_id=${PROJECT_ID}&span=plan&view=tree&errors=1`,
        state: { returnTo },
      },
    ]);
    const keptParams = { project_id: PROJECT_ID, span: 'plan', view: 'tree', errors: '1' };
    const expectKeptParams = () => {
      const search = currentSearch(router);
      for (const [key, value] of Object.entries(keptParams)) {
        expect(search.get(key)).toBe(value);
      }
      expect(router.state.historyAction).toBe('REPLACE');
      expect(router.state.location.state).toEqual({ returnTo });
    };

    await screen.findByRole('list', { name: 'Span tree' });
    await user.click(sectionTab(/Events/));
    expect(currentSearch(router).get('tab')).toBe('events');
    expectKeptParams();

    await user.click(screen.getByRole('button', { name: 'Logs and errors' }));
    expect(currentSearch(router).get('events_view')).toBe('logs');
    expectKeptParams();

    await user.click(sectionTab('Metrics'));
    expect(screen.getByRole('heading', { name: 'Metrics' })).toBeInTheDocument();
    expect(currentSearch(router).get('tab')).toBe('metrics');
    expect(currentSearch(router).get('events_view')).toBe('logs');
    expectKeptParams();

    await user.click(sectionTab(/Events/));
    expect(screen.getByRole('button', { name: 'Logs and errors' })).toHaveAttribute(
      'aria-pressed',
      'true'
    );
    await user.click(screen.getByRole('button', { name: 'Timeline view' }));
    expect(currentSearch(router).has('events_view')).toBe(false);
    expectKeptParams();

    await user.click(sectionTab('Execution'));
    expect(currentSearch(router).has('tab')).toBe(false);
    expectKeptParams();
    expect(screen.getByRole('list', { name: 'Span tree' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '← Session' })).toHaveAttribute('href', returnTo);
  });

  describe('the step of an event on the Events tab (#667)', () => {
    const returnTo = `/sessions/${SESSION_ID}?project_id=${PROJECT_ID}`;
    const OPEN_STEP = 'Open step checkout.tool';
    const VIEW_BUTTON = { timeline: 'Timeline view', logs: 'Logs and errors' } as const;

    /** checkout.tool records one message; the trace records one with no step. */
    function renderEvents(eventsView: keyof typeof VIEW_BUTTON) {
      fetchMock.mockImplementation(
        buildFetchHandler({
          spans: () =>
            jsonResponse({
              spans: [
                createSpan({ span_id: 'root', name: 'support_agent.run' }),
                createSpan({ span_id: 'checkout', name: 'checkout.tool', parent_span_id: 'root' }),
              ],
            }),
          timeline: () =>
            jsonResponse({
              events: [
                createTimelineEvent({
                  span_id: 'checkout',
                  span_name: 'checkout.tool',
                  message: 'Called checkout tool',
                }),
                createTimelineEvent({ message: 'Trace-level note' }),
              ],
              trace_status: 'COMPLETED',
              has_more: false,
            }),
        })
      );
      const view = eventsView === 'logs' ? '&events_view=logs' : '';
      return renderTraceRoutes([
        {
          pathname: `/traces/${TRACE_ONE.id}`,
          search: `?project_id=${PROJECT_ID}&tab=events${view}`,
          state: { returnTo },
        },
      ]).router;
    }

    function expectStepOnExecution(router: ReturnType<typeof renderTraceRoutes>['router']) {
      const search = currentSearch(router);
      expect(search.get('span')).toBe('checkout');
      expect(search.has('tab')).toBe(false);
      expect(search.get('project_id')).toBe(PROJECT_ID);
      // As Jump to failure and the Metrics controls: one replaced entry with the Back state.
      expect(router.state.historyAction).toBe('REPLACE');
      expect(router.state.location.state).toEqual({ returnTo });
      const inspector = screen.getByRole('complementary', { name: 'Inspector' });
      expect(within(inspector).getByRole('heading', { name: 'checkout.tool' })).toBeInTheDocument();
    }

    it.each(['timeline', 'logs'] as const)(
      'opens the step on the Execution tab from the %s view, and Events opens that view again',
      async (eventsView) => {
        const user = userEvent.setup();
        const router = renderEvents(eventsView);

        await user.click(await screen.findByRole('button', { name: OPEN_STEP }));

        expectStepOnExecution(router);
        expect(sectionTab('Execution')).toHaveAttribute('aria-selected', 'true');

        await user.click(sectionTab(/Events/));
        expect(screen.getByRole('button', { name: VIEW_BUTTON[eventsView] })).toHaveAttribute(
          'aria-pressed',
          'true'
        );
      }
    );

    it.each(['timeline', 'logs'] as const)(
      'gives only an event of a step a control in the %s view, keeps the message text, and opens the step from the keyboard',
      async (eventsView) => {
        const user = userEvent.setup();
        const router = renderEvents(eventsView);
        const message = await screen.findByText('Called checkout tool');

        // A message is text to select and copy, not a control.
        expect(message.closest('button')).toBeNull();
        expect(screen.getByText('Trace-level note').closest('button')).toBeNull();
        await user.click(message);
        expect(currentSearch(router).has('span')).toBe(false);
        expect(sectionTab(/Events/)).toHaveAttribute('aria-selected', 'true');

        const stepControls = screen.getAllByRole('button', { name: /^Open step/ });
        expect(stepControls).toHaveLength(1);
        stepControls[0].focus();
        await user.keyboard('{Enter}');

        expectStepOnExecution(router);
        expect(sectionTab('Execution')).toHaveAttribute('aria-selected', 'true');
      }
    );

    it('opens the step, not the step list, at narrow width', async () => {
      setMatchMediaMatches(false);
      const user = userEvent.setup();
      const router = renderEvents('logs');

      await user.click(await screen.findByRole('button', { name: OPEN_STEP }));

      expectStepOnExecution(router);
      expect(sectionTab('Steps')).toHaveAttribute('aria-selected', 'true');
      expect(screen.getByRole('button', { name: 'Back to steps' })).toBeInTheDocument();
    });
  });

  it.each([
    ['an unknown tab', 'tab=bogus&events_view=bogus'],
    ['the Engine tab of a trace without an engine run', 'tab=engine'],
    ['the Replay tab without the replay preview', 'tab=replay'],
  ])('shows Execution for %s and leaves the URL as it is', async (_case, search) => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes([`/traces/${TRACE_ONE.id}?${search}`]);

    expect(await screen.findByRole('region', { name: 'Execution steps' })).toBeInTheDocument();
    expect(sectionTab('Execution')).toHaveAttribute('aria-selected', 'true');
    expect(router.state.location.search).toBe(`?${search}`);

    await user.click(sectionTab(/Events/));
    expect(currentSearch(router).get('tab')).toBe('events');
    expect(screen.getByRole('button', { name: 'Timeline view' })).toHaveAttribute(
      'aria-pressed',
      'true'
    );
  });

  it('shows the failed step on the Execution tab after Jump to failure', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: createFailedRefundSpans() }),
        timeline: () => jsonResponse({ events: [], trace_status: 'FAILED', has_more: false }),
      })
    );

    const { router } = renderTraceRoutes([
      `/traces/${TRACE_ONE.id}?project_id=${PROJECT_ID}&tab=events&span=plan`,
    ]);

    const banner = await screen.findByRole('region', { name: 'Failure' });
    expect(sectionTab(/Events/)).toHaveAttribute('aria-selected', 'true');

    await user.click(within(banner).getByRole('button', { name: 'Jump to failure' }));
    const search = currentSearch(router);
    expect(search.get('span')).toBe('refund-1');
    expect(search.has('tab')).toBe(false);
    expect(search.get('project_id')).toBe(PROJECT_ID);
    expect(sectionTab('Execution')).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('heading', { name: 'refund.create' })).toBeInTheDocument();
  });

  it('scrolls back to the failed step on Jump to failure when it is already selected (#657)', async () => {
    const user = userEvent.setup();
    const spans = [
      createSpan({ span_id: 'root', name: 'root', started_at: '2026-03-14T10:00:00.000Z' }),
      ...Array.from({ length: 80 }, (_, index) =>
        createSpan({
          span_id: `step-${index}`,
          name: `step ${index}`,
          parent_span_id: 'root',
          status: index === 79 ? 'FAILED' : 'COMPLETED',
          started_at: new Date(Date.parse('2026-03-14T10:00:00.000Z') + index * 10).toISOString(),
        })
      ),
    ];
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () => jsonResponse({ ...TRACE_DETAIL, status: 'FAILED' }),
        spans: () => jsonResponse({ spans }),
        timeline: () => jsonResponse({ events: [], trace_status: 'FAILED', has_more: false }),
      })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const banner = await screen.findByRole('region', { name: 'Failure' });
    const stepList = () =>
      screen
        .getByRole('region', { name: 'Execution steps' })
        .querySelector<HTMLElement>('.overflow-y-auto') as HTMLElement;
    await waitFor(() => expect(stepList().scrollTop).toBeGreaterThan(0));

    stepList().scrollTop = 0;
    fireEvent.scroll(stepList());
    await user.click(within(banner).getByRole('button', { name: 'Jump to failure' }));
    await waitFor(() => expect(stepList().scrollTop).toBeGreaterThan(0));

    // With its parent collapsed, the jump opens the parent and scrolls to the step.
    stepList().scrollTop = 0;
    fireEvent.scroll(stepList());
    await user.click(screen.getByRole('button', { name: /^Collapse root/ }));
    expect(screen.queryByRole('button', { name: 'Select step step 79' })).not.toBeInTheDocument();
    await user.click(within(banner).getByRole('button', { name: 'Jump to failure' }));
    await waitFor(() => expect(stepList().scrollTop).toBeGreaterThan(0));
    expect(screen.getByRole('button', { name: 'Select step step 79' })).toBeInTheDocument();
  });

  it('shows a decision step on the Execution tab when it is picked from Metrics', async () => {
    const user = userEvent.setup();
    const rootSpan = createSpan({ span_id: 'root', name: 'Root span' });
    const childSpan = createSpan({ span_id: 'child', name: 'Child span', parent_span_id: 'root' });
    fetchMock.mockImplementation(
      buildFetchHandler({
        spans: () => jsonResponse({ spans: [rootSpan, childSpan] }),
        timeline: () =>
          jsonResponse({
            events: [
              createTimelineEvent({
                span_id: 'child',
                span_name: 'Child span',
                event_type: 'decision',
                payload: { question: 'Which tool runs next?', chosen: 'refund' },
              }),
            ],
            trace_status: 'COMPLETED',
            has_more: false,
          }),
      })
    );

    const { router } = renderTraceRoutes([`/traces/${TRACE_ONE.id}?tab=metrics`]);

    await user.click(await screen.findByRole('button', { name: /Which tool runs next\?/ }));
    expect(currentSearch(router).get('span')).toBe('child');
    expect(currentSearch(router).has('tab')).toBe(false);
    expect(sectionTab('Execution')).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('heading', { name: 'Child span' })).toBeInTheDocument();
  });

  describe('a state panel or Metrics control that selects a step (#655)', () => {
    const returnTo = `/sessions/${SESSION_ID}?project_id=${PROJECT_ID}`;

    /** refund-1 fails first, an unsafe effect makes refund-2 the decisive span, plan records a decision. */
    function mockFailedTrace() {
      fetchMock.mockImplementation(
        buildFetchHandler({
          spans: () => jsonResponse({ spans: createFailedRefundSpans() }),
          timeline: () =>
            jsonResponse({
              events: [
                createTimelineEvent({
                  span_id: 'plan',
                  span_name: 'plan',
                  event_type: 'decision',
                  payload: { question: 'Which tool runs next?', chosen: 'refund' },
                }),
                createTimelineEvent({
                  span_id: 'refund-2',
                  span_name: 'refund.create',
                  event_type: 'effect',
                  payload: {
                    effect_kind: 'api_call',
                    has_external_side_effect: true,
                    idempotent: false,
                  },
                }),
              ],
              trace_status: 'FAILED',
              has_more: false,
            }),
        })
      );
    }

    /** The open model call is the step the Running state panel links to. */
    function mockRunningTrace() {
      fetchMock.mockImplementation(
        buildFetchHandler({
          detail: () =>
            jsonResponse({ ...TRACE_DETAIL, status: 'RUNNING', ended_at: undefined, error_count: 0 }),
          spans: () =>
            jsonResponse({
              spans: [
                createSpan({
                  span_id: 'root',
                  name: 'support_agent.run',
                  kind: 'AGENT',
                  status: 'STARTED',
                }),
                createSpan({
                  span_id: 'model',
                  name: 'model.call',
                  kind: 'LLM',
                  parent_span_id: 'root',
                  status: 'STARTED',
                }),
              ],
            }),
          timeline: () => jsonResponse({ events: [], trace_status: 'RUNNING', has_more: false }),
        })
      );
    }

    async function clickControl(
      mockTrace: () => void,
      control: string | RegExp,
      tabParam = '&tab=metrics'
    ) {
      const user = userEvent.setup();
      mockTrace();
      const { router } = renderTraceRoutes([
        {
          pathname: `/traces/${TRACE_ONE.id}`,
          search: `?project_id=${PROJECT_ID}${tabParam}&span=root`,
          state: { returnTo },
        },
      ]);
      await user.click(await screen.findByRole('button', { name: control }));
      return router;
    }

    function expectStepInInspector(
      router: ReturnType<typeof renderTraceRoutes>['router'],
      spanId: string,
      stepName: string
    ) {
      const search = currentSearch(router);
      expect(search.get('span')).toBe(spanId);
      expect(search.has('tab')).toBe(false);
      expect(search.get('project_id')).toBe(PROJECT_ID);
      expect(router.state.historyAction).toBe('REPLACE');
      expect(router.state.location.state).toEqual({ returnTo });
      const inspector = screen.getByRole('complementary', { name: 'Inspector' });
      expect(within(inspector).getByRole('heading', { name: stepName })).toBeInTheDocument();
    }

    // [control, trace, accessible name, span id, step name]
    const statePanelControls = [
      [
        'Jump to failed span',
        mockFailedTrace,
        'Jump to failed span refund.create',
        'refund-1',
        'refund.create',
      ],
      [
        'Jump to decisive span',
        mockFailedTrace,
        'Jump to decisive span refund.create',
        'refund-2',
        'refund.create',
      ],
      ['a Running state step link', mockRunningTrace, 'Jump to model.call', 'model', 'model.call'],
    ] satisfies Array<[string, () => void, string | RegExp, string, string]>;
    const controls = [
      ...statePanelControls,
      ['a Reasoning decision', mockFailedTrace, /Which tool runs next\?/, 'plan', 'plan'],
    ] satisfies Array<[string, () => void, string | RegExp, string, string]>;

    it.each(controls)(
      'shows the step on the Execution tab after %s',
      async (_control, mockTrace, control, spanId, stepName) => {
        const router = await clickControl(mockTrace, control);

        expectStepInInspector(router, spanId, stepName);
        expect(sectionTab('Execution')).toHaveAttribute('aria-selected', 'true');
      }
    );

    it.each(controls)(
      'opens the step, not the step list, at narrow width after %s',
      async (_control, mockTrace, control, spanId, stepName) => {
        setMatchMediaMatches(false);
        const router = await clickControl(mockTrace, control);

        expectStepInInspector(router, spanId, stepName);
        expect(sectionTab('Steps')).toHaveAttribute('aria-selected', 'true');
        expect(screen.getByRole('button', { name: 'Back to steps' })).toBeInTheDocument();
      }
    );

    it.each(statePanelControls)(
      'opens the step from the narrow step list after %s',
      async (_control, mockTrace, control, spanId, stepName) => {
        setMatchMediaMatches(false);
        const router = await clickControl(mockTrace, control, '');

        expectStepInInspector(router, spanId, stepName);
        expect(sectionTab('Steps')).toHaveAttribute('aria-selected', 'true');
        expect(screen.getByRole('button', { name: 'Back to steps' })).toBeInTheDocument();
      }
    );

    it('keeps the step link in the inspector summary selecting the step in place', async () => {
      const user = userEvent.setup();
      mockRunningTrace();
      const { router } = renderTraceRoutes([
        { pathname: `/traces/${TRACE_ONE.id}`, search: `?project_id=${PROJECT_ID}`, state: { returnTo } },
      ]);

      const inspector = await screen.findByRole('complementary', { name: 'Inspector' });
      await user.click(await within(inspector).findByRole('button', { name: 'Jump to model.call' }));

      expectStepInInspector(router, 'model', 'model.call');
      expect(sectionTab('Execution')).toHaveAttribute('aria-selected', 'true');
    });
  });

  it('opens the tab from the URL at narrow width and goes back to Steps', async () => {
    const user = userEvent.setup();
    setMatchMediaMatches(false);
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes([`/traces/${TRACE_ONE.id}?tab=metrics`]);

    expect(await screen.findByRole('heading', { name: 'Metrics' })).toBeInTheDocument();
    expect(sectionTab('Metrics')).toHaveAttribute('aria-selected', 'true');

    await user.click(sectionTab('Steps'));
    expect(currentSearch(router).has('tab')).toBe(false);
    expect(sectionTab('Steps')).toHaveAttribute('aria-selected', 'true');
  });
});

describe('TraceDetailPage running clock (#668)', () => {
  const START_MS = Date.parse('2026-03-14T10:00:00.000Z');
  const at = (ms: number) => new Date(START_MS + ms).toISOString();

  /** Steps without a recorded duration, so the page derives every value. */
  function withoutLatency(spans: Span[]): Span[] {
    return spans.map((span) => ({ ...span, latency_ms: undefined }));
  }

  /** A root step and a child that starts 1 s later; neither has ended. */
  function runningSpans(): Span[] {
    return withoutLatency([
      createSpan({ span_id: 'root', name: 'agent.run', kind: 'AGENT', status: 'STARTED', started_at: at(0) }),
      createSpan({
        span_id: 'child',
        name: 'tool_in_flight',
        kind: 'TOOL',
        status: 'STARTED',
        parent_span_id: 'root',
        started_at: at(1000),
      }),
    ]);
  }

  /** An approval wait that the root step entered 45 s after the start and that is still open. */
  const OPEN_WAIT = createTimelineEvent({
    id: 'wait-approval',
    span_id: 'root',
    span_name: 'agent.run',
    event_type: 'wait',
    timestamp: at(45_000),
    payload: { wait_kind: 'human_approval', phase: 'entered', wait_id: 'approval-1' },
  });

  /** Serves the trace; every span fetch returns equal data and the live poll finds no new events. */
  function mockTrace(
    status: 'RUNNING' | 'COMPLETED' | 'FAILED',
    spans: Span[],
    events: TimelineEvent[] = [],
    detail: Partial<TraceDetail> = {}
  ) {
    fetchMock.mockImplementation(
      buildFetchHandler({
        detail: () =>
          jsonResponse({
            ...TRACE_DETAIL,
            status,
            started_at: at(0),
            ended_at: status === 'RUNNING' ? undefined : at(2000),
            error_count: 0,
            ...detail,
          }),
        spans: () => jsonResponse({ spans }),
        timeline: (url) =>
          jsonResponse({
            events: url.searchParams.has('after') ? [] : events,
            trace_status: status,
            has_more: false,
            poll_cursor: 'cursor-1',
          }),
      })
    );
  }

  /** Sets the page clock, then fetches the spans again; the fetch returns equal spans. */
  async function refetchSpansAt(queryClient: ReturnType<typeof renderTraceRoutes>['queryClient'], ms: number) {
    vi.setSystemTime(START_MS + ms);
    await act(async () => {
      await queryClient.refetchQueries({ queryKey: ['spans', TRACE_ONE.id] });
    });
  }

  const steps = () => screen.getByRole('region', { name: 'Execution steps' });
  const tickLabels = () =>
    Array.from(within(steps()).getByTestId('time-axis').children).map((tick) => tick.textContent);
  const headerDuration = () =>
    screen.getByText('Duration', { selector: 'dt' }).nextElementSibling?.textContent;
  const rowDurations = () =>
    Array.from(steps().querySelectorAll('[data-testid="step-bar"]')).map(
      (bar) => bar.parentElement?.nextElementSibling?.textContent
    );
  const sectionTab = (name: string) =>
    within(screen.getByRole('tablist', { name: 'Trace detail sections' })).getByRole('tab', { name });
  /** The Running state panel shows each value under its label. */
  const runningState = () =>
    Object.fromEntries(
      ['Runtime', 'Inactivity', 'Open duration'].map((label) => [
        label,
        screen.getByText(label, { selector: 'div' }).nextElementSibling?.textContent,
      ])
    );

  it('moves running steps, the axis end, and the trace duration to each span fetch', async () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(START_MS + 105_000);
    mockTrace('RUNNING', runningSpans());

    const { queryClient } = renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await screen.findByRole('button', { name: 'Select step tool_in_flight' });
    expect(rowDurations()).toEqual(['1m 45s', '1m 44s']);
    expect(tickLabels()).toEqual(['0ms', '26.3s', '52.5s', '1.3m', '1.8m']);
    expect(headerDuration()).toBe('1m 45s');

    // One poll interval later the poll returns the same spans.
    await refetchSpansAt(queryClient, 105_000 + RUNNING_SPANS_REFRESH_INTERVAL_MS);

    await waitFor(() => expect(rowDurations()).toEqual(['2m 00s', '1m 59s']));
    expect(countSpanRequests()).toBe(2);
    expect(tickLabels()).toEqual(['0ms', '30.0s', '1.0m', '1.5m', '2.0m']);
    expect(headerDuration()).toBe('2m 00s');
  });

  it('measures the Running state panel to the same time as the trace duration', async () => {
    const user = userEvent.setup();
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(START_MS + 105_000);
    mockTrace('RUNNING', runningSpans(), [OPEN_WAIT]);

    const { queryClient } = renderTraceRoutes([`/traces/${TRACE_ONE.id}?tab=metrics`]);

    await screen.findByText('Open duration');
    const atFirstFetch = { Runtime: '1m 45s', Inactivity: '1m 00s', 'Open duration': '1m 00s' };
    expect(runningState()).toEqual(atFirstFetch);
    expect(headerDuration()).toBe('1m 45s');

    // Ten seconds pass without a span fetch; switching tabs renders the panel again.
    vi.setSystemTime(START_MS + 115_000);
    await user.click(sectionTab('Execution'));
    await user.click(sectionTab('Metrics'));
    await screen.findByText('Open duration');
    expect(runningState()).toEqual(atFirstFetch);
    expect(headerDuration()).toBe('1m 45s');

    await refetchSpansAt(queryClient, 120_000);

    await waitFor(() => expect(headerDuration()).toBe('2m 00s'));
    expect(runningState()).toEqual({ Runtime: '2m 00s', Inactivity: '1m 15s', 'Open duration': '1m 15s' });
  });

  it('moves the end of the Events timeline of a running trace to each span fetch', async () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(START_MS + 105_000);
    mockTrace('RUNNING', runningSpans(), [OPEN_WAIT]);

    const { queryClient } = renderTraceRoutes([`/traces/${TRACE_ONE.id}?tab=events`]);

    const timeline = await screen.findByRole('tabpanel');
    expect(await within(timeline).findByText('1m 45s')).toBeInTheDocument();
    // The first live poll gives the events a new list. Let it land before the
    // clock moves, so only the span fetch can move the axis.
    await waitFor(() => expect(countRequests(/\/events$/, 'after')).toBeGreaterThanOrEqual(3));
    expect(within(timeline).getByText('1m 45s')).toBeInTheDocument();

    await refetchSpansAt(queryClient, 120_000);

    expect(await within(timeline).findByText('2m 00s')).toBeInTheDocument();
    expect(within(timeline).queryByText('1m 45s')).not.toBeInTheDocument();
  });

  it('does not poll or change a finished trace, also with a step left open', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.setSystemTime(START_MS + 105_000);
    mockTrace(
      'COMPLETED',
      withoutLatency([
        createSpan({ span_id: 'root', name: 'agent.run', started_at: at(0), ended_at: at(2000) }),
        createSpan({
          span_id: 'child',
          name: 'tool_left_open',
          status: 'STARTED',
          parent_span_id: 'root',
          started_at: at(1000),
        }),
      ])
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await screen.findByRole('button', { name: 'Select step tool_left_open' });
    const before = { rows: rowDurations(), ticks: tickLabels(), header: headerDuration() };
    expect(before.header).toBe('2.00s');

    await act(async () => {
      await vi.advanceTimersByTimeAsync(RUNNING_SPANS_REFRESH_INTERVAL_MS * 2);
    });

    expect(countSpanRequests()).toBe(1);
    expect({ rows: rowDurations(), ticks: tickLabels(), header: headerDuration() }).toEqual(before);
  });

  describe('a step left open in a finished trace (#669)', () => {
    /** A root step that ended at 2 s and a child that started at 1 s and was never closed. */
    function spansWithOpenStep(rootStatus: Span['status']): Span[] {
      return withoutLatency([
        createSpan({ span_id: 'root', name: 'agent.run', status: rootStatus, started_at: at(0), ended_at: at(2000) }),
        createSpan({
          span_id: 'child',
          name: 'tool_left_open',
          status: 'STARTED',
          parent_span_id: 'root',
          started_at: at(1000),
        }),
      ]);
    }

    /** Opens the page with the clock `ms` after the trace start, as a reload does. */
    async function openAt(ms: number, search: string, stepName = 'tool_left_open') {
      vi.setSystemTime(START_MS + ms);
      const view = renderTraceRoutes([`/traces/${TRACE_ONE.id}${search}`]);
      await screen.findAllByText(stepName);
      return view;
    }

    const inspector = () => within(screen.getByRole('complementary', { name: 'Inspector' }));
    const inspectorDuration = () => inspector().getByText('duration derived').previousSibling?.textContent;
    const stepBarColors = () =>
      Array.from(steps().querySelectorAll<HTMLElement>('[data-testid="step-bar"]'), (bar) => bar.style.background);
    /** Each "Latency by span" row as its cells: name, bar, duration, share. */
    const latencyRows = () =>
      Array.from(
        screen.getByRole('heading', { name: 'Latency by span' }).closest('section')!.querySelectorAll('.grid'),
        (row) => Array.from(row.children, (cell) => cell.textContent)
      );
    const spanSignal = (label: string) => screen.getByText(label).nextElementSibling?.textContent;

    it('measures the open step to the trace end and marks it not closed, at every reload', async () => {
      vi.useFakeTimers({ toFake: ['Date'] });
      const lateStep = createSpan({
        span_id: 'late',
        name: 'opened_after_the_end',
        status: 'STARTED',
        parent_span_id: 'root',
        started_at: at(2500),
      });
      mockTrace('COMPLETED', [...spansWithOpenStep('COMPLETED'), ...withoutLatency([lateStep])]);
      const atTraceEnd = {
        // A step that opens after the trace end has no duration.
        rows: ['2.00s', '1.00s', '—'],
        ticks: ['0ms', '500ms', '1.0s', '1.5s', '2.0s'],
        inspector: '1.00s',
      };
      const read = () => ({ rows: rowDurations(), ticks: tickLabels(), inspector: inspectorDuration() });

      const first = await openAt(105_000, '?span=child');
      expect(read()).toEqual(atTraceEnd);
      // The step does not look live, and the derived tags say where it is measured to.
      expect(inspector().getByText('Not closed')).toBeInTheDocument();
      expect(inspector().queryByText('Running')).not.toBeInTheDocument();
      expect(inspector().getByText('duration derived')).toHaveAttribute(
        'title',
        'No end recorded; measured to the trace end.'
      );
      expect(within(steps()).getByText('derived')).toHaveAttribute(
        'title',
        expect.stringContaining('A step with no recorded end is measured to the trace end.')
      );
      // The open steps keep their kind color, not the live accent.
      expect(stepBarColors().slice(1)).toEqual(['var(--bar)', 'var(--bar)']);
      first.unmount();

      await openAt(705_000, '?span=child');
      expect(read()).toEqual(atTraceEnd);
    });

    it('measures the open step of a failed trace without an end to its last activity in Metrics', async () => {
      vi.useFakeTimers({ toFake: ['Date'] });
      mockTrace('FAILED', spansWithOpenStep('FAILED'), [], { ended_at: undefined });
      const toLastActivity = {
        latency: [
          ['agent.run', '', '2.00s', '67%'],
          ['tool_left_open', '', '1.00s', '33%'],
        ],
        total: '3.00s',
        average: '1.50s',
        // The open step is not counted as running.
        running: '0',
        header: 'No end time',
      };
      const read = () => ({
        latency: latencyRows(),
        total: spanSignal('Span latency'),
        average: spanSignal('Avg span latency'),
        running: spanSignal('Running'),
        header: headerDuration(),
      });

      const first = await openAt(105_000, '?tab=metrics');
      expect(read()).toEqual(toLastActivity);
      first.unmount();

      await openAt(705_000, '?tab=metrics');
      expect(read()).toEqual(toLastActivity);
    });

    it('keeps the open steps of a running trace live', async () => {
      vi.useFakeTimers({ toFake: ['Date'] });
      mockTrace('RUNNING', runningSpans());

      await openAt(105_000, '?span=child', 'tool_in_flight');

      expect(inspector().getByText('Running')).toBeInTheDocument();
      expect(inspector().queryByText('Not closed')).not.toBeInTheDocument();
      expect(stepBarColors()[1]).toBe('var(--accent)');
    });
  });
});
