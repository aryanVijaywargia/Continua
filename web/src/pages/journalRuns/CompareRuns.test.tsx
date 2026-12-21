import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { RunDetail, RunStep, Span } from '../../api/client';
import {
  buildFetchHandler,
  createSpan,
  getRequests,
  jsonResponse,
  readRequestUrl,
  renderTraceRoutes,
  type RequestInput,
} from '../testUtils';

const SOURCE_ID = '22222222-2222-4222-8222-222222222222';
const FORK_ID = '33333333-3333-4333-8333-333333333333';
const OTHER_ID = '44444444-4444-4444-8444-444444444444';
const GONE_SHA = 'ab'.repeat(32);
const URL_OF_FORK = `/engine/runs/compare?source=${SOURCE_ID}&fork=${FORK_ID}`;

function step(runId: string, seq: number, tool: string, overrides: Partial<RunStep> = {}): RunStep {
  return {
    run_id: runId,
    seq,
    step_key: `github/${tool}:hash#1`,
    args_hash: 'hash',
    kind: 'mcp',
    server: 'github',
    tool,
    effect: 'write',
    status: 'completed',
    is_error: false,
    attempt: 1,
    diverged: false,
    undo_state: 'none',
    span_id: `${runId}-${seq}`,
    started_at: '2026-12-16T10:00:00.000Z',
    ended_at: '2026-12-16T10:00:01.000Z',
    ...overrides,
  };
}

const SOURCE: RunDetail = {
  id: SOURCE_ID,
  project_id: '11111111-1111-4111-8111-111111111111',
  origin: 'gateway',
  name: 'release-agent',
  status: 'completed',
  mode: 'live',
  replay_released: false,
  trace_id: 'source-trace',
  created_at: '2026-12-16T10:00:00.000Z',
  updated_at: '2026-12-16T10:00:00.000Z',
  ended_at: '2026-12-16T10:01:00.000Z',
  gates: [],
  steps: [
    step(SOURCE_ID, 1, 'get_issue', { effect: 'read' }),
    step(SOURCE_ID, 2, 'create_issue', {
      input: { value: { title: 'Bug' }, size_bytes: 15 },
      output: { sha256: GONE_SHA, size_bytes: 20_000 },
    }),
    step(SOURCE_ID, 3, 'merge'),
  ],
};

const recorded = (seq: number) => ({ status: 'replayed', source: { run_id: SOURCE_ID, seq } }) as const;

/** Replays steps 1 and 2 with an edited output of step 2, then makes another call. */
const FORK: RunDetail = {
  ...SOURCE,
  id: FORK_ID,
  mode: 'replay',
  source_run_id: SOURCE_ID,
  replay_through_seq: 2,
  overrides: [{ seq: 2, output: { value: { id: 9 }, size_bytes: 8 } }],
  trace_id: 'fork-trace',
  steps: [
    step(FORK_ID, 1, 'get_issue', { effect: 'read', ...recorded(1) }),
    step(FORK_ID, 2, 'create_issue', {
      input: { value: { title: 'Bug' }, size_bytes: 15 },
      output: { value: { id: 9 }, size_bytes: 8 },
      ...recorded(2),
    }),
    step(FORK_ID, 3, 'close_issue'),
  ],
};

const RUNNING = { status: 'open', ended_at: undefined } as const;

let fetchMock: ReturnType<typeof vi.fn>;

/** A server with these runs, whose spans have the costs, by default 0 as the engine writes. */
function serve(
  runs: RunDetail[],
  costs: Record<string, number | undefined> = {},
  spansOf?: (run: RunDetail) => Response | Promise<Response>
) {
  const platform = buildFetchHandler();
  fetchMock.mockImplementation(async (input: RequestInput, init?: RequestInit) => {
    const { pathname } = new URL(readRequestUrl(input), 'http://localhost');
    const run = runs.find(
      ({ id, trace_id }) =>
        pathname === `/v1/runs/${id}` || pathname === `/api/traces/${trace_id}/spans`
    );
    if (run && pathname.startsWith('/v1/')) {
      return jsonResponse(run);
    }
    if (run) {
      const spans: Span[] = run.steps.map(({ span_id }) =>
        createSpan({ span_id, cost_usd: span_id in costs ? costs[span_id] : 0 })
      );
      return spansOf?.(run) ?? jsonResponse({ spans });
    }
    return pathname.startsWith('/v1/')
      ? jsonResponse({ code: 'not_found', message: 'Not found' }, 404)
      : platform(input, init);
  });
}

const findRows = async () =>
  within(await screen.findByRole('table', { name: 'Steps of both runs' }))
    .getAllByRole('row')
    .slice(1);

const stat = (label: string) => screen.getByText(label).nextElementSibling;

beforeEach(() => {
  fetchMock = vi.fn();
  vi.stubGlobal('fetch', fetchMock);
  HTMLElement.prototype.scrollIntoView = vi.fn(); // jsdom has none
  localStorage.clear();
});

afterEach(() => {
  localStorage.clear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('the compare view of a run and its fork', () => {
  it('shows the steps side by side and marks the first divergence and the fork point', async () => {
    serve([SOURCE, FORK]);

    renderTraceRoutes([URL_OF_FORK]);
    const rows = await findRows();

    expect(rows.map((row) => row.id)).toEqual(['', '', 'first-divergence', '', '']);
    expect(rows[1]).toHaveTextContent(/2 github\/create_issue.*Fork point.*2 github\/create_issue.*Edited output/);
    expect(rows[2]).toHaveTextContent('First divergence: The source run did not make this call.');
    expect(rows[3]).toHaveTextContent(/Not in this run.*3 github\/close_issue/);
    expect(rows[4]).toHaveTextContent(/3 github\/merge.*Not in this run/);
    const summary = screen.getByRole('region', { name: 'First divergence' });
    expect(summary).toHaveTextContent('First divergence at fork step 3 github/close_issue.');
    expect(summary).toHaveTextContent(
      'The fork replays steps 1 to 2 of its source run, with 1 edited output.'
    );
    expect(stat('In both runs')).toHaveTextContent('2');
    expect(stat('Only in the fork')).toHaveTextContent('1');
    expect(stat('Only in the source')).toHaveTextContent('1');
    expect(document.title).toBe('Compare · release-agent · Continua');
  });

  it('shows zero new cost for the replayed steps, as their spans recorded it', async () => {
    serve([SOURCE, FORK], { [`${SOURCE_ID}-1`]: 0.25, [`${FORK_ID}-3`]: 0.5 });

    renderTraceRoutes([URL_OF_FORK]);

    await waitFor(() => expect(stat('New cost of replayed steps')).toHaveTextContent('$0'));
    const rows = await findRows();
    await waitFor(() => expect(rows[0]).toHaveTextContent('cost $0.25'));
    expect(rows[0]).toHaveTextContent('replays step 1 · new cost $0');
    expect(rows[1]).toHaveTextContent('replays step 2 · new cost $0');
    expect(rows[3]).toHaveTextContent('cost $0.50');
    expect(rows[3]).not.toHaveTextContent('new cost');
  });

  it('does not claim zero for a replayed step whose span has a cost', async () => {
    serve([SOURCE, FORK], { [`${FORK_ID}-1`]: 0.75 });

    renderTraceRoutes([URL_OF_FORK]);

    await waitFor(() => expect(stat('New cost of replayed steps')).toHaveTextContent('$0.75'));
    expect((await findRows())[0]).toHaveTextContent('replays step 1 · new cost $0.75');
  });

  it('says that the new cost is not known when the spans do not load', async () => {
    serve([SOURCE, FORK], {}, () => jsonResponse({ code: 'not_found', message: 'No trace' }, 404));

    renderTraceRoutes([URL_OF_FORK]);

    await waitFor(() => expect(stat('New cost of replayed steps')).toHaveTextContent('not known'));
  });

  it('says "not called so far" while the fork runs, and "not in this run" once it ended', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const steps = FORK.steps.slice(0, 2);
    const lastCall = new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString();
    const runs = [SOURCE, { ...FORK, ...RUNNING, steps, last_call_at: lastCall }];
    serve(runs);

    renderTraceRoutes([URL_OF_FORK]);
    expect((await findRows())[2]).toHaveTextContent(/3 github\/merge.*Not called so far/);
    const summary = screen.getByRole('region', { name: 'First divergence' });
    expect(summary).toHaveTextContent('No divergence so far. The fork is still open.');
    expect(summary).toHaveTextContent('The fork has not made every call of the source run.');
    expect(summary).toHaveTextContent('Its last call was 3h ago.');
    expect(stat('Not called so far by the fork')).toHaveTextContent('1');

    runs[1] = { ...FORK, steps };
    await act(() => vi.advanceTimersByTimeAsync(5000));

    const rows = await findRows();
    expect(rows[2]).toHaveTextContent('The fork ended without this call. The original also did this.');
    expect(rows[3]).toHaveTextContent('Not in this run');
    expect(screen.getByText(/First divergence at source step 3/)).toBeInTheDocument();
    expect(screen.queryByText(/has not made every call/)).not.toBeInTheDocument();
  });

  it('marks an extra write of the fork while the source run is still open', async () => {
    const source = { ...SOURCE, ...RUNNING, steps: SOURCE.steps.slice(0, 2) };
    serve([source, FORK]);

    const { unmount } = renderTraceRoutes([URL_OF_FORK]);
    const rows = await findRows();

    expect(rows[2]).toHaveTextContent('First divergence: The source run has not made this call.');
    expect(rows[3]).toHaveTextContent(/Not called so far.*3 github\/close_issue/);
    expect(screen.queryByText(/No divergence/)).not.toBeInTheDocument();
    unmount();

    serve([source, { ...FORK, steps: FORK.steps.slice(0, 2) }]);
    renderTraceRoutes([URL_OF_FORK]);
    expect(
      await screen.findByText('No divergence so far. The source run is still open.')
    ).toBeInTheDocument();
  });

  it('says why a divergence gate held a write that the source run has too', async () => {
    const source = { ...SOURCE, steps: [step(SOURCE_ID, 1, 'merge', { status: 'in_doubt' })] };
    const held = step(FORK_ID, 1, 'merge', { status: 'awaiting_gate', diverged: true });
    const gate = { kind: 'divergence', run_id: FORK_ID, seq: 1 } as RunDetail['gates'][number];
    serve([source, { ...FORK, ...RUNNING, steps: [held], gates: [gate] }]);

    renderTraceRoutes([URL_OF_FORK]);

    expect((await findRows())[0]).toHaveTextContent(
      'The replay set has no recorded result for this write, so a divergence gate held it.'
    );
  });

  it('keeps a row open, and its known costs, when a poll brings the step of the fork', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const runs = [SOURCE, { ...FORK, ...RUNNING, steps: FORK.steps.slice(0, 1) }];
    let hold = false;
    serve(runs, {}, (run) =>
      hold && run.id === FORK_ID
        ? new Promise<Response>(() => {})
        : jsonResponse({
            spans: run.steps.map(({ span_id }) => createSpan({ span_id, cost_usd: 0 })),
          })
    );
    renderTraceRoutes([URL_OF_FORK]);
    await waitFor(() => expect(stat('New cost of replayed steps')).toHaveTextContent('$0'));
    await user.click(
      screen.getByRole('button', { name: 'Arguments and results of source step 2' })
    );

    hold = true;
    runs[1] = { ...FORK, ...RUNNING, steps: FORK.steps.slice(0, 2) };
    await act(() => vi.advanceTimersByTimeAsync(5000));

    expect(
      screen.getByRole('button', { name: 'Arguments and results of source step 2 and fork step 2' })
    ).toHaveAttribute('aria-expanded', 'true');
    expect(stat('New cost of replayed steps')).toHaveTextContent('…');
    const rows = await findRows();
    expect(rows[0]).toHaveTextContent('replays step 1 · new cost $0');
    expect(rows[1]).toHaveTextContent('replays step 2 · new cost …');
  });

  it('says that a fork made the same calls, and that an armed fork has none', async () => {
    const same = { ...FORK, steps: [...FORK.steps.slice(0, 2), step(FORK_ID, 3, 'merge')] };
    serve([SOURCE, same]);
    const { unmount } = renderTraceRoutes([URL_OF_FORK]);
    expect(await screen.findByText(/the fork made the same calls as its source run/)).toBeInTheDocument();
    unmount();

    serve([SOURCE, { ...FORK, ...RUNNING, status: 'armed', steps: [] }]);
    renderTraceRoutes([URL_OF_FORK]);
    expect(await screen.findByText(/No agent has joined this fork yet/)).toBeInTheDocument();
  });

  it('compares all the steps of a long run, and pages only the rows', async () => {
    const user = userEvent.setup();
    const many = (runId: string) =>
      Array.from({ length: 250 }, (_, index) =>
        step(runId, index + 1, `tool_${index + 1}`, runId === FORK_ID ? recorded(index + 1) : {})
      );
    const forkSteps = many(FORK_ID);
    forkSteps[219] = step(FORK_ID, 220, 'other', { diverged: true });
    serve([
      { ...SOURCE, steps: many(SOURCE_ID) },
      { ...FORK, ...RUNNING, steps: forkSteps, replay_through_seq: 250 },
    ]);

    const { router } = renderTraceRoutes([URL_OF_FORK]);

    expect(await findRows()).toHaveLength(100);
    expect(stat('In both runs')).toHaveTextContent('249');
    expect(stat('Not called so far by the fork')).toHaveTextContent('1');
    expect(screen.getByText('Showing 1-100 of 251')).toBeInTheDocument();
    expect(screen.queryByText(/^First divergence: /)).not.toBeInTheDocument();

    await user.click(screen.getByRole('link', { name: 'Go to the first divergence' }));

    expect(router.state.location.search).toContain('offset=200&limit=100');
    expect(await screen.findByText(/^First divergence: The replay set has no/)).toBeInTheDocument();
    expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalledTimes(1);
    expect(document.activeElement).toHaveAttribute('id', 'first-divergence');
  });

  it('shows the arguments and results of a row, and a value that retention removed', async () => {
    const user = userEvent.setup();
    const changed = step(FORK_ID, 3, 'merge', {
      args_hash: 'other',
      input: { value: { pr: 2 }, size_bytes: 8 },
    });
    const source = { ...SOURCE, steps: [...SOURCE.steps] };
    source.steps[2] = { ...source.steps[2], input: { value: { pr: 1 }, size_bytes: 8 } };
    serve([source, { ...FORK, steps: [...FORK.steps.slice(0, 2), changed] }]);

    renderTraceRoutes([URL_OF_FORK]);
    await user.click(
      await screen.findByRole('button', {
        name: 'Arguments and results of source step 2 and fork step 2',
      })
    );
    expect(await screen.findByText(/No longer stored: retention removed/)).toBeInTheDocument();
    expect(screen.queryByRole('table', { name: 'Argument diff' })).not.toBeInTheDocument();

    await user.click(
      screen.getByRole('button', { name: 'Arguments and results of source step 3 and fork step 3' })
    );
    const diff = within(screen.getByRole('table', { name: 'Argument diff' }));
    expect(diff.getAllByRole('row')[1]).toHaveTextContent('$.pr21');
  });

  it('does not open the same rows of another fork', async () => {
    const user = userEvent.setup();
    serve([SOURCE, FORK, { ...FORK, id: OTHER_ID }]);
    const name = 'Arguments and results of source step 1 and fork step 1';

    // The other fork is in the cache, so the page shows it at once.
    const { router } = renderTraceRoutes([`/engine/runs/compare?fork=${OTHER_ID}`]);
    await findRows();
    await act(() => router.navigate(URL_OF_FORK));
    await user.click(await screen.findByRole('button', { name }));
    expect(screen.getByRole('button', { name })).toHaveAttribute('aria-expanded', 'true');
    await act(() => router.navigate(`/engine/runs/compare?fork=${OTHER_ID}`));

    expect(screen.getByRole('button', { name })).toHaveAttribute('aria-expanded', 'false');
  });

  it('opens a step on the page of its trace, whose Back link returns here', async () => {
    const user = userEvent.setup();
    serve([SOURCE, FORK]);

    const { router } = renderTraceRoutes([URL_OF_FORK]);
    await user.click(await screen.findByRole('link', { name: /github\/close_issue/ }));

    expect(router.state.location.pathname).toBe('/traces/fork-trace');
    expect(router.state.location.search).toBe(`?span=${FORK_ID}-3`);
    expect(router.state.location.state).toMatchObject({ returnTo: URL_OF_FORK });
  });
});

describe('runs that the compare view cannot compare', () => {
  it('does not guess for two unrelated runs, and links the real source run', async () => {
    serve([SOURCE, FORK]);

    const { router } = renderTraceRoutes([`/engine/runs/compare?source=${OTHER_ID}&fork=${FORK_ID}`]);

    expect(
      await screen.findByRole('heading', { name: 'These two runs are not a run and its fork' })
    ).toBeInTheDocument();
    expect(screen.queryByRole('table')).not.toBeInTheDocument();
    await userEvent.click(
      screen.getByRole('link', { name: 'Compare the fork with its source run' })
    );
    expect(await findRows()).toHaveLength(5);
    expect(`${router.state.location.pathname}${router.state.location.search}`).toBe(URL_OF_FORK);
  });

  it.each([
    ['a live run', SOURCE, 'This run is not a fork'],
    ['a deleted source run', { ...FORK, source_run_id: undefined }, 'The source run was deleted'],
    ['a source run that is gone', { ...FORK, source_run_id: OTHER_ID }, 'The source run was not found'],
  ])('explains %s', async (_name, fork, title) => {
    serve([fork]);

    renderTraceRoutes([`/engine/runs/compare?fork=${fork.id}`]);

    expect(await screen.findByRole('heading', { name: title })).toBeInTheDocument();
  });

  it('asks for a fork when the URL names none', async () => {
    serve([]);

    renderTraceRoutes(['/engine/runs/compare']);

    expect(await screen.findByRole('heading', { name: 'No fork to compare' })).toBeInTheDocument();
    expect(getRequests(fetchMock, '/v1/runs')).toHaveLength(0);
  });
});
