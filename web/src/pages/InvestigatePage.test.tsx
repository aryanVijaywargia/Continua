import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AIRunEvent, AIRunRequest, AISettings } from '../api/client';
import { downloadTextFile } from '../utils/downloadText';
import {
  TRACE_ONE,
  TRACE_TWO,
  buildFetchHandler,
  jsonResponse,
  readRequestUrl,
  renderTraceRoutes,
  type RequestInput,
} from './testUtils';

vi.mock('../utils/downloadText', () => ({ downloadTextFile: vi.fn() }));

const PROJECT = '11111111-1111-4111-8111-111111111111';
const THREAD_A = 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa';
const THREAD_B = 'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb';
const CREATED = 'cccccccc-cccc-4ccc-8ccc-cccccccccccc';

const READY: AISettings = {
  provider: 'openai',
  base_url: 'https://api.openai.com/v1',
  model: 'gpt-5',
  fast_model: '',
  from_env: [],
  api_key: { set: true, source: 'keychain', last4: 'a1b2' },
  redact: true,
  remote_host: 'api.openai.com',
  consent_required: false,
  daily_token_cap: 2_000_000,
  trace_runs: false,
  providers: [{ name: 'openai', base_url: 'https://api.openai.com/v1', needs_key: true }],
  capabilities: { tools: true, parallel_tools: true, context_window: 128_000, cache: true },
};

/** A run that found two traces and cites one, whose name is a formula. */
function finishedRun(runId: string, question: string): AIRunEvent[] {
  const url = (id: string) => `/traces/${id}?project_id=${PROJECT}`;
  const cited = { kind: 'trace', id: TRACE_ONE.id, name: '=HYPERLINK("x")', url: url(TRACE_ONE.id) };
  const list = [
    { type: 'run.started', text: question, mode: 'fast', model: 'gpt-5' },
    { type: 'tool.started', tool: 'search_traces', args: { filters: [{ field: 'status' }] } },
    {
      type: 'tool.finished',
      tool: 'search_traces',
      tool_seq: 2,
      text: '2 traces',
      duration_ms: 12,
      entities: [
        { ...cited, status: 'FAILED' },
        { kind: 'trace', id: TRACE_TWO.id, name: 'latency', url: url(TRACE_TWO.id) },
      ],
    },
    { type: 'evidence', entities: [cited] },
    { type: 'text.delta', text: `It is [[trace:${TRACE_ONE.id}]].` },
    { type: 'run.finished', status: 'done' },
  ];
  return list.map((event, index) => ({ seq: index + 1, run_id: runId, ...event }) as AIRunEvent);
}

function eventStream(events: AIRunEvent[]): Response {
  return new Response(events.map((event) => `data: ${JSON.stringify(event)}\n\n`).join(''));
}

let fetchMock: ReturnType<typeof vi.fn>;
let asked: { threadId: string; request: AIRunRequest }[];
let deleted: string[];

function serve({
  settings = READY,
  threads = {},
  onAsk = (request) => eventStream(finishedRun('run-new', request.message)),
}: {
  settings?: AISettings;
  threads?: Record<string, AIRunEvent[][]>;
  onAsk?: (request: AIRunRequest) => Response;
} = {}) {
  asked = [];
  deleted = [];
  const thread = (id: string) => ({
    id,
    scope_kind: 'project',
    title: `Chat ${id[0]}`,
    created_at: '2026-03-14T10:00:00Z',
    updated_at: '2026-03-14T10:00:00Z',
  });
  fetchMock = vi.fn(
    buildFetchHandler({
      ai: (url, init) => {
        const path = url.pathname.replace('/api/ai/', '');
        if (path === 'settings') {
          return jsonResponse(settings);
        }
        if (path === 'threads') {
          return init?.method === 'POST'
            ? jsonResponse(thread(CREATED), 201)
            : jsonResponse({ threads: Object.keys(threads).map(thread) });
        }
        if (path.endsWith('/runs')) {
          const request = JSON.parse(String(init?.body)) as AIRunRequest;
          asked.push({ threadId: path.split('/')[1], request });
          return onAsk(request);
        }
        if (path.endsWith('/result')) {
          return jsonResponse({ result: { note: 'stored result' } });
        }
        const id = path.replace('threads/', '');
        if (init?.method === 'DELETE') {
          deleted.push(id);
          delete threads[id];
          return new Response(null, { status: 204 });
        }
        return threads[id]
          ? jsonResponse({
              thread: thread(id),
              runs: threads[id].map((events) => ({ run: { id: events[0].run_id }, events })),
            })
          : jsonResponse({ code: 'not_found', message: 'The project has no such thread or run' }, 404);
      },
    })
  );
  vi.stubGlobal('fetch', fetchMock);
}

const requestedPaths = () =>
  fetchMock.mock.calls.map(([input]) => new URL(readRequestUrl(input as RequestInput), 'http://x').pathname);

function open(path: string, state?: unknown) {
  const [pathname, search = ''] = path.split('?');
  return renderTraceRoutes([
    { pathname, search: `?project_id=${PROJECT}${search && `&${search}`}`, state },
  ]);
}

const question = () => screen.findByRole('textbox', { name: 'Question' });
const work = () => within(screen.getByRole('region', { name: 'Steps and evidence' }));

beforeEach(() => vi.mocked(downloadTextFile).mockClear());
afterEach(() => vi.unstubAllGlobals());

describe('the Investigate page', () => {
  it('does not exist, and asks nothing, when the server has no AI features', async () => {
    fetchMock = vi.fn(buildFetchHandler());
    vi.stubGlobal('fetch', fetchMock);
    open('/investigate');
    expect(await screen.findByRole('heading', { name: 'Page not found' })).toBeVisible();
    expect(requestedPaths()).toEqual(['/api/health']);
  });

  it('does not exist for an address that is no chat', async () => {
    serve();
    open('/investigate/latest');
    expect(await screen.findByRole('heading', { name: 'Page not found' })).toBeVisible();
  });

  it('opens the chat that the URL names, and follows the URL to another one', async () => {
    serve({
      threads: {
        [THREAD_A]: [finishedRun('run-a', 'About A')],
        [THREAD_B]: [finishedRun('run-b', 'About B')],
      },
    });
    const { router } = open(`/investigate/${THREAD_A}`);
    expect(await screen.findByRole('article', { name: 'About A' })).toBeInTheDocument();

    const chats = within(screen.getByRole('navigation', { name: 'Chats' }));
    await userEvent.click(chats.getByRole('link', { name: /Chat b/ }));
    expect(await screen.findByRole('article', { name: 'About B' })).toBeInTheDocument();
    expect(screen.queryByRole('article', { name: 'About A' })).not.toBeInTheDocument();
    expect(router.state.location.pathname).toBe(`/investigate/${THREAD_B}`);

    await act(() => router.navigate(-1));
    expect(await screen.findByRole('article', { name: 'About A' })).toBeInTheDocument();

    await userEvent.click(screen.getAllByRole('button', { name: 'New chat' })[0]);
    expect(router.state.location.pathname).toBe('/investigate');
    expect(screen.queryByRole('article')).not.toBeInTheDocument();
    expect(await question()).toHaveFocus();
  });

  it('puts a new chat into the URL, and sends the question once with its scope', async () => {
    serve();
    const { router } = open('/investigate');
    const field = await question();
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Trace status' }), 'failed');
    await userEvent.click(screen.getByRole('button', { name: 'Engine runs only' }));
    expect(router.state.location.search).toContain('status=failed');
    expect(asked).toEqual([]);

    await userEvent.type(field, 'What broke?{Enter}');
    await screen.findByRole('article');
    expect(router.state.location.pathname).toBe(`/investigate/${CREATED}`);
    expect(asked).toHaveLength(1);
    expect(asked[0].threadId).toBe(CREATED);
    expect(asked[0].request.message).toMatch(
      /^What broke\?\n\nScope: only traces that have the status failed and are engine runs\. Searches and counts find no other traces\. The time now is /
    );
    expect(asked[0].request.filters).toEqual({ status: 'failed', engine_only: true });
    // The question shows what the model was told.
    expect(screen.getByRole('article')).toHaveTextContent('Scope: only traces that have the status');
    expect(requestedPaths()).not.toContain(`/api/ai/threads/${CREATED}`);
  });

  it('asks a question again with the scope that it had, and with the time of now', async () => {
    serve({
      onAsk: (request) =>
        eventStream([
          { ...finishedRun('run-x', request.message)[0], filters: request.filters },
          { seq: 2, run_id: 'run-x', type: 'run.finished', status: 'cancelled', created_at: '' },
        ]),
    });
    open('/investigate?range=24h&status=failed');
    await userEvent.type(await question(), 'What broke?{Enter}');
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Trace status' }), '');
    const again = await screen.findByRole('button', { name: 'Ask again' });
    vi.useFakeTimers({ now: Date.now() + 3_600_000, toFake: ['Date'] });
    fireEvent.click(again);
    vi.useRealTimers();
    await waitFor(() => expect(asked).toHaveLength(2));
    const [first, second] = asked.map(({ request }) => request);
    expect(second.filters).toEqual(first.filters);
    expect(second.filters).toMatchObject({ status: 'failed' });
    const [scope, time] = first.message.split('The time now is ');
    expect(second.message.startsWith(`${scope}The time now is `)).toBe(true);
    expect(second.message.endsWith(time)).toBe(false);
  });

  it('asks a question without a scope again without the scope of the chips', async () => {
    serve({
      threads: {
        [THREAD_A]: [
          [
            finishedRun('run-a', 'Why?')[0],
            { seq: 2, run_id: 'run-a', type: 'run.finished', status: 'cancelled', created_at: '' },
          ],
        ],
      },
    });
    open(`/investigate/${THREAD_A}?status=failed`);
    await userEvent.click(await screen.findByRole('button', { name: 'Ask again' }));
    await waitFor(() => expect(asked).toHaveLength(1));
    expect(asked[0].request.filters).toEqual({});
    expect(asked[0].request.message).toMatch(/^Why\?\n\nScope: all traces\./);
  });

  it('says that a chat is gone, and starts a new one', async () => {
    serve();
    const { router } = open(`/investigate/${THREAD_A}`);
    expect(await screen.findByRole('alert')).toHaveTextContent('This chat was deleted.');
    await userEvent.click(screen.getByRole('button', { name: 'Start a new chat' }));
    expect(router.state.location.pathname).toBe('/investigate');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(await question()).toHaveFocus();
  });

  it('keeps the question, and no empty chat, when the daily cap is used up', async () => {
    let full = true;
    serve({
      onAsk: (request) =>
        full
          ? jsonResponse({ code: 'daily_token_cap', message: 'cap' }, 429)
          : eventStream(finishedRun('run-new', request.message)),
    });
    const { router } = open('/investigate');
    await userEvent.type(await question(), 'What broke?{Enter}');
    expect(await screen.findByRole('alert')).toHaveTextContent('The daily token cap is used up.');
    expect(screen.getByText('What broke?')).toBeInTheDocument();
    expect(deleted).toEqual([CREATED]);
    expect(router.state.location.pathname).toBe('/investigate');

    full = false;
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await screen.findByRole('article', { name: /^What broke/ })).toBeInTheDocument();
    expect(router.state.location.pathname).toBe(`/investigate/${CREATED}`);
  });

  it('opens the new chat when the server does not answer, because the run can exist', async () => {
    serve({
      onAsk: () => {
        throw new TypeError('Failed to fetch');
      },
    });
    const { router } = open('/investigate');
    await userEvent.type(await question(), 'What broke?{Enter}');
    expect(await screen.findByRole('alert')).toHaveTextContent('The Continua server did not answer.');
    expect(router.state.location.pathname).toBe(`/investigate/${CREATED}`);
    expect(deleted).toEqual([]);
  });

  it('deletes the open chat after a confirmation', async () => {
    serve({ threads: { [THREAD_A]: [finishedRun('run-a', 'About A')] } });
    const { router } = open(`/investigate/${THREAD_A}`);
    await userEvent.click(await screen.findByRole('button', { name: 'Delete chat' }));
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.getByRole('button', { name: 'Delete chat' })).toHaveFocus();
    expect(deleted).toEqual([]);

    await userEvent.keyboard('{Enter}');
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }));
    expect(await screen.findByText('No chats yet.')).toBeInTheDocument();
    expect(deleted).toEqual([THREAD_A]);
    expect(router.state.location.pathname).toBe('/investigate');
    expect(screen.queryByRole('article')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Delete chat' })).not.toBeInTheDocument();
    expect(await question()).toHaveFocus();
  });

  it('needs a model that calls tools', async () => {
    serve({ settings: { ...READY, capabilities: { ...READY.capabilities!, tools: false } } });
    open('/investigate');
    expect(
      await screen.findByRole('link', { name: 'Test the connection in Settings' })
    ).toBeInTheDocument();
    expect(screen.queryByRole('textbox', { name: 'Question' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Which traces failed/ })).not.toBeInTheDocument();
  });
});

describe('a question from the command palette', () => {
  it('waits in the field until the user sends it', async () => {
    serve({ threads: { [THREAD_A]: [finishedRun('run-a', 'About A')] } });
    const { router } = open(`/investigate/${THREAD_A}`);
    await screen.findByRole('article', { name: 'About A' });
    await act(() =>
      router.navigate(`/investigate?project_id=${PROJECT}`, { state: { question: 'Why slow?' } })
    );
    expect(await question()).toHaveValue('Why slow?');
    expect(await question()).toHaveFocus();
    expect(screen.getByText('Send goes to api.openai.com')).toBeInTheDocument();
    expect(asked).toEqual([]);

    await userEvent.keyboard('{Enter}');
    await waitFor(() => expect(asked).toHaveLength(1));
    expect(await question()).toHaveValue('');
  });

  it('becomes a search of the traces when no model is configured', async () => {
    serve({ settings: { ...READY, provider: '', model: '' } });
    const { router } = open('/investigate', { question: 'checkout timeout' });
    await waitFor(() => expect(router.state.location.pathname).toBe('/traces'));
    const params = new URLSearchParams(router.state.location.search);
    expect(params.get('q')).toBe('checkout timeout');
    expect(params.get('project_id')).toBe(PROJECT);
  });

  it('shows the setup, not a search, when the user opens the page itself', async () => {
    serve({ settings: { ...READY, provider: '', model: '' } });
    open('/investigate');
    expect(
      await screen.findByRole('link', { name: 'Connect a model in Settings' })
    ).toBeInTheDocument();
  });
});

describe('the work of an answer', () => {
  it('shows a step with its arguments and its stored result', async () => {
    serve({ threads: { [THREAD_A]: [finishedRun('run-a', 'About A')] } });
    open(`/investigate/${THREAD_A}`);
    await screen.findByRole('article');
    expect(requestedPaths()).not.toContain('/api/ai/runs/run-a/steps/3/result');
    await userEvent.click(work().getByRole('button', { name: /search_traces/ }));
    expect(work().getByText(/"field": "status"/)).toBeInTheDocument();
    expect(await work().findByText(/stored result/)).toBeInTheDocument();
    expect(requestedPaths()).toContain('/api/ai/runs/run-a/steps/3/result');
  });

  it('lists the cited and the read records, and exports the rows that it shows', async () => {
    serve({ threads: { [THREAD_A]: [finishedRun('run-a', 'About A')] } });
    open(`/investigate/${THREAD_A}`);
    await screen.findByRole('article');
    await userEvent.click(work().getByRole('tab', { name: 'Evidence 2' }));
    const rows = work().getAllByRole('row').slice(1);
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveTextContent(`${TRACE_ONE.id}FAILEDYes1`);
    expect(within(rows[1]).getByRole('link', { name: 'latency' })).toHaveAttribute(
      'href',
      `/traces/${TRACE_TWO.id}?project_id=${PROJECT}`
    );

    await userEvent.click(work().getByRole('button', { name: 'Cited' }));
    await userEvent.click(work().getByRole('button', { name: 'Export CSV' }));
    expect(downloadTextFile).toHaveBeenCalledWith(
      'continua-evidence-run-a.csv',
      '\uFEFF"Kind","Name","ID","Trace ID","Status","Cited","Read in step"\r\n' +
        `"Trace","'=HYPERLINK(""x"")","${TRACE_ONE.id}","","FAILED","Yes","1"\r\n`
    );
  });

  it('shows the last question, or the one that the user picks', async () => {
    serve({
      threads: { [THREAD_A]: [finishedRun('run-1', 'First?'), finishedRun('run-2', 'Second?')] },
    });
    open(`/investigate/${THREAD_A}`);
    await screen.findByRole('article', { name: 'First?' });
    const picker = work().getByRole('combobox', { name: 'Question' });
    expect(picker).toHaveDisplayValue('2. Second?');
    fireEvent.change(picker, { target: { value: '0' } });
    expect(picker).toHaveDisplayValue('1. First?');

    await userEvent.type(await question(), 'Third?{Enter}');
    await waitFor(() =>
      expect(work().getByRole('combobox', { name: 'Question' })).toHaveDisplayValue('3. Third?')
    );
  });
});
