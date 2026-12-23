import { cleanup, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Gate, Run, RunDetail, RunStep } from '../../api/client';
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
import { GATE_CHOICES } from './gateChoices';

const PROJECT_ID = '11111111-1111-4111-8111-111111111111';
const SOURCE_ID = '22222222-2222-4222-8222-222222222222';
const FORK_ID = '33333333-3333-4333-8333-333333333333';
const ARMED_ID = '44444444-4444-4444-8444-444444444444';
const SHIM_RUN_ID = '55555555-5555-4555-8555-555555555555';
const GATE_ID = '66666666-6666-4666-8666-666666666666';
const OUTPUT_SHA = 'ab'.repeat(32);

function step(runId: string, seq: number, overrides: Partial<RunStep> = {}): RunStep {
  return {
    run_id: runId,
    seq,
    step_key: `github/create_issue:${seq}#1`,
    kind: 'mcp',
    server: 'github',
    tool: 'create_issue',
    effect: 'write',
    status: 'completed',
    is_error: false,
    attempt: 1,
    diverged: false,
    undo_state: 'none',
    span_id: `span-${runId}-${seq}`,
    started_at: '2026-12-16T10:00:00.000Z',
    ended_at: '2026-12-16T10:00:01.000Z',
    ...overrides,
  };
}

const RUN: Run = {
  id: SOURCE_ID,
  project_id: PROJECT_ID,
  origin: 'gateway',
  name: 'release-agent',
  status: 'completed',
  mode: 'live',
  replay_released: false,
  trace_id: TRACE_DETAIL.id,
  created_at: '2026-12-16T10:00:00.000Z',
  updated_at: '2026-12-16T10:00:00.000Z',
  ended_at: '2026-12-16T10:01:00.000Z',
};

const SOURCE: RunDetail = {
  ...RUN,
  gates: [],
  steps: [
    step(SOURCE_ID, 1, {
      tool: 'get_issue',
      effect: 'read',
      input: { value: { repo: 'acme/app', number: 7 }, size_bytes: 30 },
      output: { sha256: OUTPUT_SHA, size_bytes: 20_000 },
    }),
    step(SOURCE_ID, 2, {
      input: { value: { repo: 'acme/app', title: 'Fix it' }, size_bytes: 36 },
    }),
    step(SOURCE_ID, 3, {
      input: { value: { repo: 'acme/app', title: 'Docs' }, size_bytes: 34 },
    }),
    step(SOURCE_ID, 4, { tool: 'merge_pull_request', status: 'in_doubt', ended_at: undefined }),
  ],
};

function gate(overrides: Partial<Gate> = {}): Gate {
  return {
    id: GATE_ID,
    kind: 'divergence',
    status: 'pending',
    run_id: FORK_ID,
    seq: 2,
    origin_run_id: FORK_ID,
    server: 'github',
    tool: 'create_issue',
    input: { value: { repo: 'acme/app', title: 'Fix it now' }, size_bytes: 40 },
    candidates: [2, 3],
    on_timeout: 'deny',
    requested_at: '2026-12-16T10:02:00.000Z',
    expires_at: '2026-12-17T10:02:00.000Z',
    ...overrides,
  };
}

function forkRun(gates: Gate[]): RunDetail {
  return {
    ...RUN,
    id: FORK_ID,
    status: 'waiting_gate',
    mode: 'replay',
    source_run_id: SOURCE_ID,
    replay_through_seq: 3,
    ended_at: undefined,
    gates,
    steps: [
      step(FORK_ID, 1, { tool: 'get_issue', effect: 'read', status: 'replayed' }),
      step(FORK_ID, 2, { status: 'awaiting_gate', ended_at: undefined, gate_id: GATE_ID }),
    ],
  };
}

const ARMED: Run = {
  ...RUN,
  id: ARMED_ID,
  status: 'armed',
  mode: 'replay',
  source_run_id: SOURCE_ID,
  replay_through_seq: 2,
  ended_at: undefined,
};

let fetchMock: ReturnType<typeof vi.fn>;
type Handler = (url: URL, init?: RequestInit) => Response | Promise<Response>;

/** A server in SQLite mode with the runs in runs; posts go to the handlers. */
function serve({
  armed = [],
  decide = () => jsonResponse(gate({ status: 'approved' })),
  fork = () => jsonResponse({ run: ARMED }),
  payload = () => jsonResponse({ title: 'Bug' }),
  runs = [SOURCE],
  started = [],
}: {
  armed?: Run[];
  decide?: Handler;
  fork?: Handler;
  /** The answer for the output of step 1 of SOURCE. */
  payload?: () => Response;
  runs?: RunDetail[];
  /** The forks of SOURCE, in any status. */
  started?: Run[];
} = {}) {
  const platform = buildFetchHandler();
  fetchMock.mockImplementation(async (input: RequestInput, init?: RequestInit) => {
    const url = new URL(readRequestUrl(input), 'http://localhost');
    const path = url.pathname;
    if (path === '/v1/engine/health') {
      return jsonResponse({ code: 'engine_unavailable', message: 'No engine.' }, 501);
    }
    if (url.searchParams.has('source_run_id')) {
      const forks = url.searchParams.get('source_run_id') === SOURCE_ID ? started : [];
      return jsonResponse({ runs: forks, total: forks.length });
    }
    if (path === '/v1/runs') {
      const list = url.searchParams.get('status') === 'armed' ? armed : runs;
      return jsonResponse({ runs: list, total: list.length });
    }
    if (path.endsWith('/fork')) {
      return fork(url, init);
    }
    if (path.endsWith('/release')) {
      return jsonResponse({ ...ARMED, replay_released: true });
    }
    if (path === `/v1/gates/${GATE_ID}/decision`) {
      return decide(url, init);
    }
    if (path === `/v1/payloads/${OUTPUT_SHA}`) {
      return payload();
    }
    return answerRunRead(url, runs) ?? platform(input, init);
  });
}

function postedBody(path: string): unknown {
  const call = fetchMock.mock.calls.find(
    ([input]) => new URL(readRequestUrl(input as RequestInput), 'http://localhost').pathname === path
  );
  return JSON.parse(String((call?.[1] as RequestInit).body));
}

const findPanel = async () =>
  within(await screen.findByRole('complementary', { name: 'Selected run' }));

beforeEach(() => {
  fetchMock = vi.fn();
  vi.stubGlobal('fetch', fetchMock);
  localStorage.clear();
});

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

describe('fork actions on the steps of a run', () => {
  it('forks from a step and shows the launch command to copy', async () => {
    const user = userEvent.setup();
    const command = `cd /work && continua run --fork ${ARMED_ID} -- claude`;
    serve({ fork: () => jsonResponse({ run: ARMED, launch_command: command }) });

    renderTraceRoutes([`/engine/runs?project_id=${PROJECT_ID}&run=${SOURCE_ID}`]);
    const panel = await findPanel();
    await user.click(await panel.findByRole('button', { name: 'Fork from step 2' }));

    const dialog = within(await screen.findByRole('dialog', { name: 'Fork from step 2' }));
    expect(dialog.getByText(/replays steps 1 to 2 of this run/)).toBeInTheDocument();
    const writes = dialog.getByRole('region', { name: 'Writes after this step' });
    expect(writes).toHaveTextContent('3 github/create_issue');
    expect(writes).toHaveTextContent('4 github/merge_pull_request');
    await user.click(dialog.getByRole('button', { name: 'Arm fork' }));

    const armed = within(await screen.findByRole('dialog', { name: 'Fork armed' }));
    expect(armed.getByLabelText('Launch command')).toHaveTextContent(command);
    expect(armed.getByRole('button', { name: 'Copy command' })).toBeInTheDocument();
    expect(armed.getByText(/Continua does not run it for you/)).toBeInTheDocument();
    expect(armed.getByText(/give the agent the same task/)).toBeInTheDocument();
    expect(postedBody(`/v1/runs/${SOURCE_ID}/fork`)).toEqual({ through_seq: 2, undo_after: false });
  });

  it('edits the output of a step and forks with it as an override', async () => {
    const user = userEvent.setup();
    serve();

    const { router } = renderTraceRoutes([`/engine/runs?run=${SOURCE_ID}`]);
    const panel = await findPanel();
    expect(panel.queryByRole('button', { name: 'Edit the output of step 4 and fork' })).toBeNull();
    await user.click(
      await panel.findByRole('button', { name: 'Edit the output of step 1 and fork' })
    );

    const dialog = within(
      await screen.findByRole('dialog', { name: 'Edit the output of step 1 and fork' })
    );
    const field = dialog.getByLabelText('Output of step 1 github/get_issue (JSON)');
    await waitFor(() => expect(field).toHaveValue('{\n  "title": "Bug"\n}'));
    await user.clear(field);
    await user.type(field, '{{"title": "Bug');
    await user.click(dialog.getByRole('button', { name: 'Arm fork' }));
    expect(dialog.getByText('The output must be valid JSON.')).toBeInTheDocument();
    await user.type(field, '"}');
    await user.click(dialog.getByRole('button', { name: 'Arm fork' }));

    const armed = within(await screen.findByRole('dialog', { name: 'Fork armed' }));
    expect(postedBody(`/v1/runs/${SOURCE_ID}/fork`)).toEqual({
      through_seq: 1,
      undo_after: false,
      overrides: [{ seq: 1, output: { title: 'Bug' } }],
    });
    // The server gives no command, as for a launch with a hidden argument.
    const note = armed.getByRole('region', { name: 'No launch command' });
    expect(note).toHaveTextContent('The server gives no launch command');
    expect(note).toHaveTextContent(`continua run --fork ${ARMED_ID} -- <command>`);
    expect(note).toHaveTextContent(`CONTINUA_RUN_ID=${ARMED_ID}`);

    await user.click(armed.getByRole('link', { name: 'Open the fork' }));
    expect(router.state.location.search).toBe(`?run=${ARMED_ID}`);
  });

  it('keeps the digits of a large integer in an output that the user edits', async () => {
    const user = userEvent.setup();
    serve({ payload: () => new Response('{"id":9007199254740993,"title":"Bug"}') });

    renderTraceRoutes([`/engine/runs?run=${SOURCE_ID}`]);
    const panel = await findPanel();
    await user.click(
      await panel.findByRole('button', { name: 'Edit the output of step 1 and fork' })
    );
    const field = screen.getByLabelText<HTMLTextAreaElement>(/^Output of step 1/);
    await waitFor(() => expect(field.value).toContain('"id": 9007199254740993,'));
    await user.click(screen.getByRole('button', { name: 'Arm fork' }));

    await screen.findByRole('dialog', { name: 'Fork armed' });
    const call = fetchMock.mock.calls.find(([input]) => String(input).includes('/fork'));
    expect((call?.[1] as RequestInit).body).toContain('{"id":9007199254740993,"title":"Bug"}');
  });

  it('lets the user write an output that does not load', async () => {
    const user = userEvent.setup();
    serve({ payload: () => jsonResponse({ code: 'payload_damaged', message: 'It is damaged.' }, 500) });

    renderTraceRoutes([`/engine/runs?run=${SOURCE_ID}`]);
    const panel = await findPanel();
    await user.click(
      await panel.findByRole('button', { name: 'Edit the output of step 1 and fork' })
    );
    expect(await screen.findByText(/It is damaged/)).toBeInTheDocument();
    await user.type(screen.getByLabelText(/^Output of step 1/), '7');
    await user.click(screen.getByRole('button', { name: 'Arm fork' }));

    await screen.findByRole('dialog', { name: 'Fork armed' });
    expect(postedBody(`/v1/runs/${SOURCE_ID}/fork`)).toMatchObject({ overrides: [{ seq: 1, output: 7 }] });
  });

  it('shows why the server refused a fork', async () => {
    const user = userEvent.setup();
    serve({
      fork: () => jsonResponse({ code: 'invalid_request', message: 'invalid fork: no step 9' }, 400),
    });

    renderTraceRoutes([`/engine/runs?run=${SOURCE_ID}`]);
    await user.click(await (await findPanel()).findByRole('button', { name: 'Fork from step 3' }));
    const dialog = within(await screen.findByRole('dialog', { name: 'Fork from step 3' }));
    await user.click(dialog.getByRole('button', { name: 'Arm fork' }));

    expect(await dialog.findByRole('alert')).toHaveTextContent(
      'Could not arm the fork: invalid fork: no step 9'
    );
  });

  it('lists the armed forks of a run, each with a Release action', async () => {
    const user = userEvent.setup();
    const otherSource = { ...ARMED, id: '77777777-7777-4777-8777-777777777777', source_run_id: FORK_ID };
    serve({ armed: [ARMED, otherSource] });

    renderTraceRoutes([`/engine/runs?run=${SOURCE_ID}`]);
    const forks = within(await (await findPanel()).findByRole('region', { name: 'Armed forks' }));
    expect(forks.getAllByRole('link').map((link) => link.textContent)).toEqual([ARMED_ID]);
    const [list] = getRequests(fetchMock, '/v1/runs').filter(
      (url) => url.searchParams.get('status') === 'armed'
    );
    expect(list.searchParams.get('name')).toBe('release-agent');
    expect(list.searchParams.get('metadata_only')).toBe('true');

    await user.click(forks.getByRole('button', { name: `Release fork ${ARMED_ID}` }));
    await waitFor(() => expect(getRequests(fetchMock, `/v1/runs/${ARMED_ID}/release`)).toHaveLength(1));
  });

  it('links each fork that an agent joined to the compare view', async () => {
    const user = userEvent.setup();
    const { steps, gates, ...fork } = forkRun([]);
    serve({ runs: [SOURCE, { ...fork, steps, gates }], started: [fork, ARMED] });

    const { router } = renderTraceRoutes([`/engine/runs?project_id=${PROJECT_ID}&run=${SOURCE_ID}`]);
    const forks = within(await (await findPanel()).findByRole('region', { name: 'Started forks' }));
    expect(forks.getAllByRole('listitem')).toHaveLength(1);
    await user.click(forks.getByRole('link', { name: `Compare with fork ${FORK_ID}` }));

    expect(`${router.state.location.pathname}${router.state.location.search}`).toBe(
      `/engine/runs/compare?source=${SOURCE_ID}&fork=${FORK_ID}&project_id=${PROJECT_ID}`
    );
    expect(await screen.findByRole('table', { name: 'Steps of both runs' })).toBeInTheDocument();
  });

  it('links a fork to the compare view with its source run', async () => {
    serve({ runs: [SOURCE, forkRun([])] });

    renderTraceRoutes([`/engine/runs?run=${FORK_ID}`]);
    const fork = within(await (await findPanel()).findByRole('region', { name: 'Fork' }));
    expect(fork.getByRole('link', { name: 'Compare with the source run' })).toHaveAttribute(
      'href',
      `/engine/runs/compare?source=${SOURCE_ID}&fork=${FORK_ID}`
    );
  });

  it('offers no fork of an armed run, and says how to start the agent on it', async () => {
    serve({ runs: [SOURCE, { ...ARMED, steps: [], gates: [] }] });

    renderTraceRoutes([`/engine/runs?run=${ARMED_ID}`]);
    const panel = await findPanel();
    const fork = await panel.findByRole('region', { name: 'Fork' });
    expect(fork).toHaveTextContent(`Fork of ${SOURCE_ID}, replaying steps 1 to 2.`);
    expect(fork).toHaveTextContent(`continua run --fork ${ARMED_ID} -- <command>`);
    expect(within(fork).getByRole('button', { name: `Release fork ${ARMED_ID}` })).toBeInTheDocument();
    expect(panel.queryByRole('button', { name: /^Fork from step/ })).toBeNull();
  });
});

describe('the gate dialog', () => {
  const openGate = async (gates: Gate[]) => {
    const user = userEvent.setup();
    renderTraceRoutes([`/engine/runs?run=${FORK_ID}`]);
    const panel = await findPanel();
    const list = within(await panel.findByRole('region', { name: 'Gates' }));
    await user.click(list.getByRole('button', { name: `Decide gate of step ${gates[0].seq}` }));
    return { dialog: within(await screen.findByRole('dialog')), user };
  };

  it('shows the argument diff against the recorded candidate that is picked', async () => {
    serve({ runs: [SOURCE, forkRun([gate()])] });
    const { dialog, user } = await openGate([gate()]);

    expect(screen.getByRole('dialog', { name: 'Divergence: github/create_issue' })).toBeInTheDocument();
    const diff = await dialog.findByRole('table', { name: 'Argument diff' });
    expect(within(diff).getAllByRole('row').map((row) => row.textContent)).toEqual([
      'PathThis callStep 2',
      '$.title"Fix it now""Fix it"',
    ]);

    await user.click(dialog.getByRole('radio', { name: 'Step 3 github/create_issue' }));
    expect(within(dialog.getByRole('table', { name: 'Argument diff' })).getAllByRole('row')[1]).toHaveTextContent(
      '$.title"Fix it now""Docs"'
    );
  });

  it('shows two large integers that differ only in the last digit', async () => {
    const source = structuredClone(SOURCE);
    source.steps[1].input = { value: { id: 9007199254740992n }, size_bytes: 23 };
    const input = { value: { id: 9007199254740993n }, size_bytes: 23 };
    serve({ runs: [source, forkRun([gate({ input })])] });
    const { dialog } = await openGate([gate()]);

    const diff = await dialog.findByRole('table', { name: 'Argument diff' });
    expect(within(diff).getAllByRole('row')[1]).toHaveTextContent(
      '$.id90071992547409939007199254740992'
    );
  });

  it('offers the five choices of a divergence gate', async () => {
    serve({ runs: [SOURCE, forkRun([gate()])] });
    const { dialog } = await openGate([gate()]);

    const decision = within(dialog.getByRole('group', { name: 'Decision' }));
    expect(decision.getAllByRole('radio').map((radio) => (radio as HTMLInputElement).value)).toEqual([
      'use_recorded',
      'approve',
      'supply_result',
      'reject',
      'go_live',
    ]);
  });

  it.each([
    {
      label: 'Use the recorded result',
      fill: async (dialog: ReturnType<typeof within>, user: ReturnType<typeof userEvent.setup>) =>
        user.click(dialog.getByRole('radio', { name: 'Step 3 github/create_issue' })),
      body: { verdict: 'use_recorded', candidate_seq: 3 },
    },
    { label: 'Run live', body: { verdict: 'approve' } },
    {
      label: 'Supply a result',
      fill: async (dialog: ReturnType<typeof within>, user: ReturnType<typeof userEvent.setup>) =>
        user.type(dialog.getByLabelText('Result for the agent (JSON)'), '{{"number": 12}'),
      body: { verdict: 'supply_result', result: { number: 12 } },
    },
    {
      label: 'Reject',
      fill: async (dialog: ReturnType<typeof within>, user: ReturnType<typeof userEvent.setup>) =>
        user.type(dialog.getByLabelText('Comment (optional)'), 'Not twice.'),
      body: { verdict: 'reject', comment: 'Not twice.' },
    },
    { label: 'Go live from here', body: { verdict: 'go_live' } },
  ])('decides a divergence gate with "$label"', async ({ label, fill, body }) => {
    serve({ runs: [SOURCE, forkRun([gate()])] });
    const { dialog, user } = await openGate([gate()]);
    await dialog.findByRole('table', { name: 'Argument diff' });

    await user.click(dialog.getByRole('radio', { name: new RegExp(`^${label}`) }));
    await fill?.(dialog, user);
    await user.click(dialog.getByRole('button', { name: 'Decide' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    const sent = postedBody(`/v1/gates/${GATE_ID}/decision`) as Record<string, unknown>;
    expect(sent).toEqual({ ...body, decision_id: expect.any(String) });
  });

  it('keeps the dialog open with the reason when the gate was decided already', async () => {
    const decided = gate({
      status: 'rejected',
      decision: {
        decision_id: 'd-1',
        verdict: 'reject',
        scope: 'once',
        comment: 'Not twice.',
        decided_by: 'local',
        decided_at: '2026-12-16T10:03:00.000Z',
      },
    });
    serve({
      runs: [SOURCE, forkRun([gate()])],
      decide: () =>
        jsonResponse(
          { code: 'gate_decided', message: `gate ${GATE_ID} has decision d-1 already`, gate: decided },
          409
        ),
    });
    const { dialog, user } = await openGate([gate()]);

    await user.click(dialog.getByRole('radio', { name: /^Run live/ }));
    await user.click(dialog.getByRole('button', { name: 'Decide' }));

    const alert = await dialog.findByRole('alert');
    expect(alert).toHaveTextContent('Your decision was not stored.');
    expect(alert).toHaveTextContent(/Decided: Reject, by local, .* Comment: Not twice\./);
    expect(dialog.queryByRole('button', { name: 'Decide' })).toBeNull();
  });

  it('takes no decision when a poll says that the open gate expired', async () => {
    const run = forkRun([gate()]);
    serve({
      runs: [SOURCE, run],
      decide: () => {
        run.gates = [gate({ status: 'expired' })];
        return jsonResponse({ code: 'invalid_request', message: 'Another problem.' }, 400);
      },
    });
    const { dialog, user } = await openGate([gate()]);
    await user.click(dialog.getByRole('radio', { name: /^Run live/ }));
    await user.click(dialog.getByRole('button', { name: 'Decide' }));

    await waitFor(() =>
      expect(dialog.getByRole('alert')).toHaveTextContent('It expired before a decision.')
    );
    expect(dialog.queryByRole('button', { name: 'Decide' })).toBeNull();
  });

  it('shows the decision of a gate that is no longer pending', async () => {
    const decided = gate({
      status: 'approved',
      decision: {
        decision_id: 'd-1',
        verdict: 'use_recorded',
        candidate_seq: 3,
        scope: 'once',
        decided_by: 'local',
        decided_at: '2026-12-16T10:03:00.000Z',
      },
    });
    serve({ runs: [SOURCE, forkRun([decided])] });

    renderTraceRoutes([`/engine/runs?run=${FORK_ID}`]);
    const gates = within(await (await findPanel()).findByRole('region', { name: 'Gates' }));

    expect(gates.getByText('Decision: Use the recorded result (recorded step 3)')).toBeInTheDocument();
    expect(gates.queryByRole('button', { name: /^Decide/ })).toBeNull();
  });

  it('picks another candidate when a new read of the run no longer has the picked one', async () => {
    const run = forkRun([gate()]);
    let decisions = 0;
    serve({
      runs: [SOURCE, run],
      decide: () => {
        decisions += 1;
        if (decisions > 1) {
          return jsonResponse(gate({ status: 'approved' }));
        }
        // A later hit used step 2 meanwhile.
        run.gates = [gate({ candidates: [3] })];
        return jsonResponse(
          { code: 'invalid_request', message: 'invalid decision: step 3 used recorded step 2 already' },
          400
        );
      },
    });
    const { dialog, user } = await openGate([gate()]);
    await dialog.findByRole('table', { name: 'Argument diff' });

    await user.click(dialog.getByRole('button', { name: 'Decide' }));
    expect(await dialog.findByRole('alert')).toHaveTextContent('used recorded step 2 already');
    await waitFor(() =>
      expect(dialog.queryByRole('radio', { name: 'Step 2 github/create_issue' })).toBeNull()
    );
    expect(dialog.getByRole('radio', { name: 'Step 3 github/create_issue' })).toBeChecked();
    await user.click(dialog.getByRole('button', { name: 'Decide' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    const bodies = fetchMock.mock.calls
      .filter(([input]) => readRequestUrl(input as RequestInput).includes('/decision'))
      .map(([, init]) => JSON.parse(String((init as RequestInit).body)) as { candidate_seq: number });
    expect(bodies.map((body) => body.candidate_seq)).toEqual([2, 3]);
  });

  it('keeps Tab inside the dialog', async () => {
    serve({ runs: [SOURCE, forkRun([gate({ kind: 'approval', candidates: undefined })])] });
    const { dialog, user } = await openGate([gate()]);
    const close = dialog.getByRole('button', { name: 'Close' });
    const decide = dialog.getByRole('button', { name: 'Decide' });

    decide.focus();
    await user.tab();
    expect(close).toHaveFocus();
    await user.tab({ shift: true });
    expect(decide).toHaveFocus();
  });

  it('does not offer to use a recorded result when no candidate is left', async () => {
    const noCandidates = gate({ candidates: [] });
    serve({ runs: [SOURCE, forkRun([noCandidates])] });
    const { dialog } = await openGate([noCandidates]);

    expect(dialog.getByRole('radio', { name: /^Use the recorded result/ })).toBeDisabled();
    expect(dialog.getByRole('radio', { name: /^Run live/ })).toBeChecked();
  });

  it.each([
    { kind: 'in_doubt' as const, verdicts: ['supply_result', 'approve', 'reject'] },
    { kind: 'approval' as const, verdicts: ['approve', 'reject'] },
  ])('offers only the verdicts that a $kind gate takes', async ({ kind, verdicts }) => {
    const other = gate({ kind, candidates: undefined });
    serve({ runs: [SOURCE, forkRun([other])] });
    const { dialog } = await openGate([other]);

    expect(dialog.getByText('Arguments of the call')).toBeInTheDocument();
    const decision = within(dialog.getByRole('group', { name: 'Decision' }));
    expect(decision.getAllByRole('radio').map((radio) => (radio as HTMLInputElement).value)).toEqual(
      verdicts
    );
    expect(GATE_CHOICES[kind].map((choice) => choice.verdict)).toEqual(verdicts);
  });

  const approval = (overrides: Partial<Gate> = {}) =>
    gate({ kind: 'approval', candidates: undefined, policy_version: 1, ...overrides });
  const decide = async (dialog: ReturnType<typeof within>, user: ReturnType<typeof userEvent.setup>) =>
    user.click(dialog.getByRole('button', { name: 'Decide' }));
  const sentDecision = () =>
    postedBody(`/v1/gates/${GATE_ID}/decision`) as Record<string, unknown>;

  it.each([
    { kind: 'approval' as const, choice: /^Approve/ },
    { kind: 'divergence' as const, choice: /^Run live/ },
  ])('approves a $kind gate with edited arguments', async ({ kind, choice }) => {
    const waiting = gate({ kind, policy_version: 1, input: { value: { id: 9007199254740993n, title: 'Fix' }, size_bytes: 40 } });
    serve({ runs: [SOURCE, forkRun([waiting])] });
    const { dialog, user } = await openGate([waiting]);

    await user.click(dialog.getByRole('radio', { name: choice }));
    await user.click(dialog.getByRole('checkbox', { name: 'Edit the arguments' }));
    const field = dialog.getByLabelText('Arguments to run with (JSON)');
    expect(field).toHaveValue('{\n  "id": 9007199254740993,\n  "title": "Fix"\n}');
    expect(dialog.queryByRole('radio', { name: /^Also equal calls/ })).toBeNull();
    for (const [text, problem] of [
      ['{{', 'must be valid JSON'],
      ['[[1]', 'must be a JSON object'],
      ['null', 'must be a JSON object'],
    ]) {
      await user.clear(field);
      await user.type(field, text);
      await decide(dialog, user);
      expect(dialog.getByText(new RegExp(problem))).toBeInTheDocument();
    }
    expect(fetchMock.mock.calls.filter(([, init]) => (init as RequestInit)?.method === 'POST')).toEqual([]);
    await user.clear(field);
    await user.type(field, '{{"id": 9007199254740995}');
    await decide(dialog, user);

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    const [, init] = fetchMock.mock.calls.find(([input]) =>
      readRequestUrl(input as RequestInput).includes('/decision')
    )!;
    expect(String((init as RequestInit).body)).toContain('"edited_args":{"id":9007199254740995}');
  });

  it('sends no edits when the arguments stay the same', async () => {
    serve({ runs: [SOURCE, forkRun([approval()])] });
    const { dialog, user } = await openGate([approval()]);
    await user.click(dialog.getByRole('checkbox', { name: 'Edit the arguments' }));
    await decide(dialog, user);
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(sentDecision()).toEqual({ decision_id: expect.any(String), verdict: 'approve' });
  });

  it('approves equal calls of the run, and drops the scope with a rejection or an edit', async () => {
    serve({ runs: [SOURCE, forkRun([approval()])] });
    const { dialog, user } = await openGate([approval()]);
    expect(dialog.getByRole('radio', { name: /^This call/ })).toBeChecked();
    await user.click(dialog.getByRole('radio', { name: /^Also equal calls of this run/ }));
    await user.click(dialog.getByRole('radio', { name: /^Reject/ }));
    expect(dialog.queryByRole('radio', { name: /^This call/ })).toBeNull();
    await user.click(dialog.getByRole('radio', { name: /^Approve/ }));
    await user.click(dialog.getByRole('checkbox', { name: 'Edit the arguments' }));
    await user.click(dialog.getByRole('checkbox', { name: 'Edit the arguments' }));
    expect(dialog.getByRole('radio', { name: /^This call/ })).toBeChecked();
    await user.click(dialog.getByRole('radio', { name: /^Also equal calls of this run/ }));
    await decide(dialog, user);
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(sentDecision()).toEqual({
      decision_id: expect.any(String),
      verdict: 'approve',
      scope: 'run_tool_args',
    });
  });

  it('offers no edits for a write in doubt, and a scope only for the approval of a policy', async () => {
    const inDoubt = gate({ kind: 'in_doubt', candidates: undefined, policy_version: 1 });
    serve({ runs: [SOURCE, forkRun([inDoubt])] });
    const first = await openGate([inDoubt]);
    await first.user.click(first.dialog.getByRole('radio', { name: /^It did not run/ }));
    expect(first.dialog.queryByRole('checkbox')).toBeNull();
    expect(first.dialog.queryByRole('radio', { name: /^This call/ })).toBeNull();
    cleanup();

    const held = approval({ policy_version: undefined });
    serve({ runs: [SOURCE, forkRun([held])] });
    const second = await openGate([held]);
    expect(second.dialog.getByRole('checkbox', { name: 'Edit the arguments' })).toBeInTheDocument();
    expect(second.dialog.queryByRole('radio', { name: /^This call/ })).toBeNull();
  });

  it('shows the original and the edited arguments of a decided gate', async () => {
    const decided = approval({
      status: 'consumed',
      decision: {
        decision_id: 'd-1',
        verdict: 'approve',
        scope: 'once',
        edited_args: { value: { repo: 'acme/app', title: 'Fix it later' }, size_bytes: 42 },
        decided_by: 'local',
        decided_at: '2026-12-16T10:03:00.000Z',
      },
    });
    const scoped = approval({
      id: '0193b6a0-0000-7000-8000-0000000000aa',
      seq: 3,
      status: 'consumed',
      decision: { ...decided.decision!, edited_args: undefined, scope: 'run_tool_args' },
    });
    const run = forkRun([decided, scoped]);
    run.steps[1] = { ...run.steps[1], effective_input: { size_bytes: 42 } };
    serve({ runs: [SOURCE, run] });

    renderTraceRoutes([`/engine/runs?run=${FORK_ID}`]);
    const panel = await findPanel();
    const gates = within(await panel.findByRole('region', { name: 'Gates' }));
    expect(gates.getByText('Decision: Approve with edited arguments')).toBeInTheDocument();
    expect(gates.getByText('Decision: Approve, also for equal calls of this run')).toBeInTheDocument();
    const diff = await gates.findByRole('table', { name: 'Edited arguments' });
    expect(within(diff).getAllByRole('row').map((row) => row.textContent)).toEqual([
      'PathThe agent sentThe call ran with',
      '$.title"Fix it now""Fix it later"',
    ]);
    expect(panel.getByText('edited arguments')).toBeInTheDocument();
  });

  it('links the armed fork that holds a write', async () => {
    const user = userEvent.setup();
    const hold = gate({ kind: 'approval', run_id: SHIM_RUN_ID, origin_run_id: ARMED_ID, candidates: undefined });
    serve({
      runs: [
        SOURCE,
        { ...RUN, id: SHIM_RUN_ID, status: 'waiting_gate', ended_at: undefined, steps: [], gates: [hold] },
      ],
    });

    const { router } = renderTraceRoutes([`/engine/runs?run=${SHIM_RUN_ID}`]);
    const gates = within(await (await findPanel()).findByRole('region', { name: 'Gates' }));
    expect(gates.getByText(/holds this write/)).toBeInTheDocument();
    await user.click(gates.getByRole('link', { name: ARMED_ID }));

    expect(router.state.location.search).toBe(`?run=${ARMED_ID}`);
  });

  it('links the run whose call left an approval of the policy', async () => {
    const adopted = gate({
      kind: 'approval',
      run_id: SHIM_RUN_ID,
      origin_run_id: ARMED_ID,
      policy_version: 1,
      candidates: undefined,
    });
    serve({
      runs: [
        SOURCE,
        { ...RUN, id: SHIM_RUN_ID, status: 'waiting_gate', ended_at: undefined, steps: [], gates: [adopted] },
      ],
    });

    renderTraceRoutes([`/engine/runs?run=${SHIM_RUN_ID}`]);
    const gates = within(await (await findPanel()).findByRole('region', { name: 'Gates' }));
    expect(gates.getByText(/Opened by run/)).toBeInTheDocument();
    expect(gates.queryByText(/holds this write/)).not.toBeInTheDocument();
    expect(gates.getByRole('link', { name: ARMED_ID })).toBeInTheDocument();
  });
});
