import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AIRunEvent, AIRunRequest, AISettings, TraceDetail } from '../../api/client';
import { setMatchMediaMatches } from '../../test/matchMedia';
import {
  TRACE_DETAIL,
  TRACE_ONE,
  buildFetchHandler,
  createSpan,
  jsonResponse,
  readRequestUrl,
  renderTraceRoutes,
  type RequestInput,
} from '../testUtils';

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
const THREAD = {
  id: 'thread-1',
  scope_kind: 'trace',
  scope_id: TRACE_ONE.id,
  title: 'Why did this fail?',
  created_at: '2026-03-14T10:00:00Z',
  updated_at: '2026-03-14T10:00:00Z',
};
const SPAN = createSpan({ span_id: 'probe', name: 'health_probe', status: 'FAILED' });
const CITED = `[[span:${TRACE_ONE.id}/probe]]`;

type Event = Partial<AIRunEvent>;

const STARTED: Event = { type: 'run.started', text: 'Why did this fail?', mode: 'fast', model: 'gpt-5' };
const EVIDENCE: Event = {
  type: 'evidence',
  entities: [
    {
      kind: 'span',
      id: 'probe',
      trace_id: TRACE_ONE.id,
      name: 'health_probe',
      status: 'failed',
      url: `/traces/${TRACE_ONE.id}?span=probe`,
    },
  ],
};
const DONE: Event = { type: 'run.finished', status: 'done' };

function events(runId: string, list: Event[], firstSeq = 1): AIRunEvent[] {
  return list.map((event, index) => ({ seq: firstSeq + index, run_id: runId, ...event }) as AIRunEvent);
}

/** An event stream that the test writes to. */
function openStream() {
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  const body = new ReadableStream<Uint8Array>({ start: (c) => void (controller = c) });
  return {
    response: new Response(body),
    send: (list: AIRunEvent[]) => {
      for (const event of list) {
        controller.enqueue(new TextEncoder().encode(`data: ${JSON.stringify(event)}\n\n`));
      }
    },
    close: () => controller.close(),
  };
}

let fetchMock: ReturnType<typeof vi.fn>;
let asked: AIRunRequest[];

/** A server with the AI features. `threads` are the runs of each saved chat. */
function serve({
  settings = READY,
  threads = {},
  onAsk = () => jsonResponse({ code: 'internal_error', message: 'no answer' }, 500),
  onFollow,
  trace = { status: 'FAILED' },
}: {
  settings?: AISettings;
  threads?: Record<string, AIRunEvent[][]>;
  onAsk?: () => Response;
  onFollow?: (url: URL) => Response;
  trace?: Partial<TraceDetail>;
} = {}) {
  let current = settings;
  asked = [];
  fetchMock = vi.fn(
    buildFetchHandler({
      detail: () => jsonResponse({ ...TRACE_DETAIL, ...trace }),
      spans: () => jsonResponse({ spans: [SPAN] }),
      timeline: () =>
        jsonResponse({ events: [], trace_status: trace.status, has_more: false }),
      ai: (url, init) => {
        const path = url.pathname.replace('/api/ai/', '');
        if (path === 'settings') {
          if (init?.method === 'PUT') {
            current = { ...current, consent_required: false };
          }
          return jsonResponse(current);
        }
        if (path === 'threads') {
          return init?.method === 'POST'
            ? jsonResponse(THREAD, 201)
            : jsonResponse({
                threads: Object.keys(threads).map((id) => ({ ...THREAD, id, title: `Chat ${id}` })),
              });
        }
        if (path.endsWith('/runs')) {
          asked.push(JSON.parse(String(init?.body)));
          return onAsk();
        }
        if (path.endsWith('/events')) {
          return onFollow!(url);
        }
        if (path.endsWith('/cancel')) {
          return new Response(null, { status: 204 });
        }
        const id = path.replace('threads/', '');
        return jsonResponse({
          thread: { ...THREAD, id },
          runs: (threads[id] ?? []).map((list) => ({ run: { id: list[0].run_id }, events: list })),
        });
      },
    })
  );
  vi.stubGlobal('fetch', fetchMock);
}

const aiRequests = () =>
  fetchMock.mock.calls
    .map(([input]) => readRequestUrl(input as RequestInput))
    .filter((url) => url.includes('/api/ai/'));

async function openPanel(search = '') {
  const view = renderTraceRoutes([`/traces/${TRACE_ONE.id}?copilot=1${search}`]);
  return { ...view, panel: within(await screen.findByRole('complementary', { name: 'Copilot' })) };
}

beforeEach(() => setMatchMediaMatches(true));
afterEach(() => vi.unstubAllGlobals());

describe('the copilot of a trace', () => {
  it('does not exist, and asks nothing, when the server has no AI features', async () => {
    fetchMock = vi.fn(buildFetchHandler());
    vi.stubGlobal('fetch', fetchMock);
    renderTraceRoutes([`/traces/${TRACE_ONE.id}?copilot=1`]);
    await screen.findByRole('button', { name: /Export JSON/ });
    await userEvent.keyboard('{Meta>}i{/Meta}');
    expect(screen.queryByRole('button', { name: 'Copilot' })).not.toBeInTheDocument();
    expect(screen.queryByRole('complementary', { name: 'Copilot' })).not.toBeInTheDocument();
    expect(aiRequests()).toEqual([]);
  });

  it('asks nothing of the AI routes before it opens', async () => {
    serve();
    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);
    const button = await screen.findByRole('button', { name: 'Copilot' });
    expect(aiRequests()).toEqual([]);

    await userEvent.keyboard('{Control>}i{/Control}');
    expect(await screen.findByRole('textbox', { name: 'Question' })).toHaveFocus();
    await userEvent.keyboard('{Escape}');
    expect(screen.queryByRole('complementary', { name: 'Copilot' })).not.toBeInTheDocument();
    expect(button).toHaveFocus();
  });

  it('shows how to connect a model, or to use a coding agent', async () => {
    serve({ settings: { ...READY, provider: '', model: '' } });
    const { panel } = await openPanel();
    expect(await panel.findByRole('link', { name: 'Connect a model in Settings' })).toHaveAttribute(
      'href',
      expect.stringMatching(/^\/settings/)
    );
    expect(panel.getByText(/continua mcp serve --project/)).toBeInTheDocument();
    expect(panel.queryByRole('textbox')).not.toBeInTheDocument();
  });

  it('says that the key is missing', async () => {
    serve({ settings: { ...READY, api_key: { set: false } } });
    const { panel } = await openPanel();
    expect(await panel.findByRole('heading', { name: 'The API key is missing' })).toBeVisible();
    expect(panel.queryByRole('textbox')).not.toBeInTheDocument();
  });

  it('asks for consent before the first question to a remote host', async () => {
    serve({ settings: { ...READY, consent_required: true } });
    const { panel } = await openPanel();
    expect(
      await panel.findByRole('heading', { name: 'Send data to api.openai.com?' })
    ).toBeVisible();
    await userEvent.click(panel.getByRole('button', { name: 'Agree and continue' }));
    expect(await panel.findByRole('textbox', { name: 'Question' })).toHaveFocus();
  });

  it('says that a model without tool calls knows only a summary, and has no Pro mode', async () => {
    serve({
      settings: {
        ...READY,
        capabilities: { ...READY.capabilities!, tools: false, tested_at: '2026-03-14T10:00:00Z' },
      },
    });
    const { panel } = await openPanel();
    expect(await panel.findByText(/This model does not call tools/)).toBeVisible();
    expect(panel.queryByRole('button', { name: 'Pro' })).not.toBeInTheDocument();
  });

  it.each([
    [{ status: 'COMPLETED' }, ['Where did the time go?']],
    [{ status: 'FAILED' }, ['Why did this fail?', 'Where did the time go?']],
    [
      { status: 'RUNNING', engine: { ...TRACE_DETAIL.engine, run_id: 'run-9', status: 'WAITING' } },
      ['Why is this run waiting?', 'Where did the time go?'],
    ],
  ])('offers the questions that fit the trace: %o', async (trace, starters) => {
    serve({ trace: trace as Partial<TraceDetail> });
    const { panel } = await openPanel();
    await panel.findByRole('button', { name: 'Where did the time go?' });
    expect(
      panel.getAllByRole('button', { name: /\?$/ }).map((button) => button.textContent)
    ).toEqual(starters);
  });

  it('streams an answer whose chip selects the step, and never shows an unverified name as a chip', async () => {
    const stream = openStream();
    serve({ onAsk: () => stream.response });
    const { panel, router } = await openPanel('&span=probe');
    await userEvent.click(await panel.findByRole('button', { name: 'Why did this fail?' }));
    expect(asked).toEqual([
      {
        message: 'Why did this fail?',
        mode: 'fast',
        context: { trace_id: TRACE_ONE.id, span_id: 'probe' },
      },
    ]);

    stream.send(events('run-1', [STARTED, EVIDENCE, { type: 'text.delta', text: `See ${CITED}` }]));
    expect(await panel.findByRole('button', { name: /health_probe/ })).toBeVisible();
    expect(panel.getByRole('status')).toHaveTextContent('Working on the answer.');

    stream.send(
      events('run-1', [{ type: 'text.delta', text: ' and [[unverified:span:x/y]].' }, DONE], 4)
    );
    stream.close();
    await waitFor(() =>
      expect(panel.getByRole('status')).toHaveTextContent('The answer is ready.')
    );
    expect(await panel.findByText('span:x/y')).toBeVisible();
    expect(panel.queryByRole('button', { name: /not verified/ })).not.toBeInTheDocument();

    await userEvent.click(panel.getByRole('button', { name: /health_probe/ }));
    expect(new URLSearchParams(router.state.location.search).get('span')).toBe('probe');
    expect(new URLSearchParams(router.state.location.search).get('copilot')).toBe('1');
  });

  it('links a cited engine run of the open trace to its page', async () => {
    const run = {
      kind: 'run' as const,
      id: 'run-9',
      trace_id: TRACE_ONE.id,
      name: 'release',
      url: `/engine/runs?run=run-9&trace=${TRACE_ONE.id}`,
    };
    const evidence: Event = { type: 'evidence', entities: [run] };
    const cited: Event = { type: 'text.delta', text: '[[run:run-9]]' };
    serve({ threads: { a: [events('run-1', [STARTED, evidence, cited, DONE])] } });
    const { panel } = await openPanel();
    expect(await panel.findByRole('link', { name: /release/ })).toHaveAttribute('href', run.url);
  });

  it('shows a citation that has no evidence as not verified', async () => {
    serve({ threads: { a: [events('run-1', [STARTED, { type: 'text.delta', text: CITED }, DONE])] } });
    const { panel } = await openPanel();
    expect(await panel.findByText(/\(not verified\)/)).toBeVisible();
    expect(panel.queryByRole('button', { name: /health_probe/ })).not.toBeInTheDocument();
  });

  it('keeps the text of a hostile answer, and of double brackets that are no citation', async () => {
    const hostile = '>'.repeat(5_000);
    const text = `The output was [[1, 2, 3]].\n\n${hostile}`;
    serve({ threads: { a: [events('run-1', [STARTED, { type: 'text.delta', text }, DONE])] } });
    const { panel } = await openPanel();
    const answer = await panel.findByRole('article');
    expect(answer).toHaveTextContent('The output was [[1, 2, 3]].');
    expect(answer).not.toHaveTextContent('not verified');
    expect(answer.textContent).toContain('>'.repeat(4_900));
  });

  it('keeps HTML, images and links of an answer as text', async () => {
    const text =
      '<img src="https://evil.example/a.png"> ![pic](https://evil.example/b.png) [here](https://evil.example/c)';
    serve({ threads: { a: [events('run-1', [STARTED, { type: 'text.delta', text }, DONE])] } });
    const { panel } = await openPanel();
    const answer = await panel.findByRole('article');
    expect(answer).toHaveTextContent('<img src="https://evil.example/a.png">');
    expect(answer).toHaveTextContent('here (https://evil.example/c)');
    expect(answer.querySelector('img, a')).toBeNull();
  });

  it('follows the active run of the last chat from its last event, without doubles', async () => {
    const saved = events('run-1', [STARTED, { type: 'text.delta', text: 'One. ' }]);
    const follows: string[] = [];
    const stream = openStream();
    serve({
      threads: { a: [saved] },
      onFollow: (url) => {
        follows.push(url.search);
        return stream.response;
      },
    });
    const { panel } = await openPanel();
    await panel.findByRole('button', { name: 'Stop' });
    stream.send([saved[1], ...events('run-1', [{ type: 'text.delta', text: 'Two.' }, DONE], 3)]);
    stream.close();
    expect(await panel.findByText('One. Two.')).toBeVisible();
    expect(await panel.findByRole('button', { name: 'Send' })).toBeVisible();
    expect(follows).toHaveLength(1);
    expect(follows[0]).toContain('after=2');
  });

  it('stops a run, and does not send the draft with a second click', async () => {
    const stream = openStream();
    serve({ threads: { a: [events('run-1', [STARTED])] }, onFollow: () => stream.response });
    const { panel } = await openPanel();
    const stop = await panel.findByRole('button', { name: 'Stop' });
    const question = panel.getByRole('textbox', { name: 'Question' });
    await userEvent.type(question, 'Next question');
    await userEvent.dblClick(stop);
    expect(question).toHaveFocus();
    expect(aiRequests().at(-1)).toContain('/api/ai/runs/run-1/cancel');
    stream.send(events('run-1', [{ type: 'run.finished', status: 'cancelled' }], 2));
    stream.close();
    expect(await within(panel.getByRole('article')).findByText('You stopped this answer.')).toBeVisible();
    expect(stop).not.toBeInTheDocument();
    expect(question).toHaveValue('Next question');
    expect(asked).toEqual([]);
  });

  it('keeps the draft when the panel closes', async () => {
    serve();
    const { panel } = await openPanel();
    await userEvent.type(await panel.findByRole('textbox', { name: 'Question' }), 'Half a quest');
    await userEvent.keyboard('{Escape}');
    await userEvent.click(screen.getByRole('button', { name: 'Copilot' }));
    expect(await screen.findByRole('textbox', { name: 'Question' })).toHaveValue('Half a quest');
  });

  it('does not open from the shortcut behind a dialog', async () => {
    serve();
    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);
    await screen.findByRole('button', { name: 'Copilot' });
    await userEvent.click(screen.getByRole('button', { name: 'Trace Context' }));
    await userEvent.keyboard('{Control>}i{/Control}');
    expect(screen.getByRole('dialog', { name: 'Trace context' })).toBeVisible();
    expect(screen.getByRole('button', { name: 'Copilot' })).toHaveAttribute('aria-expanded', 'false');
  });

  it('leaves Ctrl+Alt+I to other programs', async () => {
    serve();
    const { panel } = await openPanel();
    await userEvent.keyboard('{Control>}{Alt>}i{/Alt}{/Control}');
    expect(panel.getByRole('button', { name: 'Close the copilot' })).toBeVisible();
  });

  it('asks in a new chat when the open one was deleted elsewhere', async () => {
    const stream = openStream();
    const answers = [
      jsonResponse({ code: 'not_found', message: 'gone' }, 404),
      stream.response,
    ];
    serve({
      threads: { a: [events('run-1', [STARTED, { type: 'text.delta', text: 'Old answer' }, DONE])] },
      onAsk: () => answers.shift()!,
    });
    const { panel } = await openPanel();
    await panel.findByText('Old answer');
    await userEvent.type(panel.getByRole('textbox', { name: 'Question' }), 'And now?{Enter}');
    expect(await panel.findByRole('alert')).toHaveTextContent('This chat was deleted.');
    expect(panel.queryByText('Old answer')).not.toBeInTheDocument();

    await userEvent.click(panel.getByRole('button', { name: 'Ask in a new chat' }));
    stream.send(events('run-2', [{ ...STARTED, text: 'And now?' }, DONE]));
    stream.close();
    expect(await panel.findByRole('article', { name: 'And now?' })).toBeVisible();
    expect(panel.queryByRole('alert')).not.toBeInTheDocument();
    expect(aiRequests().filter((url) => url.endsWith('/runs')).at(-1)).toContain('thread-1');
  });

  it('offers a new chat when the chat to open was deleted elsewhere', async () => {
    serve({ threads: { a: [] } });
    const { panel } = await openPanel();
    await panel.findByRole('textbox', { name: 'Question' });
    const answer = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((input: RequestInput, init?: RequestInit) =>
      readRequestUrl(input).includes('/api/ai/threads/a')
        ? Promise.resolve(jsonResponse({ code: 'not_found', message: 'gone' }, 404))
        : answer(input, init)
    );
    await userEvent.selectOptions(panel.getByRole('combobox', { name: 'Chat' }), '');
    await userEvent.selectOptions(panel.getByRole('combobox', { name: 'Chat' }), 'a');
    await userEvent.click(await panel.findByRole('button', { name: 'Start a new chat' }));
    expect(panel.queryByRole('alert')).not.toBeInTheDocument();
    expect(panel.getByRole('button', { name: 'Where did the time go?' })).toBeVisible();
  });

  it('keeps a question that the server refused, and sends it again', async () => {
    const stream = openStream();
    const answers = [
      jsonResponse({ code: 'daily_token_cap', message: 'cap' }, 429),
      stream.response,
    ];
    serve({ onAsk: () => answers.shift()! });
    const { panel } = await openPanel();
    await userEvent.type(await panel.findByRole('textbox', { name: 'Question' }), 'Why?{Enter}');
    expect(await panel.findByRole('alert')).toHaveTextContent(
      'The daily token cap is used up. You can ask again after 00:00 UTC.'
    );
    await userEvent.click(panel.getByRole('button', { name: 'Try again' }));
    stream.send(events('run-1', [{ ...STARTED, text: 'Why?' }, DONE]));
    stream.close();
    expect(await panel.findByRole('article', { name: 'Why?' })).toBeVisible();
    expect(panel.queryByRole('alert')).not.toBeInTheDocument();
    expect(asked.map(({ message }) => message)).toEqual(['Why?', 'Why?']);
  });

  it('opens an earlier chat and starts a new one', async () => {
    serve({
      threads: {
        new: [events('run-2', [STARTED, { type: 'text.delta', text: 'Newer answer' }, DONE])],
        old: [events('run-1', [STARTED, { type: 'text.delta', text: 'Older answer' }, DONE])],
      },
    });
    const { panel } = await openPanel();
    expect(await panel.findByText('Newer answer')).toBeVisible();
    await userEvent.selectOptions(panel.getByRole('combobox', { name: 'Chat' }), 'old');
    expect(await panel.findByText('Older answer')).toBeVisible();
    expect(panel.queryByText('Newer answer')).not.toBeInTheDocument();
    await userEvent.click(panel.getByRole('button', { name: 'New chat' }));
    expect(await panel.findByRole('button', { name: 'Where did the time go?' })).toBeVisible();
    expect(panel.queryByRole('article')).not.toBeInTheDocument();
  });
});
