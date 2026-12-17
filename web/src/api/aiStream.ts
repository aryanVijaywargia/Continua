import { ApiError, requestAPI, type AIRunEvent, type AIRunRequest } from './client';

/** The waits before each new try to follow a run, in milliseconds. */
const RECONNECT_DELAYS_MS = [500, 1_000, 2_000, 4_000, 8_000];

/**
 * Starts a run on a question. It resolves once the server has accepted the
 * question, with the events of the run. They can end before `run.finished`,
 * when the connection is lost: then go on with {@link followAIRun}.
 */
export async function startAIRun(
  threadId: string,
  request: AIRunRequest,
  signal: AbortSignal
): Promise<AsyncGenerator<AIRunEvent>> {
  const response = await requestAPI(`/api/ai/threads/${threadId}/runs`, {
    method: 'POST',
    body: JSON.stringify(request),
    signal,
  });
  return readUntilLost(response, signal);
}

/**
 * Yields the events of a run after the seq `after` until `run.finished`. When
 * the connection is lost it calls onReconnect and asks again from the last
 * event. It throws when several tries in a row bring no event.
 */
export async function* followAIRun(
  runId: string,
  after: number,
  signal: AbortSignal,
  onReconnect: () => void
): AsyncGenerator<AIRunEvent> {
  let seq = after;
  let failures = 0;
  for (;;) {
    const response = await openEvents(runId, seq, signal);
    if (response) {
      for await (const event of readUntilLost(response, signal)) {
        seq = event.seq;
        failures = 0;
        yield event;
        if (event.type === 'run.finished') {
          return;
        }
      }
    }
    if (failures === RECONNECT_DELAYS_MS.length) {
      throw new Error('The connection to the answer is lost.');
    }
    onReconnect();
    await wait(RECONNECT_DELAYS_MS[failures], signal);
    failures += 1;
  }
}

/** The event stream of the run, or null when the server does not answer now. */
async function openEvents(
  runId: string,
  after: number,
  signal: AbortSignal
): Promise<Response | null> {
  try {
    return await requestAPI(`/api/ai/runs/${runId}/events?after=${after}`, { signal });
  } catch (error) {
    if (signal.aborted || (error instanceof ApiError && error.status < 500)) {
      throw error;
    }
    return null;
  }
}

async function* readUntilLost(
  response: Response,
  signal: AbortSignal
): AsyncGenerator<AIRunEvent> {
  try {
    for await (const data of readServerSentEvents(response.body!)) {
      yield JSON.parse(data) as AIRunEvent;
    }
  } catch (error) {
    if (signal.aborted) {
      throw error;
    }
  }
}

/**
 * Yields the data of each server-sent event of a stream. It skips comments,
 * such as the server's pings, and an event that the end of the stream cuts.
 */
export async function* readServerSentEvents(
  body: ReadableStream<Uint8Array>
): AsyncGenerator<string> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let rest = '';
  let data: string[] = [];
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) {
        return;
      }
      const lines = (rest + decoder.decode(value, { stream: true })).split('\n');
      rest = lines.pop()!;
      for (const line of lines) {
        if (line.startsWith('data:')) {
          data.push(line.slice('data:'.length).trimStart());
        } else if (line === '' && data.length > 0) {
          yield data.join('\n');
          data = [];
        }
      }
    }
  } finally {
    void reader.cancel().catch(() => undefined);
  }
}

function wait(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    const timer = window.setTimeout(resolve, ms);
    signal.addEventListener(
      'abort',
      () => {
        window.clearTimeout(timer);
        reject(signal.reason);
      },
      { once: true }
    );
  });
}
