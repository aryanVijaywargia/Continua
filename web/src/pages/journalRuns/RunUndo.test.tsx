import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Gate, RunDetail, RunStep, UndoPlan, UndoPlanItem } from '../../api/client';
import { stringifyExactJson } from '../../utils/exactJson';
import {
  TRACE_DETAIL,
  answerRunRead,
  buildFetchHandler,
  getRequests,
  jsonResponse,
  readRequestUrl,
  renderTraceRoutes,
  type RequestInput,
} from '../testUtils';

const RUN_ID = '22222222-2222-4222-8222-222222222222';
const GATE_ID = '66666666-6666-4666-8666-666666666666';
const UNDO_PATH = `/v1/runs/${RUN_ID}/undo`;

function step(seq: number, tool: string, overrides: Partial<RunStep> = {}): RunStep {
  return {
    run_id: RUN_ID,
    seq,
    step_key: `github/${tool}:${seq}#1`,
    kind: 'mcp',
    server: 'github',
    tool,
    effect: 'write',
    status: 'completed',
    is_error: false,
    attempt: 1,
    diverged: false,
    undo_state: 'available',
    span_id: `span-${seq}`,
    started_at: '2026-12-16T10:00:00.000Z',
    ended_at: '2026-12-16T10:00:01.000Z',
    ...overrides,
  };
}

const RUN: RunDetail = {
  id: RUN_ID,
  project_id: '11111111-1111-4111-8111-111111111111',
  origin: 'gateway',
  name: 'release-agent',
  status: 'completed',
  mode: 'live',
  replay_released: false,
  trace_id: TRACE_DETAIL.id,
  created_at: '2026-12-16T10:00:00.000Z',
  updated_at: '2026-12-16T10:00:00.000Z',
  ended_at: '2026-12-16T10:01:00.000Z',
  gates: [],
  steps: [
    step(1, 'get_issue', { effect: 'read', undo_state: 'none' }),
    step(2, 'create_issue'),
    step(3, 'send_mail', { undo_state: 'manual' }),
    step(4, 'merge_pull_request', { undo_state: 'irreversible' }),
    step(5, 'get_issue', { effect: 'read', undo_state: 'none' }),
  ],
};

const CLOSE: UndoPlanItem = {
  seq: 2,
  server: 'github',
  tool: 'create_issue',
  state: 'planned',
  undo_spec: {
    server: 'github',
    tool: 'close_issue',
    args: { value: { number: 9007199254740993n }, size_bytes: 27 },
    idempotent: true,
    policy_version: 1,
  },
};
const MAIL: UndoPlanItem = {
  seq: 3,
  server: 'github',
  tool: 'send_mail',
  state: 'manual',
  blocks_plan: true,
  instruction: 'Send a correction.',
};
const MERGE: UndoPlanItem = {
  seq: 4,
  server: 'github',
  tool: 'merge_pull_request',
  state: 'cannot_undo',
  reason: 'The policy says that nothing can undo this call.',
};

const plan = (items: UndoPlanItem[], rest: Partial<UndoPlan> = {}): UndoPlan => ({
  run_id: RUN_ID,
  dry_run: false,
  items: items.map((item) => ({
    settled: ['done', 'skipped', 'cannot_undo'].includes(item.state) && !item.blocks_plan,
    ...item,
  })),
  ...rest,
});

let fetchMock: ReturnType<typeof vi.fn>;
let posted: Array<{ path: string; body: Record<string, unknown> }>;

/** A server with one run. current is its undo; post answers what changes it. */
function serve({
  current = plan([]),
  fork = () => jsonResponse({ run: { ...RUN, id: GATE_ID, status: 'armed', replay_through_seq: 1 } }),
  post = () => plan([]),
  run = RUN,
}: {
  current?: UndoPlan;
  fork?: () => Response | Promise<Response>;
  post?: (body: Record<string, unknown>, path: string) => UndoPlan | Response;
  run?: RunDetail;
} = {}) {
  const platform = buildFetchHandler();
  let undo = current;
  fetchMock.mockImplementation(async (input: RequestInput, init?: RequestInit) => {
    const url = new URL(readRequestUrl(input), 'http://localhost');
    const path = url.pathname;
    if (path === '/v1/engine/health') {
      return jsonResponse({ code: 'engine_unavailable', message: 'No engine.' }, 501);
    }
    if (path === '/v1/runs') {
      const runs = url.searchParams.has('source_run_id') ? [] : [run];
      return jsonResponse({ runs, total: runs.length });
    }
    if (path.endsWith('/fork')) {
      posted.push({ path, body: JSON.parse(String(init?.body)) as Record<string, unknown> });
      return fork();
    }
    if (init?.method === 'POST' && path.startsWith('/v1/')) {
      const body = JSON.parse(String(init.body)) as Record<string, unknown>;
      posted.push({ path, body });
      const answer = post(body, path);
      if (answer instanceof Response) {
        return answer;
      }
      if (!answer.dry_run) {
        undo = answer;
      }
      return new Response(stringifyExactJson(answer));
    }
    if (path.startsWith('/v1/payloads/')) {
      return jsonResponse({ text: 'A long text' });
    }
    if (path === UNDO_PATH) {
      return new Response(stringifyExactJson(undo));
    }
    return answerRunRead(url, [run]) ?? platform(input, init);
  });
}

const findPanel = async () =>
  within(await screen.findByRole('complementary', { name: 'Selected run' }));

const renderRun = async () => {
  const user = userEvent.setup();
  renderTraceRoutes([`/engine/runs?run=${RUN_ID}`]);
  return { panel: await findPanel(), user };
};

const itemsOf = (list: HTMLElement) =>
  within(list)
    .getAllByRole('listitem')
    .map((item) => item.textContent);

beforeEach(() => {
  fetchMock = vi.fn();
  posted = [];
  vi.stubGlobal('fetch', fetchMock);
  localStorage.clear();
});

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

describe('the undo dialog', () => {
  it('shows the plan of one step and starts it', async () => {
    serve({
      post: (body) => (body.dry_run ? plan([CLOSE], { dry_run: true }) : plan([{ ...CLOSE, state: 'queued' }])),
    });
    const { panel, user } = await renderRun();
    await user.click(await panel.findByRole('button', { name: 'Undo step 2' }));

    const dialog = within(await screen.findByRole('dialog', { name: 'Undo step 2' }));
    const items = await dialog.findByRole('list', { name: 'Undo plan' });
    expect(itemsOf(items)).toEqual([expect.stringContaining('2 github/create_issuePlannedCalls github/close_issue')]);
    await user.click(dialog.getByText('github/close_issue'));
    expect(await dialog.findByText('9007199254740993')).toBeInTheDocument();
    expect(dialog.queryByRole('checkbox')).toBeNull();
    await user.click(dialog.getByRole('button', { name: 'Start undo' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(posted).toEqual([
      { path: UNDO_PATH, body: { seqs: [2], dry_run: true } },
      { path: UNDO_PATH, body: { seqs: [2], acknowledge_cannot_undo: false } },
    ]);
    const undo = await panel.findByRole('region', { name: 'Undo' });
    expect(undo).toHaveTextContent('Undo · 0 of 1 done');
    expect(within(undo).getByRole('status')).toHaveTextContent('The undo runs.');
  });

  it('loads the arguments that the plan names by hash', async () => {
    const args = { sha256: 'ab'.repeat(32), size_bytes: 20_000 };
    serve({ post: () => plan([{ ...CLOSE, undo_spec: { ...CLOSE.undo_spec!, args } }], { dry_run: true }) });
    const { panel, user } = await renderRun();
    await user.click(await panel.findByRole('button', { name: 'Undo step 2' }));
    const dialog = within(await screen.findByRole('dialog'));
    const call = await dialog.findByText('github/close_issue');
    expect(getRequests(fetchMock, `/v1/payloads/${args.sha256}`)).toHaveLength(0);
    await user.click(call);
    expect(await dialog.findByText('"A long text"')).toBeInTheDocument();
  });

  it('undoes from a step on, and starts only when the user accepts what cannot be undone', async () => {
    serve({
      post: (body) => {
        if (body.dry_run && body.from_seq === undefined) {
          return plan([CLOSE], { dry_run: true });
        }
        return plan([MERGE, MAIL, CLOSE], { dry_run: body.dry_run === true });
      },
    });
    const { panel, user } = await renderRun();
    await user.click(await panel.findByRole('button', { name: 'Undo step 2' }));
    const dialog = within(await screen.findByRole('dialog'));
    await user.click(dialog.getByRole('radio', { name: /^From here/ }));

    await waitFor(() => expect(itemsOf(dialog.getByRole('list', { name: 'Undo plan' }))).toHaveLength(3));
    expect(itemsOf(dialog.getByRole('list', { name: 'Undo plan' }))).toEqual([
      expect.stringContaining('4 github/merge_pull_requestCannot be undoneThe policy says that nothing'),
      expect.stringContaining('3 github/send_mailBy handSend a correction.'),
      expect.stringContaining('2 github/create_issuePlanned'),
    ]);
    const start = dialog.getByRole('button', { name: 'Start undo' });
    expect(start).toBeDisabled();
    await user.click(
      dialog.getByRole('checkbox', { name: 'I understand that 1 step (4) cannot be undone and stays as it is.' })
    );
    await user.click(start);

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(posted.at(-1)?.body).toEqual({ seqs: [4, 3, 2], acknowledge_cannot_undo: true });
  });

  it('offers no undo for a read without a later write, and only "from here" for one with it', async () => {
    serve({ post: () => plan([CLOSE], { dry_run: true }) });
    const { panel, user } = await renderRun();
    await user.click(await panel.findByRole('button', { name: 'Undo from step 1' }));
    expect(panel.queryByRole('button', { name: /^Undo .*step 5$/ })).toBeNull();

    const dialog = within(await screen.findByRole('dialog', { name: 'Undo from step 1' }));
    expect(dialog.queryByRole('radio')).toBeNull();
    await dialog.findByRole('list', { name: 'Undo plan' });
    expect(posted[0].body).toEqual({ from_seq: 1, dry_run: true });
  });

  it('shows the plan again when the run changed and nothing started', async () => {
    let changed = false;
    serve({
      post: (body) => {
        changed ||= !body.dry_run;
        return plan(changed ? [MERGE, CLOSE] : [CLOSE], { dry_run: true });
      },
    });
    const { panel, user } = await renderRun();
    await user.click(await panel.findByRole('button', { name: 'Undo step 2' }));
    const dialog = within(await screen.findByRole('dialog'));
    await dialog.findByRole('list', { name: 'Undo plan' });
    await user.click(dialog.getByRole('button', { name: 'Start undo' }));

    expect(await dialog.findByRole('alert')).toHaveTextContent('The run changed, so nothing started.');
    await waitFor(() => expect(dialog.getByRole('checkbox')).not.toBeChecked());
    expect(dialog.getByRole('button', { name: 'Start undo' })).toBeDisabled();
  });

  it('has nothing to start for a step that is undone', async () => {
    serve({ post: () => plan([{ ...CLOSE, state: 'done' }], { dry_run: true }) });
    const { panel, user } = await renderRun();
    await user.click(await panel.findByRole('button', { name: 'Undo step 2' }));
    const dialog = within(await screen.findByRole('dialog'));
    expect(await dialog.findByText('There is nothing new to undo in these steps.')).toBeInTheDocument();
    expect(dialog.getByRole('button', { name: 'Start undo' })).toBeDisabled();
  });

  it('starts only what is not in the undo of the run already', async () => {
    const accepted: UndoPlanItem = { ...MERGE, blocks_plan: false };
    serve({
      current: plan([accepted, MAIL]),
      post: (body) => {
        const items = body.from_seq === 2 ? [accepted, MAIL, CLOSE] : [MAIL];
        return plan(items, { dry_run: body.dry_run === true });
      },
    });
    const { panel, user } = await renderRun();
    await panel.findByRole('region', { name: 'Undo' });
    await user.click(await panel.findByRole('button', { name: 'Undo step 3' }));
    let dialog = within(await screen.findByRole('dialog'));
    expect(await dialog.findByText(/are in the undo of this run already/)).toBeInTheDocument();
    expect(dialog.getByRole('button', { name: 'Start undo' })).toBeDisabled();
    await user.click(dialog.getByRole('button', { name: 'Cancel' }));

    await user.click(panel.getByRole('button', { name: 'Undo step 2' }));
    dialog = within(await screen.findByRole('dialog'));
    await user.click(dialog.getByRole('radio', { name: /^From here/ }));
    await waitFor(() => expect(dialog.getAllByRole('listitem')).toHaveLength(3));
    expect(dialog.queryByRole('checkbox')).toBeNull();
    await user.click(dialog.getByRole('button', { name: 'Start undo' }));
    await waitFor(() => expect(posted.at(-1)?.body).toEqual({ seqs: [2], acknowledge_cannot_undo: false }));
  });

  it('shows why the undo could not start', async () => {
    serve({
      post: (body) =>
        body.dry_run
          ? plan([CLOSE], { dry_run: true })
          : jsonResponse({ code: 'engine_busy', message: 'The engine is busy.' }, 503),
    });
    const { panel, user } = await renderRun();
    await user.click(await panel.findByRole('button', { name: 'Undo step 2' }));
    const dialog = within(await screen.findByRole('dialog'));
    await dialog.findByRole('list', { name: 'Undo plan' });
    await user.click(dialog.getByRole('button', { name: 'Start undo' }));
    expect(await dialog.findByRole('alert')).toHaveTextContent('Could not start the undo: The engine is busy.');
  });
});

describe('the undo of a run', () => {
  const failed: UndoPlanItem = {
    ...CLOSE,
    state: 'failed',
    blocks_plan: true,
    compensation_seq: 6,
    reason: 'No such issue.',
  };

  it('stops at a failed step, which the user retries or skips with a note', async () => {
    serve({
      current: plan([{ ...MAIL, state: 'done', blocks_plan: false, note: 'Sent.' }, failed]),
      post: (body) =>
        body.outcome === 'retry' ? plan([failed]) : plan([{ ...failed, state: 'skipped', blocks_plan: false }]),
    });
    const { panel, user } = await renderRun();
    const undo = within(await panel.findByRole('region', { name: 'Undo' }));
    expect(undo.getByRole('status')).toHaveTextContent('The undo stopped at step 2 and waits for you.');
    const [mail, close] = undo.getAllByRole('listitem');
    expect(mail).toHaveTextContent('Your note: Sent.');
    expect(within(mail).queryByRole('button')).toBeNull();
    expect(close).toHaveTextContent('No such issue.');

    await user.click(undo.getByRole('button', { name: 'Retry: undo of step 2' }));
    await waitFor(() => expect(posted).toEqual([{ path: `${UNDO_PATH}/2:done`, body: { outcome: 'retry' } }]));
    await user.click(undo.getByRole('button', { name: 'Skip: undo of step 2' }));
    const dialog = within(await screen.findByRole('dialog', { name: 'Skip the undo of step 2' }));
    await user.type(dialog.getByLabelText('Note (optional)'), ' Not needed ');
    await user.click(dialog.getByRole('button', { name: 'Skip' }));

    await waitFor(() => expect(undo.getByRole('status')).toHaveTextContent('The undo has ended.'));
    expect(posted.at(-1)?.body).toEqual({ outcome: 'skipped', note: 'Not needed' });
    expect(undo.queryByRole('button', { name: /^Skip/ })).toBeNull();
  });

  it('ticks a step that the user undid by hand', async () => {
    serve({
      current: plan([MAIL, { ...CLOSE, state: 'queued', executor_live: true }]),
      post: () => plan([{ ...MAIL, state: 'done', blocks_plan: false }, { ...CLOSE, state: 'running' }]),
    });
    const { panel, user } = await renderRun();
    const undo = within(await panel.findByRole('region', { name: 'Undo' }));
    expect(undo.queryByRole('button', { name: 'Retry: undo of step 3' })).toBeNull();
    await user.click(undo.getByRole('button', { name: 'Mark as done: undo of step 3' }));
    const dialog = within(await screen.findByRole('dialog', { name: 'Mark step 3 as undone' }));
    expect(dialog.getByText('Send a correction.')).toBeInTheDocument();
    await user.click(dialog.getByRole('button', { name: 'Mark as done' }));

    await waitFor(() => expect(undo.getByRole('status')).toHaveTextContent('The undo runs.'));
    expect(posted).toEqual([{ path: `${UNDO_PATH}/3:done`, body: { outcome: 'done' } }]);
    expect(undo.getByRole('heading')).toHaveTextContent('Undo · 1 of 2 done');
  });

  it('keeps the note when the server refuses it', async () => {
    serve({
      current: plan([MAIL]),
      post: () => jsonResponse({ code: 'undo_item_conflict', message: 'The item is done.' }, 409),
    });
    const { panel, user } = await renderRun();
    await user.click(await panel.findByRole('button', { name: 'Mark as done: undo of step 3' }));
    const dialog = within(await screen.findByRole('dialog'));
    await user.type(dialog.getByLabelText('Note (optional)'), 'Sent');
    await user.click(dialog.getByRole('button', { name: 'Mark as done' }));
    expect(await dialog.findByRole('alert')).toHaveTextContent('Could not store it: The item is done.');
    expect(dialog.getByLabelText('Note (optional)')).toHaveValue('Sent');
  });

  it('gives the command for a step whose MCP server no open agent has', async () => {
    const command = `continua engine undo --run ${RUN_ID}`;
    // The step by hand is later in the undo, so it does not hold it up yet.
    const close = { ...CLOSE, state: 'queued' as const, executor_live: false, upstream_executor_id: 'shim' };
    serve({ current: plan([close, MAIL], { cli_command: command }) });
    const { panel } = await renderRun();
    const undo = within(await panel.findByRole('region', { name: 'Undo' }));
    expect(undo.getByRole('status')).toHaveTextContent('Step 2 waits for the MCP server github.');
    expect(undo.getByLabelText('Undo command')).toHaveTextContent(command);
    expect(undo.getByRole('button', { name: 'Copy command' })).toBeInTheDocument();
  });

  it('says that only the program of the run can make a call of its own tools', async () => {
    const spec = { ...CLOSE.undo_spec!, server: 'sdk', tool: 'refund' };
    serve({ current: plan([{ ...CLOSE, state: 'queued', executor_live: false, undo_spec: spec }]) });
    const { panel } = await renderRun();
    const undo = within(await panel.findByRole('region', { name: 'Undo' }));
    expect(undo.getByRole('status')).toHaveTextContent('Step 2 waits for the program that made this run');
    expect(undo.queryByLabelText('Undo command')).toBeNull();
    expect(undo.getByRole('button', { name: 'Mark as done: undo of step 2' })).toBeInTheDocument();
  });

  it('leaves a step to the user when nobody knows its MCP server', async () => {
    const close = { ...CLOSE, state: 'queued' as const, executor_live: false };
    serve({
      current: plan([close], { cli_command: `continua engine undo --run ${RUN_ID}` }),
      post: () => plan([{ ...CLOSE, state: 'done' }]),
    });
    const { panel, user } = await renderRun();
    const undo = within(await panel.findByRole('region', { name: 'Undo' }));
    expect(undo.getByRole('status')).toHaveTextContent('Undo the step yourself and mark it as done, or skip it.');
    expect(undo.queryByLabelText('Undo command')).toBeNull();
    await user.click(undo.getByRole('button', { name: 'Mark as done: undo of step 2' }));
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', { name: 'Mark as done' })
    );
    await waitFor(() => expect(undo.getByRole('status')).toHaveTextContent('The undo has ended.'));
    expect(posted).toEqual([{ path: `${UNDO_PATH}/2:done`, body: { outcome: 'done' } }]);
  });

  it('waits for a call that has not ended', async () => {
    const steps = RUN.steps.map((s) => (s.seq === 3 ? { ...s, status: 'running' as const, ended_at: undefined } : s));
    serve({
      run: { ...RUN, steps },
      current: plan([{ ...MAIL, state: 'in_doubt', instruction: undefined, reason: 'This call has not ended yet.' }]),
    });
    const { panel } = await renderRun();
    const undo = within(await panel.findByRole('region', { name: 'Undo' }));
    expect(undo.getByRole('status')).toHaveTextContent('The undo waits until the call of step 3 ends.');
    expect(undo.queryByRole('button', { name: /^Mark as done/ })).toBeNull();
    expect(undo.getByRole('button', { name: 'Skip: undo of step 3' })).toBeInTheDocument();
  });

  it('decides a call in doubt in the words of an undo', async () => {
    const gate: Gate = {
      id: GATE_ID,
      kind: 'in_doubt',
      status: 'pending',
      run_id: RUN_ID,
      seq: 6,
      origin_run_id: RUN_ID,
      server: 'github',
      tool: 'close_issue',
      on_timeout: 'deny',
      requested_at: '2026-12-16T10:02:00.000Z',
      expires_at: '2026-12-17T10:02:00.000Z',
    };
    const undoStep = step(6, 'close_issue', {
      kind: 'undo',
      status: 'in_doubt',
      undo_state: 'none',
      compensates_seq: 2,
      ended_at: undefined,
    });
    serve({
      run: { ...RUN, gates: [gate], steps: [...RUN.steps, undoStep] },
      current: plan([{ ...failed, state: 'in_doubt', gate_id: GATE_ID, reason: 'Nobody knows.' }]),
      post: () => jsonResponse({ ...gate, status: 'consumed' }),
    });
    const { panel, user } = await renderRun();
    const undo = within(await panel.findByRole('region', { name: 'Undo' }));
    expect(undo.queryByRole('button', { name: /^Retry/ })).toBeNull();
    expect(panel.queryByRole('region', { name: 'Steps in doubt' })).toBeNull();
    expect(panel.getByRole('region', { name: 'Gates' })).toHaveTextContent('Undo in doubt');
    const steps = within(panel.getByRole('list', { name: 'Run steps' })).getAllByRole('listitem');
    expect(steps[5]).toHaveTextContent('undo of step 2');
    expect(within(steps[5]).queryByRole('button')).toBeNull();

    await user.click(undo.getByRole('button', { name: 'Decide: undo of step 2' }));
    const dialog = within(await screen.findByRole('dialog', { name: 'Undo in doubt: github/close_issue' }));
    await user.click(dialog.getByRole('radio', { name: /run it again/ }));
    await user.click(dialog.getByRole('button', { name: 'Decide' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(posted[0]).toMatchObject({ path: `/v1/gates/${GATE_ID}/decision`, body: { verdict: 'approve' } });
  });

  // The run has the gates that it opened for the calls of other runs too, with the steps of those.
  it('does not take the gate of a call of another run for one of an undo', async () => {
    const gate: Gate = {
      id: GATE_ID,
      kind: 'approval',
      status: 'consumed',
      run_id: '77777777-7777-4777-8777-777777777777',
      seq: 6,
      origin_run_id: RUN_ID,
      server: 'github',
      tool: 'create_issue',
      on_timeout: 'deny',
      requested_at: '2026-12-16T10:02:00.000Z',
      expires_at: '2026-12-17T10:02:00.000Z',
      decision: {
        decision_id: 'd-1',
        verdict: 'approve',
        scope: 'once',
        decided_by: 'local',
        decided_at: '2026-12-16T10:03:00.000Z',
      },
    };
    const undoStep = step(6, 'close_issue', { kind: 'undo', undo_state: 'none', compensates_seq: 2 });
    serve({ run: { ...RUN, gates: [gate], steps: [...RUN.steps, undoStep] }, current: plan([]) });
    const { panel } = await renderRun();
    const gates = await panel.findByRole('region', { name: 'Gates' });
    expect(gates).toHaveTextContent('Decision: Approve');
    expect(gates).not.toHaveTextContent('Undo in doubt');
  });
});

describe('a fork after the undo of the later steps', () => {
  const FORK_PATH = `/v1/runs/${RUN_ID}/fork`;
  const previewed = { from_seq: 2, dry_run: true };

  const pending = (seq: number, kind: Gate['kind']): Gate => ({
    id: GATE_ID,
    kind,
    status: 'pending',
    run_id: RUN_ID,
    seq,
    origin_run_id: RUN_ID,
    on_timeout: 'deny',
    requested_at: '2026-12-16T10:02:00.000Z',
    expires_at: '2026-12-17T10:02:00.000Z',
  });

  const openFork = async () => {
    const { panel, user } = await renderRun();
    await user.click(await panel.findByRole('button', { name: 'Fork from step 1' }));
    const dialog = within(await screen.findByRole('dialog', { name: 'Fork from step 1' }));
    await user.click(dialog.getByRole('checkbox', { name: 'Undo the steps after 1 first' }));
    return { dialog, user };
  };

  it('arms the fork only when the undo has ended', async () => {
    let started = false;
    let skipped = false;
    serve({
      post: (body, path) => {
        const close: UndoPlanItem = { ...CLOSE, state: 'done' };
        if (body.dry_run) {
          // A new undo can undo the skipped step again.
          return plan([MERGE, { ...MAIL, settled: skipped }, started ? close : CLOSE], {
            dry_run: true,
          });
        }
        if (path.endsWith(':done')) {
          skipped = true;
          return plan([MERGE, { ...MAIL, state: 'skipped', blocks_plan: false }, close]);
        }
        started = true;
        return plan([MERGE, MAIL, close]);
      },
    });
    const { dialog, user } = await openFork();
    const start = dialog.getByRole('button', { name: /^(Start undo|Arm fork)$/ });
    expect(await dialog.findByRole('list', { name: 'Undo plan' })).toBeInTheDocument();
    expect(start).toHaveTextContent('Start undo');
    expect(start).toBeDisabled();
    await user.click(dialog.getByRole('checkbox', { name: /^I understand that 1 step \(4\)/ }));
    await user.click(start);

    expect(await dialog.findByText(/^You can arm the fork when the undo of the steps after 1 has ended/)).toBeInTheDocument();
    expect(start).toHaveTextContent('Arm fork');
    expect(start).toBeDisabled();
    await user.click(dialog.getByRole('button', { name: 'Skip: undo of step 3' }));
    await user.click(
      within(await screen.findByRole('dialog', { name: 'Skip the undo of step 3' })).getByRole('button', {
        name: 'Skip',
      })
    );

    expect(await dialog.findByText(/^Nothing is left to undo after step 1/)).toBeInTheDocument();
    await user.click(start);
    expect(await screen.findByRole('dialog', { name: 'Fork armed' })).toBeInTheDocument();
    expect(posted.filter(({ body }) => !body.dry_run)).toEqual([
      { path: UNDO_PATH, body: { seqs: [4, 3, 2], acknowledge_cannot_undo: true } },
      { path: `${UNDO_PATH}/3:done`, body: { outcome: 'skipped' } },
      { path: FORK_PATH, body: { through_seq: 1, undo_after: true } },
    ]);
    expect(posted[0]).toEqual({ path: UNDO_PATH, body: previewed });
  });

  it('forks without the undo when the user clears the check mark', async () => {
    serve({ current: plan([MAIL]), post: () => plan([MAIL], { dry_run: true }) });
    const { dialog, user } = await openFork();
    expect(await dialog.findByText(/To fork without it, clear the check mark/)).toBeInTheDocument();
    expect(dialog.getByRole('button', { name: 'Arm fork' })).toBeDisabled();
    await user.click(dialog.getByRole('checkbox', { name: 'Undo the steps after 1 first' }));
    await user.click(dialog.getByRole('button', { name: 'Arm fork' }));
    await screen.findByRole('dialog', { name: 'Fork armed' });
    expect(posted.at(-1)).toEqual({ path: FORK_PATH, body: { through_seq: 1, undo_after: false } });
  });

  it('shows the later write that the server knows of', async () => {
    let known = plan([MERGE], { dry_run: true });
    serve({
      fork: () => {
        known = plan([CLOSE, MERGE], { dry_run: true });
        return jsonResponse({ code: 'undo_not_ended', message: 'Undo or skip step 2 first.' }, 409);
      },
      post: () => known,
    });
    const { dialog, user } = await openFork();
    await waitFor(() => expect(dialog.getByRole('button', { name: 'Arm fork' })).toBeEnabled());
    await user.click(dialog.getByRole('button', { name: 'Arm fork' }));
    expect(await dialog.findByRole('alert')).toHaveTextContent('Undo or skip step 2 first.');
    expect(await dialog.findByRole('button', { name: 'Start undo' })).toBeDisabled();
    expect(dialog.getByRole('list', { name: 'Undo plan' })).toHaveTextContent('2 github/create_issue');
  });

  it('undoes again a step that ran again after its undo, and keeps one that was skipped', async () => {
    const ranAgain = plan([{ ...CLOSE, state: 'done', settled: false }]);
    const preview = plan([{ ...MAIL, settled: true }, CLOSE], { dry_run: true });
    serve({ current: ranAgain, post: (body) => (body.dry_run ? preview : plan([{ ...CLOSE, state: 'queued' }])) });
    const { dialog, user } = await openFork();
    const items = await dialog.findByRole('list', { name: 'Undo plan' });
    expect(itemsOf(items)).toEqual([expect.stringContaining('2 github/create_issue')]);
    await user.click(dialog.getByRole('button', { name: 'Start undo' }));
    await waitFor(() =>
      expect(posted.filter(({ body }) => !body.dry_run)).toEqual([
        { path: UNDO_PATH, body: { seqs: [2], acknowledge_cannot_undo: false } },
      ])
    );
  });

  it('says that the source run made the calls of the replayed steps', async () => {
    const steps = RUN.steps.map((s) => (s.effect === 'write' ? { ...s, status: 'replayed' as const } : s));
    serve({
      run: { ...RUN, mode: 'replay', source_run_id: GATE_ID, steps },
      post: () => plan([], { dry_run: true }),
    });
    const { dialog } = await openFork();
    expect(await dialog.findByText(/^No write after step 1 changed something in this run/)).toBeInTheDocument();
    const before = dialog.getByRole('region', { name: 'Undo before the fork' });
    expect(before).toHaveTextContent('This run replayed 3 steps (2, 3, 4) and did not make their calls.');
    expect(within(before).getByRole('link', { name: 'the source run' })).toHaveAttribute(
      'href',
      `/engine/runs?run=${GATE_ID}`
    );
    expect(dialog.getByRole('button', { name: 'Arm fork' })).toBeEnabled();
  });

  it('names the later write that waits for a decision, and those that never ran in no list', async () => {
    const steps = RUN.steps.map((s) =>
      s.seq === 3
        ? { ...s, status: 'awaiting_gate' as const, ended_at: undefined }
        : s.seq === 4
          ? { ...s, status: 'failed' as const }
          : s
    );
    serve({
      fork: () => jsonResponse({ code: 'undo_not_ended', message: 'Decide on step 3 first.' }, 409),
      post: () => plan([{ ...CLOSE, state: 'skipped' }], { dry_run: true }),
      run: { ...RUN, status: 'waiting_gate', ended_at: undefined, gates: [pending(3, 'approval')], steps },
    });
    const { dialog, user } = await openFork();
    const writes = dialog.getByRole('region', { name: 'Writes after this step' });
    expect(within(writes).getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      '2 github/create_issue',
    ]);
    expect(dialog.getByText(/^Step 3 \(github\/send_mail\) waits for a decision/)).toBeInTheDocument();
    expect(await dialog.findByText(/^Nothing is left to undo after step 1/)).toHaveTextContent(
      /Decide on step 3 first, unless the agent of this run has stopped\.$/
    );
    await user.click(dialog.getByRole('button', { name: 'Arm fork' }));
    expect(await dialog.findByRole('alert')).toHaveTextContent('Decide on step 3 first.');
  });

  it('asks for the decision on a write in doubt that the user undid', async () => {
    const steps = RUN.steps.map((s) =>
      s.seq === 2 ? { ...s, status: 'in_doubt' as const, gate_id: GATE_ID, ended_at: undefined } : s
    );
    serve({
      post: () => plan([{ ...CLOSE, state: 'done' }], { dry_run: true }),
      run: { ...RUN, ended_at: undefined, gates: [pending(2, 'in_doubt')], steps },
    });
    const { dialog } = await openFork();
    expect(await dialog.findByText(/^Nothing is left to undo after step 1/)).toHaveTextContent(
      /Decide on step 2 first\.$/
    );
    expect(dialog.queryByText(/did not run/)).toBeNull();
  });

  it('arms one fork, whatever the user clicks while the server makes it', async () => {
    let answer: (response: Response) => void = () => undefined;
    serve({ fork: () => new Promise((resolve) => (answer = resolve)), post: () => plan([MERGE], { dry_run: true }) });
    const { dialog, user } = await openFork();
    expect(await dialog.findByText(/^Nothing is left to undo after step 1/)).toBeInTheDocument();
    expect(dialog.getByRole('list', { name: 'Undo plan' })).toHaveTextContent('4 github/merge_pull_request');
    await user.click(dialog.getByRole('button', { name: 'Arm fork' }));
    expect(dialog.getByRole('checkbox')).toBeDisabled();
    answer(jsonResponse({ run: { ...RUN, id: GATE_ID, status: 'armed' } }));
    expect(await screen.findByRole('dialog', { name: 'Fork armed' })).toBeInTheDocument();
  });

  it('closes with Escape also after the control with the focus went away', async () => {
    let skipped = false;
    serve({
      current: plan([MAIL]),
      post: (body) => {
        skipped ||= !body.dry_run;
        return body.dry_run
          ? plan([{ ...MAIL, settled: skipped }], { dry_run: true })
          : plan([{ ...MAIL, state: 'skipped', blocks_plan: false }]);
      },
    });
    const { dialog, user } = await openFork();
    await user.click(await dialog.findByRole('button', { name: 'Skip: undo of step 3' }));
    const skip = await screen.findByRole('dialog', { name: 'Skip the undo of step 3' });
    await user.keyboard('{Escape}');
    expect(skip).not.toBeInTheDocument();
    await user.click(dialog.getByRole('button', { name: 'Skip: undo of step 3' }));
    await user.click(
      within(await screen.findByRole('dialog', { name: /^Skip/ })).getByRole('button', { name: 'Skip' })
    );
    await dialog.findByText(/^Nothing is left to undo after step 1/);
    expect(document.body).toHaveFocus();
    await user.tab({ shift: true });
    expect(dialog.getByRole('button', { name: 'Arm fork' })).toHaveFocus();
    act(() => (document.activeElement as HTMLElement).blur());
    await user.tab();
    expect(dialog.getByRole('button', { name: 'Close' })).toHaveFocus();
    act(() => (document.activeElement as HTMLElement).blur());
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('loads the plan again after an error', async () => {
    let broken = true;
    serve({
      post: () =>
        broken
          ? jsonResponse({ code: 'invalid_request', message: 'It broke.' }, 400)
          : plan([MERGE], { dry_run: true }),
    });
    const { dialog, user } = await openFork();
    expect(await dialog.findByRole('alert', {}, { timeout: 8000 })).toHaveTextContent('It broke.');
    broken = false;
    await user.click(dialog.getByRole('button', { name: 'Load again' }));
    await waitFor(() => expect(dialog.getByRole('button', { name: 'Arm fork' })).toBeEnabled());
  }, 15_000);

  it('follows an undo that another window started', async () => {
    const queued: UndoPlanItem = { ...CLOSE, state: 'queued', executor_live: true };
    let reads = 0;
    serve({ post: () => plan([queued], { dry_run: true }) });
    const answer = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((input: RequestInput, init?: RequestInit) => {
      const isRead = readRequestUrl(input).includes(UNDO_PATH) && init?.method !== 'POST';
      if (isRead && (reads += 1) > 1) {
        return Promise.resolve(new Response(stringifyExactJson(plan([queued]))));
      }
      return answer(input, init) as Promise<Response>;
    });
    const { dialog } = await openFork();
    expect(await dialog.findByText('The undo runs.')).toBeInTheDocument();
    expect(dialog.getByRole('button', { name: 'Arm fork' })).toBeDisabled();
  });
});
