import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { followAIRun, readServerSentEvents, startAIRun } from './aiStream';
import type { AIRunEvent } from './client';

const RUN_ID = 'run-1';

function frame(seq: number, type: string, text = ''): string {
  return `event: ${type}\ndata: ${JSON.stringify({ seq, type, run_id: RUN_ID, text })}\n\n`;
}

/** A body that arrives in these pieces and then ends, or breaks. */
function body(pieces: Array<string | Uint8Array>, { breaks = false } = {}) {
  const encoder = new TextEncoder();
  const left = [...pieces];
  return new ReadableStream<Uint8Array>({
    pull(controller) {
      const piece = left.shift();
      if (piece !== undefined) {
        controller.enqueue(typeof piece === 'string' ? encoder.encode(piece) : piece);
      } else if (breaks) {
        controller.error(new TypeError('network error'));
      } else {
        controller.close();
      }
    },
  });
}

async function collect<T>(items: AsyncIterable<T>): Promise<T[]> {
  const all: T[] = [];
  for await (const item of items) {
    all.push(item);
  }
  return all;
}

describe('readServerSentEvents', () => {
  it('joins events that arrive in pieces, inside a line and inside a character', async () => {
    const bytes = new TextEncoder().encode('event: text.delta\ndata: {"text":"naïve"}\n\ndata: 2\n\n');
    const everyByte = Array.from(bytes, (byte) => Uint8Array.of(byte));
    expect(await collect(readServerSentEvents(body(everyByte)))).toEqual(['{"text":"naïve"}', '2']);
  });

  it('reads several events of one piece, and skips pings and a cut last event', async () => {
    const stream = body(['data: 1\n\n: ping\n\ndata: 2\n\ndata: 3\n']);
    expect(await collect(readServerSentEvents(stream))).toEqual(['1', '2']);
  });
});

describe('AI run streams', () => {
  let fetchMock: ReturnType<typeof vi.fn>;
  let abort: AbortController;

  beforeEach(() => {
    vi.useFakeTimers();
    fetchMock = vi.fn();
    vi.stubGlobal('fetch', fetchMock);
    abort = new AbortController();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  function answerWith(...responses: Array<() => Response>) {
    for (const response of responses) {
      fetchMock.mockImplementationOnce(async () => response());
    }
  }

  async function follow(onReconnect = vi.fn()) {
    const events = collect(followAIRun(RUN_ID, 1, abort.signal, onReconnect));
    events.catch(() => undefined);
    await vi.runAllTimersAsync();
    return events;
  }

  const seqs = (events: AIRunEvent[]) => events.map(({ seq }) => seq);

  it('ends the events of a new run quietly when the connection breaks', async () => {
    answerWith(() => new Response(body([frame(1, 'run.started')], { breaks: true })));
    const events = await startAIRun('thread-1', { message: 'Why?', mode: 'fast' }, abort.signal);
    expect(seqs(await collect(events))).toEqual([1]);
  });

  it('asks again from the last event when a connection breaks', async () => {
    const onReconnect = vi.fn();
    answerWith(
      () => new Response(body([frame(2, 'text.delta')], { breaks: true })),
      () => new Response('{}', { status: 503 }),
      () => new Response(body([frame(3, 'text.delta'), frame(4, 'run.finished')]))
    );
    expect(seqs(await follow(onReconnect))).toEqual([2, 3, 4]);
    expect(onReconnect).toHaveBeenCalledTimes(2);
    expect(fetchMock.mock.calls.map(([url]) => new URL(url, 'http://localhost').search)).toEqual([
      '?after=1',
      '?after=2',
      '?after=2',
    ]);
  });

  it('gives up after several tries without an event', async () => {
    fetchMock.mockRejectedValue(new TypeError('Failed to fetch'));
    await expect(follow()).rejects.toThrow('The connection to the answer is lost.');
    expect(fetchMock).toHaveBeenCalledTimes(6);
  });

  it('does not ask again for a run that the server refuses', async () => {
    answerWith(() => new Response('{"code":"not_found"}', { status: 404 }));
    await expect(follow()).rejects.toThrow('Resource not found');
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
