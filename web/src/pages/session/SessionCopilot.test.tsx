import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AIRunEvent, AISettings } from '../../api/client';
import { setMatchMediaMatches } from '../../test/matchMedia';
import {
  SESSION_ID,
  TRACE_ONE,
  buildFetchHandler,
  getRequests,
  jsonResponse,
  renderTraceRoutes,
} from '../testUtils';

const READY: AISettings = {
  provider: 'ollama',
  base_url: 'http://127.0.0.1:11434/v1',
  model: 'qwen',
  fast_model: '',
  from_env: [],
  api_key: { set: false },
  redact: true,
  remote_host: '',
  consent_required: false,
  daily_token_cap: 0,
  trace_runs: false,
  providers: [{ name: 'ollama', base_url: 'http://127.0.0.1:11434/v1', needs_key: false }],
  capabilities: { tools: true, parallel_tools: true, context_window: 128_000, cache: false },
};
const CHAT = {
  id: 'chat-1',
  scope_kind: 'session',
  scope_id: SESSION_ID,
  title: 'What happened?',
  created_at: '2026-03-14T10:00:00Z',
  updated_at: '2026-03-14T10:00:00Z',
};
const TRACE_URL = `/traces/${TRACE_ONE.id}?project_id=p`;
const ANSWER = [
  { type: 'run.started', text: 'What happened?', mode: 'fast', model: 'qwen' },
  {
    type: 'evidence',
    entities: [
      { kind: 'trace', id: TRACE_ONE.id, name: 'checkout_turn', url: TRACE_URL },
      {
        kind: 'span',
        id: 'probe',
        trace_id: TRACE_ONE.id,
        name: 'health_probe',
        status: 'failed',
        url: `${TRACE_URL}&span=probe`,
      },
      { kind: 'session', id: SESSION_ID, name: 'this_session', url: `/sessions/${SESSION_ID}` },
    ],
  },
  {
    type: 'text.delta',
    text: `[[trace:${TRACE_ONE.id}]] failed in [[span:${TRACE_ONE.id}/probe]] of [[session:${SESSION_ID}]].`,
  },
  { type: 'run.finished', status: 'done' },
].map((event, index) => ({ seq: index + 1, run_id: 'run-1', ...event })) as AIRunEvent[];

let fetchMock: ReturnType<typeof vi.fn>;
let deleted: string[];

/** A server with the AI features and one saved chat about the session. A delete waits
 * for held. */
function serve(held: Promise<void> = Promise.resolve()) {
  deleted = [];
  fetchMock.mockImplementation(
    buildFetchHandler({
      ai: async (url, init) => {
        if (init?.method === 'DELETE') {
          await held;
          deleted.push(url.pathname);
          return new Response(null, { status: 204 });
        }
        switch (url.pathname) {
          case '/api/ai/settings':
            return jsonResponse(READY);
          case '/api/ai/threads':
            return jsonResponse({ threads: deleted.length > 0 ? [] : [CHAT] });
          default:
            return jsonResponse({ thread: CHAT, runs: [{ run: { id: 'run-1' }, events: ANSWER }] });
        }
      },
    })
  );
}

async function openPanel() {
  const view = renderTraceRoutes([`/sessions/${SESSION_ID}?copilot=1`]);
  return { ...view, panel: within(await screen.findByRole('complementary', { name: 'Copilot' })) };
}

beforeEach(() => {
  setMatchMediaMatches(true);
  fetchMock = vi.fn();
  vi.stubGlobal('fetch', fetchMock);
});
afterEach(() => vi.unstubAllGlobals());

describe('the copilot of a session', () => {
  it('does not exist, and asks nothing, when the server has no AI features', async () => {
    fetchMock.mockImplementation(buildFetchHandler());
    renderTraceRoutes([`/sessions/${SESSION_ID}?copilot=1`]);
    await screen.findByRole('button', { name: 'Export' });
    await userEvent.keyboard('{Meta>}i{/Meta}');
    expect(screen.queryByRole('button', { name: 'Copilot' })).not.toBeInTheDocument();
    expect(screen.queryByRole('complementary', { name: 'Copilot' })).not.toBeInTheDocument();
    expect(fetchMock.mock.calls.some(([input]) => String(input).includes('/api/ai/'))).toBe(false);
  });

  it('asks nothing before it opens, then shows the chats of the session and gives the focus back', async () => {
    serve();
    const { router } = renderTraceRoutes([
      { pathname: `/sessions/${SESSION_ID}`, state: { returnTo: '/sessions?q=a' } },
    ]);
    const button = await screen.findByRole('button', { name: 'Copilot' });
    expect(getRequests(fetchMock, '/api/ai/threads')).toEqual([]);

    await userEvent.keyboard('{Control>}i{/Control}');
    expect(await screen.findByRole('textbox', { name: 'Question' })).toHaveFocus();
    const [threads] = getRequests(fetchMock, '/api/ai/threads');
    expect(threads.searchParams.get('scope_kind')).toBe('session');
    expect(threads.searchParams.get('scope_id')).toBe(SESSION_ID);
    expect(router.state.location.state).toEqual({ returnTo: '/sessions?q=a' });

    await userEvent.keyboard('{Escape}');
    expect(screen.queryByRole('complementary', { name: 'Copilot' })).not.toBeInTheDocument();
    expect(button).toHaveFocus();
  });

  it('stays open when the view of the session changes', async () => {
    serve();
    const { panel, router } = await openPanel();
    await panel.findByRole('textbox', { name: 'Question' });
    await userEvent.click(screen.getByRole('tab', { name: 'Timeline' }));
    const search = new URLSearchParams(router.state.location.search);
    expect(search.get('view')).toBe('timeline');
    expect(search.get('copilot')).toBe('1');
    expect(screen.getByRole('complementary', { name: 'Copilot' })).toBeInTheDocument();
  });

  it('links a cited trace and step to their page, which leads back here', async () => {
    serve();
    const { panel, router } = await openPanel();
    expect(await panel.findByRole('link', { name: /checkout_turn/ })).toHaveAttribute(
      'href',
      TRACE_URL
    );
    expect(panel.getByText('this_session')).toBeVisible();
    expect(panel.queryByRole('link', { name: /this_session/ })).not.toBeInTheDocument();

    const step = panel.getByRole('link', { name: /health_probe/ });
    expect(step).toHaveAttribute('title', `probe in trace ${TRACE_ONE.id}`);
    expect(step).toHaveAttribute('href', `${TRACE_URL}&span=probe`);
    await userEvent.click(step);
    expect(router.state.location.pathname).toBe(`/traces/${TRACE_ONE.id}`);
    expect(router.state.location.state).toEqual({
      returnTo: expect.stringMatching(new RegExp(`^/sessions/${SESSION_ID}\\?.*copilot=1`)),
      openStep: true,
    });
  });

  it('deletes the open chat after a confirmation, and starts a new one', async () => {
    serve();
    const { panel } = await openPanel();
    await panel.findByRole('article');
    await userEvent.click(panel.getByRole('button', { name: 'Delete chat' }));
    expect(panel.getByRole('button', { name: 'Cancel' })).toHaveFocus();
    await userEvent.keyboard('{Escape}');
    expect(panel.getByRole('button', { name: 'Delete chat' })).toHaveFocus();
    expect(deleted).toEqual([]);

    await userEvent.click(panel.getByRole('button', { name: 'Delete chat' }));
    await userEvent.click(panel.getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(panel.queryByRole('article')).not.toBeInTheDocument());
    expect(deleted).toEqual(['/api/ai/threads/chat-1']);
    expect(panel.getByRole('textbox', { name: 'Question' })).toHaveFocus();
    expect(panel.queryByRole('button', { name: 'Delete chat' })).not.toBeInTheDocument();
    expect(panel.getByRole('button', { name: 'What happened in this session?' })).toBeVisible();
  });

  it('keeps the panel and the focus while a delete is pending', async () => {
    let release = () => {};
    serve(new Promise((resolve) => (release = resolve)));
    const { panel } = await openPanel();
    await panel.findByRole('article');
    await userEvent.click(panel.getByRole('button', { name: 'Delete chat' }));
    await userEvent.click(panel.getByRole('button', { name: 'Delete' }));
    const button = panel.getByRole('button', { name: 'Delete' });
    await waitFor(() => expect(button).toHaveAttribute('aria-disabled', 'true'));
    expect(button).toHaveFocus();
    await userEvent.keyboard('{Escape}');
    expect(screen.getByRole('complementary', { name: 'Copilot' })).toBeInTheDocument();
    expect(button).toHaveFocus();
    release();
    await waitFor(() => expect(panel.queryByRole('article')).not.toBeInTheDocument());
    expect(deleted).toEqual(['/api/ai/threads/chat-1']);
  });
});
