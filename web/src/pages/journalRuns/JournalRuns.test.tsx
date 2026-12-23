import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Run, RunDetail, RunStep, Span } from '../../api/client';
import { setMatchMediaMatches } from '../../test/matchMedia';
import {
  TRACE_DETAIL,
  buildFetchHandler,
  createDeferredResponse,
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

function runDetail(overrides: Partial<RunDetail> = {}): RunDetail {
  return { ...RUN, steps: STEPS, gates: [], ...overrides };
}

/** A finished run whose second step is in doubt, until its late result arrives. */
function finishedRun(lateResult: boolean): RunDetail {
  const settled = step(2, { tool: 'merge_pull_request', effect: 'write' });
  return runDetail({
    status: 'completed',
    ended_at: '2026-12-16T10:00:10.000Z',
    steps: lateResult ? [STEPS[0], settled, STEPS[2]] : STEPS,
  });
}

const conflict = () =>
  jsonResponse({ code: 'engine_conflict', message: 'Another server has the file.' }, 409);

let fetchMock: ReturnType<typeof vi.fn>;

/** A server in SQLite mode, whose trace TRACE_DETAIL is the trace of RUN. */
function serve(
  overrides: {
    /** The answer of GET /v1/runs/{id}. */
    run?: () => Response | Promise<Response>;
    runs?: (url: URL) => Response | Promise<Response>;
    payload?: (url: URL) => Response;
    spans?: () => Span[];
    steps?: RunStep[];
    traceStatus?: 'RUNNING' | 'COMPLETED';
  } = {}
) {
  const platform = buildFetchHandler({
    timeline: () =>
      jsonResponse({
        events: [],
        trace_status: overrides.traceStatus ?? 'RUNNING',
        has_more: false,
      }),
    detail: () =>
      jsonResponse({
        ...TRACE_DETAIL,
        ended_at: overrides.traceStatus === 'COMPLETED' ? TRACE_DETAIL.ended_at : undefined,
        status: overrides.traceStatus ?? 'RUNNING',
        run_id: RUN_ID,
      }),
    spans: () =>
      jsonResponse({
        spans: overrides.spans?.() ?? [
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
    if (url.searchParams.has('source_run_id')) {
      return jsonResponse({ runs: [], total: 0 });
    }
    if (url.pathname === '/v1/runs') {
      return overrides.runs?.(url) ?? jsonResponse({ runs: LISTED_RUNS, total: 2 });
    }
    if (url.pathname === `/v1/runs/${RUN_ID}`) {
      return overrides.run?.() ?? jsonResponse(runDetail({ steps: overrides.steps ?? STEPS }));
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
  vi.useRealTimers();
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

  it('shows a run whose agent is gone as inactive, measured up to its last activity', async () => {
    const user = userEvent.setup();
    const gone = { status: 'inactive', last_call_at: '2026-12-16T10:00:20.000Z' } as const;
    serve({
      runs: () => jsonResponse({ runs: [{ ...LISTED_RUNS[0], ...gone }], total: 1 }),
      run: () =>
        jsonResponse(
          runDetail({
            ...gone,
            steps: [
              step(1, {
                started_at: '2026-12-16T10:00:20.000Z',
                ended_at: '2026-12-16T10:00:25.000Z',
              }),
            ],
          })
        ),
    });

    renderTraceRoutes(['/engine/runs']);
    const row = (await screen.findByRole('link', { name: 'release-agent Gateway' })).closest('tr')!;
    expect(within(row).getByText('Inactive')).toBeInTheDocument();
    expect(within(row).getByText('20.00s')).toBeInTheDocument();

    await user.click(within(row).getByRole('link'));
    const panel = await screen.findByRole('complementary', { name: 'Selected run' });
    expect(await within(panel).findByText(/^No agent is connected to this run/)).toHaveTextContent(
      'so a call that belongs to it can go on with it'
    );
    expect(within(panel).getByText('Inactive')).toBeInTheDocument();
    expect(within(panel).getByText('25.00s')).toBeInTheDocument();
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
    expect(notice).toHaveTextContent(
      'Continua denies the same call in this run until the result arrives'
    );
  });

  it('shows how to undo each write', async () => {
    const write = (seq: number, overrides: Partial<RunStep>) =>
      step(seq, { tool: 'merge', effect: 'write', ...overrides });
    const spec = { idempotent: false, policy_version: 1 };
    const call = { ...spec, server: 'github', tool: 'revert' };
    serve({
      steps: [
        write(1, {
          undo_state: 'available',
          undo_spec: { ...call, args: { value: { token: 'secret-7' }, size_bytes: 20 } },
        }),
        write(2, {
          undo_state: 'manual',
          undo_spec: { ...spec, instruction: '🎉'.repeat(1000) },
        }),
        write(3, {
          undo_state: 'manual',
          undo_spec: { ...spec, instruction: 'Ask Ann.', reason: 'The tool reported an error.' },
        }),
        write(4, { undo_state: 'irreversible', undo_spec: spec }),
        write(5, {}),
        write(6, { undo_state: 'done', undo_spec: { ...call, args: { value: {}, size_bytes: 2 } } }),
        write(7, { undo_state: 'done', undo_spec: { ...spec, instruction: 'Ask Ann.' } }),
        write(8, { undo_state: 'done', undo_spec: spec }),
      ],
    });

    renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);

    const steps = within(await screen.findByRole('list', { name: 'Run steps' }));
    const rows = steps.getAllByRole('link');
    expect(rows[0]).toHaveTextContent('Undo: github/revert');
    expect(rows[0].outerHTML).not.toContain('secret-7');
    const cut = `Undo by hand: ${'🎉'.repeat(286)}…`;
    expect(within(rows[1]).getByText(cut)).toHaveAttribute('title', cut);
    expect(rows[2]).toHaveTextContent('Undo by hand: Ask Ann. The tool reported an error.');
    expect(rows[3]).toHaveTextContent('Cannot be undone');
    expect(rows[4]).not.toHaveTextContent(/undo/i);
    expect(rows[5]).toHaveTextContent('Undone');
    expect(rows[5]).not.toHaveTextContent('github/revert');
    expect(rows[6]).toHaveTextContent('Undone by hand: Ask Ann.');
    expect(rows[7]).toHaveTextContent('Undone by hand');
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

describe('the panel of the selected run', () => {
  const findPanel = async () =>
    within(await screen.findByRole('complementary', { name: 'Selected run' }));
  const runPath = `/v1/runs/${RUN_ID}`;

  it('shows the late result of a step in doubt after the run ended, and then stops polling', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let lateResult = false;
    serve({ run: () => jsonResponse(finishedRun(lateResult)) });

    renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);
    const panel = await findPanel();
    await panel.findByRole('region', { name: 'Steps in doubt' });
    lateResult = true;
    await act(() => vi.advanceTimersByTimeAsync(15_000));

    expect(panel.queryByRole('region', { name: 'Steps in doubt' })).not.toBeInTheDocument();
    expect(
      panel.getByRole('link', { name: /merge_pull_request.*Completed/ })
    ).toBeInTheDocument();
    const requests = getRequests(fetchMock, runPath).length;
    await act(() => vi.advanceTimersByTimeAsync(60_000));
    expect(getRequests(fetchMock, runPath)).toHaveLength(requests);
  });

  it('offers a retry when the run does not load, and keeps its button during the retry', async () => {
    const user = userEvent.setup();
    const retried = createDeferredResponse();
    let fail = true;
    serve({ run: () => (fail ? conflict() : retried.promise) });

    renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);

    const panel = await findPanel();
    const alert = await panel.findByRole('alert');
    expect(alert).toHaveTextContent('Could not load the run: Another server has the file.');
    fail = false;
    const retry = within(alert).getByRole('button', { name: 'Retry' });
    await user.click(retry);
    expect(await within(alert).findByText('Loading the run…')).toBeInTheDocument();
    expect(retry).toBeEnabled();
    expect(retry).toHaveFocus();

    retried.resolve(jsonResponse(runDetail()));
    expect(await panel.findByRole('list', { name: 'Run steps' })).toBeInTheDocument();
  });

  it.each([
    [400, 'Invalid format for parameter id: invalid UUID length: 10'],
    [404, 'No such run in the journal'],
  ])('says that the run of the URL was not found (%i)', async (status, message) => {
    serve({ run: () => jsonResponse({ code: 'error', message }, status) });

    renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);

    const panel = await findPanel();
    expect(await panel.findByRole('heading', { name: 'Run not found' })).toBeInTheDocument();
    expect(panel.queryByText(message, { exact: false })).not.toBeInTheDocument();
    expect(panel.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('clamps a long error of the run and shows all of it on request', async () => {
    vi.stubGlobal('ResizeObserver', undefined); // jsdom has no layout: the clamp keeps its button
    const user = userEvent.setup();
    const error = 'Traceback line\n'.repeat(500);
    serve({ run: () => jsonResponse(runDetail({ status: 'failed', error })) });

    renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);

    const panel = await findPanel();
    const showAll = await panel.findByRole('button', { name: 'Show all of the error' });
    await user.click(showAll);
    expect(showAll).toHaveAttribute('aria-expanded', 'true');
  });

  it('polls the run without the values of its steps', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    serve();

    renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);
    await screen.findByRole('list', { name: 'Run steps' });
    await act(() => vi.advanceTimersByTimeAsync(15_000));

    const reads = getRequests(fetchMock, `/v1/runs/${RUN_ID}`);
    expect(reads.length).toBeGreaterThan(1);
    expect(reads.every((url) => url.searchParams.get('include_values') === 'false')).toBe(true);
  });

  it('scrolls the pane to where it was when the user comes back from a step', async () => {
    setMatchMediaMatches(true);
    const user = userEvent.setup();
    serve();
    const pane = async () => {
      const steps = await screen.findByRole('list', { name: 'Run steps' });
      return steps.closest('aside')!.firstElementChild!;
    };

    const { router } = renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);
    (await pane()).scrollTop = 420;
    await user.click(await screen.findByRole('link', { name: /get_issue/ }));
    await screen.findByRole('button', { name: 'Load full output' });
    await act(() => router.navigate(-1));

    expect((await pane()).scrollTop).toBe(420);
    await act(() => router.navigate(`/engine/runs?run=${RUN_ID}&offset=0`));
    await act(() => router.navigate('/traces'));
    await act(() => router.navigate(`/engine/runs?run=${RUN_ID}`));
    expect((await pane()).scrollTop, 'a new visit starts at the top').toBe(0);
  });

  it('returns the focus to the row of the run when it closes', async () => {
    const user = userEvent.setup();
    serve();

    renderTraceRoutes(['/engine/runs']);
    const row = await screen.findByRole('link', { name: 'release-agent Gateway' });
    await user.click(row);
    await user.click(await screen.findByRole('button', { name: 'Close panel' }));

    expect(screen.queryByRole('complementary', { name: 'Selected run' })).not.toBeInTheDocument();
    expect(row).toHaveFocus();
  });

  it('moves the focus to the selected tab when the list does not show the closed run', async () => {
    const user = userEvent.setup();
    serve({ runs: () => jsonResponse({ runs: [LISTED_RUNS[1]], total: 1 }) });

    renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);
    const tab = await screen.findByRole('tab', { name: 'All 1' });
    await user.click(await screen.findByRole('button', { name: 'Close panel' }));

    expect(screen.queryByRole('complementary', { name: 'Selected run' })).not.toBeInTheDocument();
    expect(tab).toHaveFocus();
  });

  describe('below the list, on a narrow screen', () => {
    let scrollIntoView: ReturnType<typeof vi.fn>;

    beforeEach(() => {
      setMatchMediaMatches(false);
      scrollIntoView = vi.fn();
      HTMLElement.prototype.scrollIntoView = scrollIntoView; // jsdom has none
    });

    it('scrolls into view again when the run of a clicked row has loaded, and not on a poll', async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
      const run = createDeferredResponse();
      let first = true;
      serve({
        run: () => {
          const answer = first ? run.promise : jsonResponse(runDetail());
          first = false;
          return answer;
        },
      });

      renderTraceRoutes(['/engine/runs']);
      await user.click(await screen.findByRole('link', { name: 'release-agent Gateway' }));
      expect(await screen.findByText('Loading the run…')).toBeInTheDocument();
      expect(scrollIntoView).toHaveBeenCalledTimes(1);

      run.resolve(jsonResponse(runDetail()));
      await screen.findByRole('list', { name: 'Run steps' });
      expect(scrollIntoView).toHaveBeenCalledTimes(2);

      await act(() => vi.advanceTimersByTimeAsync(5_000));
      expect(getRequests(fetchMock, runPath)).toHaveLength(2);
      expect(scrollIntoView).toHaveBeenCalledTimes(2);
    });

    it('waits for the list too, because its rows push the panel down', async () => {
      const list = createDeferredResponse();
      serve({ runs: () => list.promise });

      renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);
      await screen.findByRole('list', { name: 'Run steps' });
      expect(scrollIntoView).toHaveBeenCalledTimes(1);

      list.resolve(jsonResponse({ runs: LISTED_RUNS, total: 2 }));
      await screen.findByRole('table');
      expect(scrollIntoView).toHaveBeenCalledTimes(2);
    });

    it('scrolls into view when a retry loads the run', async () => {
      const user = userEvent.setup();
      const retried = createDeferredResponse();
      let fail = true;
      serve({ run: () => (fail ? conflict() : retried.promise) });

      renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);
      await screen.findByRole('table');
      fail = false;
      await user.click(await screen.findByRole('button', { name: 'Retry' }));
      await screen.findByText('Loading the run…');
      scrollIntoView.mockClear();

      retried.resolve(jsonResponse(runDetail()));
      await screen.findByRole('list', { name: 'Run steps' });
      expect(scrollIntoView).toHaveBeenCalledTimes(1);
    });

    it('stays where the user scrolled while the run loaded', async () => {
      const run = createDeferredResponse();
      serve({ run: () => run.promise });

      renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);
      await screen.findByRole('table');
      expect(scrollIntoView).toHaveBeenCalledTimes(1);
      fireEvent.wheel(window);

      run.resolve(jsonResponse(runDetail()));
      await screen.findByRole('list', { name: 'Run steps' });
      expect(scrollIntoView).toHaveBeenCalledTimes(1);
    });
  });
});

describe('a journal run on its trace page', () => {
  const inspector = () => screen.getByRole('complementary', { name: 'Inspector' });

  it('shows the arguments that a person edited next to those of the agent', async () => {
    const edited = step(1, {
      input: { value: { pr: 1 }, size_bytes: 8 },
      effective_input: { value: { pr: 2 }, size_bytes: 8 },
    });
    serve({ run: () => jsonResponse(runDetail({ steps: [edited] })) });
    renderTraceRoutes([`/traces/${TRACE_DETAIL.id}?span=span-1`]);

    const table = await screen.findByRole('table', { name: 'Edited arguments' });
    expect(within(table).getAllByRole('row')[1]).toHaveTextContent('$.pr12');
    expect(inspector()).toContainElement(table);
    expect(within(inspector()).getByText('edited arguments')).toBeInTheDocument();
  });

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

  it('is inactive when the agent of its run is gone, and runs again with the next agent', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let status: Run['status'] = 'inactive';
    serve({
      run: () =>
        jsonResponse(runDetail({ status, last_call_at: '2026-12-16T10:00:20.000Z', steps: [step(1)] })),
    });

    renderTraceRoutes([`/traces/${TRACE_DETAIL.id}`]);

    expect(await screen.findByText(/^No agent is connected to this run/)).toBeInTheDocument();
    expect(screen.getByText('Inactive')).toBeInTheDocument();
    expect(screen.queryByText(/Actively executing/)).not.toBeInTheDocument();

    status = 'open';
    await act(() => vi.advanceTimersByTimeAsync(15_000));
    expect(screen.queryByText(/^No agent is connected to this run/)).not.toBeInTheDocument();
    expect(screen.queryByText('Inactive')).not.toBeInTheDocument();
  });

  it('is measured up to the last span of an agent that went on after its last call', async () => {
    const at = (time: string) => `2026-03-14T${time}.000Z`;
    serve({
      run: () =>
        jsonResponse(
          runDetail({ status: 'inactive', created_at: at('10:00:00'), last_call_at: at('10:00:20'), steps: [] })
        ),
      spans: () => [
        createSpan({ span_id: 'span-1', started_at: at('10:00:20'), ended_at: at('10:00:21') }),
        createSpan({ span_id: 'span-2', started_at: at('10:01:00'), ended_at: at('10:02:00') }),
      ],
    });

    renderTraceRoutes([`/traces/${TRACE_DETAIL.id}`]);

    await screen.findByText(/^No agent is connected to this run/);
    const duration = screen.getByTitle('Computed from the trace start and end timestamps.');
    expect(duration).toHaveTextContent('2m');
  });

  it('shows the late result of a step in doubt after the trace ended', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let lateResult = false;
    serve({
      run: () => jsonResponse(finishedRun(lateResult)),
      traceStatus: 'COMPLETED',
      spans: () => [
        createSpan({
          span_id: 'span-2',
          name: 'github/merge_pull_request',
          status: lateResult ? 'COMPLETED' : 'STARTED',
        }),
      ],
    });

    renderTraceRoutes([`/traces/${TRACE_DETAIL.id}?span=span-2`]);
    await screen.findByRole('region', { name: 'Steps in doubt' });
    const tracePath = `/api/traces/${TRACE_DETAIL.id}`;
    const before = (path: string) => getRequests(fetchMock, path).length;
    const [traces, events] = [before(tracePath), before(`${tracePath}/events`)];
    lateResult = true;
    await act(() => vi.advanceTimersByTimeAsync(15_000));

    expect(screen.queryByRole('region', { name: 'Steps in doubt' })).not.toBeInTheDocument();
    expect(await within(inspector()).findByText('OK')).toBeInTheDocument();
    expect(getRequests(fetchMock, tracePath).length).toBe(traces + 1);
    expect(getRequests(fetchMock, `${tracePath}/events`).length).toBe(events + 1);
  });

  it('says that a step in doubt is not marked when the run does not load', async () => {
    const user = userEvent.setup();
    let fail = true;
    serve({ run: () => (fail ? conflict() : jsonResponse(runDetail())) });

    renderTraceRoutes([`/traces/${TRACE_DETAIL.id}`]);

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('Could not load the run of this trace.');
    fail = false;
    await user.click(within(alert).getByRole('button', { name: 'Retry' }));
    expect(await screen.findByRole('region', { name: 'Steps in doubt' })).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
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

  it('shows the stored digits of a large integer in the full payload', async () => {
    const user = userEvent.setup();
    serve({ payload: () => new Response('{"id":9007199254740993}') });

    renderTraceRoutes([`/traces/${TRACE_DETAIL.id}?span=span-1`]);
    await user.click(await screen.findByRole('button', { name: 'Load full output' }));

    expect(await within(inspector()).findByText('9007199254740993')).toBeInTheDocument();
    await user.click(within(inspector()).getByRole('button', { name: 'Raw JSON' }));
    expect(within(inspector()).getByText('9007199254740993')).toBeInTheDocument();
  });

  it('shows an error for a stored payload that does not match its hash', async () => {
    const user = userEvent.setup();
    const message = 'The stored value does not match its hash.';
    serve({ payload: () => jsonResponse({ code: 'payload_damaged', message }, 500) });

    renderTraceRoutes([`/traces/${TRACE_DETAIL.id}?span=span-1`]);
    await user.click(await screen.findByRole('button', { name: 'Load full output' }));

    expect(await within(inspector()).findByRole('alert')).toHaveTextContent(message);
    expect(within(inspector()).queryByRole('status')).not.toBeInTheDocument();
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
