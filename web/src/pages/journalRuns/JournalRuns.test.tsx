import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Run, RunDetail, RunStep } from '../../api/client';
import { setMatchMediaMatches } from '../../test/matchMedia';
import {
  TRACE_DETAIL,
  buildFetchHandler,
  createSpan,
  getRequests,
  jsonResponse,
  readRequestUrl,
  renderTraceRoutes,
  type RequestInput,
} from '../testUtils';

const PROJECT_ID = '11111111-1111-4111-8111-111111111111';
const RUN_ID = '22222222-2222-4222-8222-222222222222';
const FULL_SHA = 'ab'.repeat(32);
const CUT_SHA = 'cd'.repeat(32);

function step(seq: number, overrides: Partial<RunStep> = {}): RunStep {
  return {
    run_id: RUN_ID,
    seq,
    step_key: `github/tool:${seq}#1`,
    kind: 'mcp',
    server: 'github',
    tool: 'get_issue',
    effect: 'read',
    status: 'completed',
    is_error: false,
    attempt: 1,
    diverged: false,
    undo_state: 'none',
    span_id: `span-${seq}`,
    started_at: '2026-12-16T10:00:00.000Z',
    ended_at: '2026-12-16T10:00:01.500Z',
    ...overrides,
  };
}

const RUN: Run = {
  id: RUN_ID,
  project_id: PROJECT_ID,
  origin: 'gateway',
  name: 'release-agent',
  status: 'open',
  mode: 'live',
  replay_released: false,
  trace_id: TRACE_DETAIL.id,
  created_at: '2026-12-16T10:00:00.000Z',
  updated_at: '2026-12-16T10:00:00.000Z',
};

const STEPS = [
  step(1, {
    resumed: true,
    output: { sha256: FULL_SHA, size_bytes: 102_400 },
  }),
  step(2, {
    tool: 'merge_pull_request',
    effect: 'write',
    status: 'in_doubt',
    ended_at: undefined,
  }),
  step(3, {
    server: undefined,
    tool: undefined,
    step_name: 'summarize',
    is_error: true,
    output: { sha256: CUT_SHA, size_bytes: 1_048_700, truncated: true },
  }),
];

const LISTED_RUNS: Run[] = [
  { ...RUN, step_counts: { total: 3, failed: 1, in_doubt: 1 } },
  {
    ...RUN,
    id: '33333333-3333-4333-8333-333333333333',
    name: 'nightly-report',
    origin: 'sdk',
    status: 'completed',
    ended_at: '2026-12-16T10:01:05.000Z',
    step_counts: { total: 0, failed: 0, in_doubt: 0 },
  },
];

let fetchMock: ReturnType<typeof vi.fn>;

/** A server in SQLite mode, whose trace TRACE_DETAIL is the trace of RUN. */
function serve(
  overrides: {
    runs?: (url: URL) => Response;
    payload?: (url: URL) => Response;
    steps?: RunStep[];
  } = {}
) {
  const platform = buildFetchHandler({
    detail: () => jsonResponse({ ...TRACE_DETAIL, status: 'RUNNING', run_id: RUN_ID }),
    spans: () =>
      jsonResponse({
        spans: [
          createSpan({
            span_id: 'span-1',
            name: 'github/get_issue',
            has_output: true,
            output_truncated: true,
            output_original_size_bytes: 102_400,
          }),
          createSpan({ span_id: 'span-2', name: 'github/merge_pull_request', status: 'STARTED' }),
          createSpan({
            span_id: 'span-3',
            name: 'summarize',
            has_output: true,
            output_truncated: true,
          }),
        ],
      }),
    spanPayload: () => jsonResponse({ output: 'the first part' }),
  });
  fetchMock.mockImplementation(async (input: RequestInput, init?: RequestInit) => {
    const url = new URL(readRequestUrl(input), 'http://localhost');
    if (url.pathname === '/v1/engine/health') {
      return jsonResponse({ code: 'engine_unavailable', message: 'No engine.' }, 501);
    }
    if (url.pathname === '/v1/runs') {
      return overrides.runs?.(url) ?? jsonResponse({ runs: LISTED_RUNS, total: 2 });
    }
    if (url.pathname === `/v1/runs/${RUN_ID}`) {
      const run: RunDetail = { ...RUN, steps: overrides.steps ?? STEPS, gates: [] };
      return jsonResponse(run);
    }
    if (url.pathname.startsWith('/v1/payloads/')) {
      return overrides.payload?.(url) ?? jsonResponse({ body: 'the whole result' });
    }
    return platform(input, init);
  });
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

describe('journal runs on the runs page', () => {
  it('lists the new runs with their origin, status, steps, and duration', async () => {
    serve();

    renderTraceRoutes(['/engine/runs']);

    const table = await screen.findByRole('table');
    const open = within(table).getByRole('link', { name: 'release-agent Gateway' }).closest('tr')!;
    expect(within(open).getByText('Running')).toBeInTheDocument();
    expect(within(open).getByText('1 failed')).toBeInTheDocument();
    expect(within(open).getByText('1 in doubt')).toBeInTheDocument();

    const ended = within(table).getByRole('link', { name: 'nightly-report SDK' }).closest('tr')!;
    expect(within(ended).getByText('Completed')).toBeInTheDocument();
    expect(within(ended).getByText('1m 05s')).toBeInTheDocument();
    expect(within(ended).queryByText(/in doubt/)).not.toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'All 2' })).toBeInTheDocument();
  });

  it('keeps the status tab in the URL and asks the server for that status', async () => {
    const user = userEvent.setup();
    serve({
      runs: (url) =>
        url.searchParams.get('status') === 'failed'
          ? jsonResponse({ runs: [], total: 0 })
          : jsonResponse({ runs: LISTED_RUNS, total: 2 }),
    });

    const { router } = renderTraceRoutes(['/engine/runs?offset=0']);
    await screen.findByRole('table');
    await user.click(screen.getByRole('tab', { name: 'Failed' }));

    expect(
      await screen.findByRole('heading', { name: 'No runs match this filter' })
    ).toBeInTheDocument();
    expect(router.state.location.search).toBe('?status=failed');
  });

  it('keeps the list on screen when the window gets the focus again', async () => {
    serve();

    renderTraceRoutes(['/engine/runs']);
    const table = await screen.findByRole('table');
    act(() => {
      window.dispatchEvent(new Event('visibilitychange'));
    });

    await waitFor(() => expect(getRequests(fetchMock, '/v1/runs')).toHaveLength(2));
    expect(table).toBeInTheDocument();
    expect(getRequests(fetchMock, '/v1/engine/health')).toHaveLength(1);
  });

  it('shows a load error with a retry', async () => {
    const user = userEvent.setup();
    let fail = true;
    serve({
      runs: () =>
        fail
          ? jsonResponse({ code: 'engine_conflict', message: 'The file is too new.' }, 409)
          : jsonResponse({ runs: LISTED_RUNS, total: 2 }),
    });

    renderTraceRoutes(['/engine/runs']);

    expect(await screen.findByRole('alert')).toHaveTextContent('The file is too new.');
    fail = false;
    await user.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByRole('table')).toBeInTheDocument();
  });

  it('shows the steps of the selected run and explains a step in doubt', async () => {
    const user = userEvent.setup();
    serve();

    const { router } = renderTraceRoutes(['/engine/runs']);
    await user.click(await screen.findByRole('link', { name: 'release-agent Gateway' }));

    expect(router.state.location.search).toBe(`?run=${RUN_ID}`);
    const panel = await screen.findByRole('complementary', { name: 'Selected run' });
    const steps = within(await within(panel).findByRole('list', { name: 'Run steps' }));
    expect(steps.getAllByRole('link').map((link) => link.textContent)).toEqual([
      '1 github/get_issue read resumed 1.50s Completed',
      '2 github/merge_pull_request write  In doubt',
      '3 summarize read 1.50s Error result',
    ]);

    const notice = within(panel).getByRole('region', { name: 'Steps in doubt' });
    expect(notice).toHaveTextContent('1 step in doubt');
    expect(notice).toHaveTextContent('2 github/merge_pull_request');
    expect(notice).toHaveTextContent('This write may have run');
    expect(notice).toHaveTextContent('will not run it again by itself');
  });

  it.each([true, false])('opens the span of a step from its row (wide screen: %s)', async (wide) => {
    setMatchMediaMatches(wide);
    HTMLElement.prototype.scrollIntoView = vi.fn(); // jsdom has none
    const user = userEvent.setup();
    serve();

    const { router } = renderTraceRoutes([`/engine/runs?project_id=${PROJECT_ID}&run=${RUN_ID}`]);
    await user.click(await screen.findByRole('link', { name: /merge_pull_request/ }));

    expect(
      await screen.findByRole('heading', { level: 2, name: 'github/merge_pull_request' })
    ).toBeInTheDocument();
    expect(router.state.location.pathname).toBe(`/traces/${TRACE_DETAIL.id}`);
    expect(router.state.location.search).toBe(`?span=span-2&project_id=${PROJECT_ID}`);
    expect(screen.getByRole('link', { name: '← Engine Runs' })).toHaveAttribute(
      'href',
      `/engine/runs?project_id=${PROJECT_ID}&run=${RUN_ID}`
    );
  });
});

describe('a journal run on its trace page', () => {
  const inspector = () => screen.getByRole('complementary', { name: 'Inspector' });

  it('links to the run, and shows its steps in doubt and what a step did', async () => {
    const user = userEvent.setup();
    serve();

    renderTraceRoutes([`/traces/${TRACE_DETAIL.id}?span=span-1`]);

    expect(await screen.findByRole('link', { name: 'Open run' })).toHaveAttribute(
      'href',
      `/engine/runs?run=${RUN_ID}`
    );
    expect(await within(inspector()).findByText('resumed')).toBeInTheDocument();
    expect(within(inspector()).getByText('run step 1')).toBeInTheDocument();

    const notice = screen.getByRole('region', { name: 'Steps in doubt' });
    expect(notice).toHaveTextContent('This write may have run');
    await user.click(within(notice).getByRole('button', { name: 'Open step 2 github/merge_pull_request' }));
    await within(inspector()).findByRole('heading', { level: 2, name: 'github/merge_pull_request' });
    expect(within(inspector()).getByText('In doubt')).toBeInTheDocument();
    expect(within(inspector()).getByText('write')).toBeInTheDocument();
  });

  it('loads the full payload of a truncated step from the journal', async () => {
    const user = userEvent.setup();
    serve();

    renderTraceRoutes([`/traces/${TRACE_DETAIL.id}?span=span-1`]);

    const load = await screen.findByRole('button', { name: 'Load full output' });
    expect(within(inspector()).getByText('the first part')).toBeInTheDocument();
    expect(getRequests(fetchMock, `/v1/payloads/${FULL_SHA}`)).toHaveLength(0);

    await user.click(load);

    expect(await within(inspector()).findByText('the whole result')).toBeInTheDocument();
    expect(within(inspector()).queryByText('the first part')).not.toBeInTheDocument();
    expect(within(inspector()).queryByText('Payload truncated')).not.toBeInTheDocument();
    expect(within(inspector()).getByRole('status')).toHaveTextContent(
      'Full output from the run journal, 100.0 KB.'
    );
    expect(getRequests(fetchMock, `/v1/payloads/${FULL_SHA}`)).toHaveLength(1);
  });

  it('says when the journal has only the start of the original', async () => {
    const user = userEvent.setup();
    serve();

    renderTraceRoutes([`/traces/${TRACE_DETAIL.id}?span=span-3`]);
    await user.click(await screen.findByRole('button', { name: 'Load full output' }));

    expect(await within(inspector()).findByRole('status')).toHaveTextContent(
      'The original output was over 8 MiB. The journal keeps only its start'
    );
  });

  it('keeps the truncated copy when the full payload does not load, and tries again', async () => {
    const user = userEvent.setup();
    let fail = true;
    serve({
      payload: () =>
        fail
          ? jsonResponse({ code: 'engine_busy', message: 'The database is busy.' }, 503)
          : jsonResponse('the whole result'),
    });

    renderTraceRoutes([`/traces/${TRACE_DETAIL.id}?span=span-1`]);
    await user.click(await screen.findByRole('button', { name: 'Load full output' }));

    expect(await within(inspector()).findByRole('alert')).toHaveTextContent('The database is busy.');
    expect(within(inspector()).getByText('the first part')).toBeInTheDocument();
    fail = false;
    await user.click(screen.getByRole('button', { name: 'Load full output' }));
    expect(await within(inspector()).findByText('the whole result')).toBeInTheDocument();
  });
});

// A write would create the engine schema and start the engine.
it('sends only reads while the user looks at runs, steps, and payloads', async () => {
  const user = userEvent.setup();
  serve();

  renderTraceRoutes(['/engine/runs']);
  await user.click(await screen.findByRole('link', { name: 'release-agent Gateway' }));
  await user.click(await screen.findByRole('link', { name: /get_issue/ }));
  await user.click(await screen.findByRole('button', { name: 'Load full output' }));
  await waitFor(() =>
    expect(getRequests(fetchMock, `/v1/payloads/${FULL_SHA}`)).toHaveLength(1)
  );

  expect(getRequests(fetchMock, '/v1/runs').length).toBeGreaterThan(0);
  const methods = fetchMock.mock.calls.map(([, init]) => (init as RequestInit | undefined)?.method);
  expect(new Set(methods)).toEqual(new Set([undefined]));
});
