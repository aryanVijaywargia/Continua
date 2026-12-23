import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Gate, GateDecisionRequest, GateVerdict } from '../api/client';
import { stringifyExactJson } from '../utils/exactJson';
import { jsonResponse, readRequestUrl, renderTraceRoutes, type RequestInput } from './testUtils';

const PROJECT_ID = '11111111-1111-4111-8111-111111111111';
const RUN_ID = '22222222-2222-4222-8222-222222222222';
const FORK_ID = '33333333-3333-4333-8333-333333333333';
const SOURCE_ID = '44444444-4444-4444-8444-444444444444';
const NOW = Date.parse('2026-12-23T10:00:00.000Z');

function gate(id: string, overrides: Partial<Gate> = {}): Gate {
  return {
    id,
    kind: 'approval',
    status: 'pending',
    run_id: RUN_ID,
    seq: 1,
    origin_run_id: RUN_ID,
    server: 'github',
    tool: `merge_${id}`,
    input: { value: { repo: 'acme/app', pr: 7 }, size_bytes: 27 },
    on_timeout: 'deny',
    requested_at: '2026-12-23T09:00:00.000Z',
    expires_at: '2026-12-24T09:00:00.000Z',
    ...overrides,
  };
}

function decided(of: Gate, verdict: GateVerdict, overrides: Partial<Gate['decision']> = {}): Gate {
  return {
    ...of,
    status: verdict === 'reject' ? 'rejected' : 'approved',
    decision: {
      decision_id: 'other',
      verdict,
      scope: 'once',
      decided_by: 'local',
      decided_at: '2026-12-23T10:00:00.000Z',
      ...overrides,
    },
  };
}

const unavailable = () =>
  jsonResponse({ code: 'engine_unavailable', message: 'No journal here.' }, 501);

let fetchMock: ReturnType<typeof vi.fn>;
/** The gates of the server, by id. */
let gates: Map<string, Gate>;
let decisions: Array<{ id: string; request: GateDecisionRequest }>;
let listAnswer: (() => Response | Promise<Response>) | undefined;
let decisionAnswer: ((gate: Gate) => Response | undefined) | undefined;

function serve(...stored: Gate[]) {
  gates = new Map(stored.map((item) => [item.id, item]));
}

/** The server: the first decision wins, and the list has the pending gates by expiry. */
async function answer(input: RequestInput, init?: RequestInit): Promise<Response> {
  const url = new URL(readRequestUrl(input), 'http://localhost');
  if (url.pathname === '/v1/gates') {
    if (listAnswer) {
      return listAnswer();
    }
    expect(url.searchParams.get('status')).toBe('pending');
    expect(url.searchParams.get('order')).toBe('expiry');
    const pending = [...gates.values()]
      .filter((item) => item.status === 'pending')
      .sort((a, b) => a.expires_at.localeCompare(b.expires_at));
    const page = pending.slice(0, Number(url.searchParams.get('limit')));
    return new Response(stringifyExactJson({ gates: page, total: pending.length }));
  }
  if (url.pathname.startsWith('/v1/runs/')) {
    const isReplay = url.pathname.endsWith(FORK_ID);
    return jsonResponse({
      id: isReplay ? FORK_ID : SOURCE_ID,
      status: 'completed',
      ended_at: '2026-12-23T10:00:00.000Z',
      source_run_id: isReplay ? SOURCE_ID : undefined,
      gates: [],
      steps: [
        { run_id: SOURCE_ID, seq: 2, server: 'github', tool: 'merge', status: 'completed',
          input: { value: { repo: 'acme/app', pr: 6 }, size_bytes: 27 } },
        { run_id: SOURCE_ID, seq: 5, kind: 'undo', server: 'github', tool: 'merge_a', status: 'in_doubt' },
      ],
    });
  }
  const [, id, action] = /^\/v1\/gates\/([^/]+)(\/decision)?$/.exec(url.pathname) ?? [];
  const stored = gates.get(id);
  if (!stored) {
    return jsonResponse({ code: 'not_found', message: 'gate not found' }, 404);
  }
  if (!action) {
    return jsonResponse(stored);
  }
  const request = JSON.parse(String(init?.body)) as GateDecisionRequest;
  decisions.push({ id, request });
  const special = decisionAnswer?.(stored);
  if (special) {
    return special;
  }
  if (stored.status !== 'pending' && stored.decision?.decision_id !== request.decision_id) {
    const code = stored.decision ? 'gate_decided' : 'gate_closed';
    return jsonResponse({ code, message: 'closed', gate: stored }, 409);
  }
  const { candidate_seq, decision_id } = request;
  gates.set(id, decided(stored, request.verdict, { candidate_seq, decision_id }));
  return jsonResponse(gates.get(id));
}

const renderPage = () => renderTraceRoutes([`/approvals?project_id=${PROJECT_ID}`]);
const findCard = async (id: string) =>
  within(await screen.findByRole('listitem', { name: new RegExp(`/merge_${id}, step`) }));
const cardNames = () =>
  within(screen.getByRole('list', { name: 'Calls that wait' }))
    .getAllByRole('heading', { level: 2 })
    .map((heading) => heading.textContent);
const poll = () => act(() => vi.advanceTimersByTimeAsync(5_000));

let user: ReturnType<typeof userEvent.setup>;

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: NOW });
  user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  fetchMock = vi.fn(answer);
  vi.stubGlobal('fetch', fetchMock);
  decisions = [];
  listAnswer = undefined;
  decisionAnswer = undefined;
  serve();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('ApprovalsPage', () => {
  it('shows each pending gate, the first to expire first', async () => {
    serve(
      gate('late', { origin_run_id: FORK_ID }),
      gate('soon', {
        expires_at: '2026-12-23T10:00:42.000Z',
        on_timeout: 'allow',
        policy_rule: 'servers.github.tools[0]',
        policy_version: 3,
        input: { value: { id: 9007199254740993n }, size_bytes: 23 },
      })
    );
    renderPage();

    const soon = await findCard('soon');
    expect(document.title).toBe('Approvals · Continua');
    expect(cardNames()).toEqual(['github/merge_soon', 'github/merge_late']);
    expect(soon.getByText(/^\d\ds left, then allowed$/)).toBeInTheDocument();
    expect(soon.getByText('servers.github.tools[0] (version 3)')).toBeInTheDocument();
    expect(soon.getByRole('region', { name: /^Arguments of/ })).toHaveTextContent(
      '{ "id": 9007199254740993 }'
    );
    expect(soon.getByRole('link', { name: RUN_ID.slice(-8) })).toHaveAttribute(
      'href',
      `/engine/runs?run=${RUN_ID}&project_id=${PROJECT_ID}`
    );
    const late = await findCard('late');
    expect(late.getByText(/^(22h 59m|23h 00m) left, then denied$/)).toBeInTheDocument();
    expect(late.getByRole('link', { name: FORK_ID })).toBeInTheDocument();
    expect(late.queryByText('Rule')).toBeNull();
    // It only reads.
    const methods = fetchMock.mock.calls.map(([, init]) => (init as RequestInit).method ?? 'GET');
    expect(new Set(methods)).toEqual(new Set(['GET']));
  });

  it.each([
    { button: 'Approve', verdict: 'approve', status: 'Approved' },
    { button: 'Reject', verdict: 'reject', status: 'Rejected' },
  ])('decides with $button in place and keeps the card', async ({ button, verdict, status }) => {
    serve(gate('a'), gate('b', { expires_at: '2026-12-24T10:00:00.000Z' }));
    renderPage();
    const card = await findCard('a');
    await user.click(card.getByRole('button', { name: `${button} github/merge_a, step 1` }));

    const outcome = await card.findByText(new RegExp(`^Decided: ${button}, by local, `));
    expect(outcome).toHaveFocus();
    expect(card.getByText(status)).toBeInTheDocument();
    expect(card.queryByRole('button', { name: /^(Approve|Reject|Decide)/ })).toBeNull();
    expect(decisions).toEqual([{ id: 'a', request: { decision_id: expect.any(String), verdict } }]);
    // The next card stays where it is, so that a second click does not decide it.
    expect(await screen.findByText(/^1 pending/)).toBeInTheDocument();
    expect(cardNames()).toEqual(['github/merge_a', 'github/merge_b']);

    await user.click(screen.getByRole('button', { name: 'Clear finished' }));
    expect(cardNames()).toEqual(['github/merge_b']);
    expect(screen.queryByRole('button', { name: 'Clear finished' })).toBeNull();
    expect(screen.getByText(/^1 pending/)).toHaveFocus();
  });

  // The buttons of a card would move under the pointer, and a click would decide another call.
  it('puts a new gate below the others, also when it expires first', async () => {
    serve(gate('a'), gate('b', { expires_at: '2026-12-24T10:00:00.000Z' }));
    renderPage();
    await findCard('a');
    gates.set('urgent', gate('urgent', { expires_at: '2026-12-23T10:05:00.000Z' }));
    await poll();
    await findCard('urgent');
    expect(cardNames()).toEqual(['github/merge_a', 'github/merge_b', 'github/merge_urgent']);
    expect(screen.getByText('3 pending. A new one expires before others above it.')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Sort by expiry' }));
    expect(cardNames()).toEqual(['github/merge_urgent', 'github/merge_a', 'github/merge_b']);
    expect(screen.queryByRole('button', { name: 'Sort by expiry' })).toBeNull();
  });

  // The text of U+202E runs from right to left: "rm -rf efas/pmt/" is not what the call removes.
  it('shows the characters of a call that do not show, also in the inspector', async () => {
    serve(gate('a', { server: 'git\u202ehub', input: { value: { 'c\u200bmd': 'rm \u202e/tmp' }, size_bytes: 20 } }));
    renderPage();
    const card = await findCard('a');
    expect(cardNames()).toEqual(['git\\u202ehub/merge_a']);
    const args = card.getByRole('region', { name: /^Arguments of/ });
    expect(args).toHaveTextContent('{ "c\\u200bmd": "rm \\u202e/tmp" }');
    await user.click(card.getByRole('button', { name: 'Inspect the arguments' }));
    expect(args).toHaveTextContent('c\\u200bmd');
    expect(args).toHaveTextContent('"rm \\u202e/tmp"');
  });

  it('says which decision won when somebody else decided first', async () => {
    serve(gate('a'));
    renderPage();
    const card = await findCard('a');
    gates.set('a', decided(gate('a'), 'reject', { comment: 'Not into main.' }));
    await user.click(card.getByRole('button', { name: /^Approve/ }));

    const alert = await card.findByRole('alert');
    expect(alert).toHaveTextContent('Your decision was not stored. Decided: Reject, by local');
    expect(alert).toHaveTextContent('Comment: Not into main.');
    expect(card.getByText('Rejected')).toBeInTheDocument();
    expect(card.queryByRole('button', { name: /^Approve/ })).toBeNull();
  });

  it('says that a gate expired when a decision comes too late', async () => {
    serve(gate('a'));
    renderPage();
    const card = await findCard('a');
    gates.set('a', gate('a', { status: 'expired' }));
    await user.click(card.getByRole('button', { name: /^Approve/ }));

    expect(await card.findByRole('alert')).toHaveTextContent(
      'Your decision was not stored. It expired before a decision.'
    );
  });

  it('follows the server without a reload', async () => {
    renderPage();
    expect(await screen.findByText('No call waits for a decision')).toBeInTheDocument();

    serve(gate('a'), gate('b', { expires_at: '2026-12-24T10:00:00.000Z' }));
    await poll();
    const [a, b] = [await findCard('a'), await findCard('b')];

    gates.set('a', decided(gate('a'), 'approve'));
    gates.delete('b');
    await poll();
    expect(await a.findByText(/^Decided: Approve, by local/)).not.toHaveFocus();
    expect(await b.findByText('This gate is gone: its run was deleted.')).toBeInTheDocument();
    expect(screen.getByText('No call waits any more.')).toBeInTheDocument();
    expect(decisions).toEqual([]);
  });

  it('sends the same decision again after a lost answer', async () => {
    serve(gate('a'));
    let failures = 1;
    decisionAnswer = () =>
      failures-- > 0 ? jsonResponse({ code: 'error', message: 'The answer got lost.' }, 500) : undefined;
    renderPage();
    const card = await findCard('a');
    await user.click(card.getByRole('button', { name: /^Approve/ }));
    expect(await card.findByRole('alert')).toHaveTextContent(
      'Could not store the decision: The answer got lost.'
    );
    await waitFor(() =>
      expect(card.getByRole('button', { name: /^Approve/ })).not.toHaveAttribute('aria-disabled')
    );
    await user.click(card.getByRole('button', { name: /^Approve/ }));

    expect(await card.findByText(/^Decided: Approve/)).toBeInTheDocument();
    expect(decisions).toHaveLength(2);
    expect(decisions[0]).toEqual(decisions[1]);
  });

  it('opens the dialog of the run page for the other choices of a divergence', async () => {
    serve(gate('a', { kind: 'divergence', run_id: FORK_ID, origin_run_id: FORK_ID, candidates: [2] }));
    renderPage();
    const card = await findCard('a');
    expect(card.getByRole('button', { name: /^Run live/ })).toBeInTheDocument();
    await user.click(card.getByRole('button', { name: /^Other choices/ }));

    const dialog = within(await screen.findByRole('dialog', { name: 'Divergence: github/merge_a' }));
    const diff = await dialog.findByRole('table', { name: 'Argument diff' });
    expect(within(diff).getAllByRole('row')[1]).toHaveTextContent('$.pr76');
    await user.click(dialog.getByRole('button', { name: 'Decide' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(decisions[0].request).toMatchObject({ verdict: 'use_recorded', candidate_seq: 2 });
    expect(
      await card.findByText(/^Decided: Use the recorded result \(recorded step 2\), by local/)
    ).toHaveFocus();
  });

  it('has no button that runs a call in doubt again without the dialog', async () => {
    serve(gate('a', { kind: 'in_doubt' }));
    renderPage();
    const card = await findCard('a');
    expect(card.getByText(/This call may have run/)).toBeInTheDocument();
    expect(card.getAllByRole('button', { name: /github\/merge_a/ }).map((b) => b.textContent)).toEqual([
      'Reject',
      'Other choices…',
    ]);
  });

  it('says in the dialog what a decision does to an undo that may have run', async () => {
    serve(gate('a', { kind: 'in_doubt', run_id: SOURCE_ID, seq: 5, origin_run_id: SOURCE_ID }));
    renderPage();
    const card = await findCard('a');
    await user.click(card.getByRole('button', { name: /^Other choices/ }));

    const dialog = within(await screen.findByRole('dialog', { name: 'Undo in doubt: github/merge_a' }));
    await user.click(dialog.getByRole('radio', { name: /^It did not run: run it again/ }));
    await user.click(dialog.getByRole('button', { name: 'Decide' }));
    await waitFor(() => expect(decisions[0].request).toMatchObject({ verdict: 'approve' }));
  });

  it('keeps the open dialog and says what happened when the gate is decided meanwhile', async () => {
    serve(gate('a'));
    renderPage();
    const card = await findCard('a');
    await user.click(card.getByRole('button', { name: /^Decide with a comment/ }));
    const dialog = within(await screen.findByRole('dialog'));
    gates.set('a', decided(gate('a'), 'approve'));
    await poll();

    expect(await dialog.findByRole('alert')).toHaveTextContent(
      'This gate takes no decision any more. Decided: Approve, by local'
    );
    expect(dialog.queryByRole('button', { name: 'Decide' })).toBeNull();
    await user.click(dialog.getByText('Close'));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('says when it shows only the start of the arguments, and shows all in the inspector', async () => {
    const long = { body: 'x'.repeat(1300), hidden: 'the end' };
    serve(gate('a', { input: { value: long, size_bytes: 1330 } }));
    renderPage();
    const card = await findCard('a');
    expect(card.getByText('This is only the start of the arguments.')).toBeInTheDocument();
    expect(card.queryByText(/the end/)).toBeNull();
    await user.click(card.getByRole('button', { name: 'Inspect the arguments' }));
    expect(card.getByText(/the end/)).toBeInTheDocument();
    expect(card.queryByText('This is only the start of the arguments.')).toBeNull();
    await user.click(card.getByRole('button', { name: 'Close the inspector' }));
    expect(card.queryByText(/the end/)).toBeNull();
  });

  it('loads large arguments when the user asks for them', async () => {
    const sha256 = 'ab'.repeat(32);
    serve(gate('a', { input: { sha256, size_bytes: 20_480 } }));
    renderPage();
    const card = await findCard('a');
    const button = card.getByRole('button', { name: 'Show the arguments (20.0 KB)' });
    expect(fetchMock.mock.calls.some(([url]) => String(url).includes('payloads'))).toBe(false);
    fetchMock.mockImplementation(async (input: RequestInput, init?: RequestInit) =>
      readRequestUrl(input).includes(`/v1/payloads/${sha256}`)
        ? jsonResponse({ body: 'A long text' })
        : answer(input, init)
    );
    await user.click(button);
    expect(await card.findByText(/A long text/)).toBeInTheDocument();
  });

  it('says how many gates it leaves out', async () => {
    serve(...Array.from({ length: 101 }, (_, i) => gate(`g${i}`, { input: undefined })));
    renderPage();
    expect(await screen.findByText('101 pending. These 100 expire first.')).toBeInTheDocument();
  });

  it('shows a load error, retries, and keeps the cards when a later poll fails', async () => {
    listAnswer = () => jsonResponse({ code: 'engine_schema_newer', message: 'Newer schema.' }, 409);
    serve(gate('a'));
    renderPage();
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Could not load the approvals: Newer schema.'
    );
    const failing = listAnswer;
    listAnswer = undefined;
    await user.click(screen.getByRole('button', { name: 'Retry' }));
    await findCard('a');
    expect(screen.queryByRole('alert')).toBeNull();

    listAnswer = failing;
    await poll();
    expect(await screen.findByRole('alert')).toBeInTheDocument();
    expect(cardNames()).toEqual(['github/merge_a']);
  });

  it('says that a server in Postgres mode has no approvals, and stops asking', async () => {
    listAnswer = unavailable;
    renderPage();
    expect(await screen.findByText('This server has no approvals')).toBeInTheDocument();
    const requests = fetchMock.mock.calls.length;
    await poll();
    await poll();
    expect(fetchMock.mock.calls).toHaveLength(requests);
  });

  it('shows that it loads', async () => {
    listAnswer = () => new Promise<Response>(() => {});
    renderPage();
    expect(await screen.findByText('Loading the approvals...')).toBeInTheDocument();
  });
});
