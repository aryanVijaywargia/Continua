import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useMemo, useReducer, useRef } from 'react';
import { followAIRun, startAIRun } from '../../api/aiStream';
import {
  ApiError,
  cancelAIRun,
  createAIThread,
  deleteAIThread,
  fetchAIThread,
  fetchAIThreads,
  type AIRunEvent,
  type AIRunRequest,
  type AIScope,
  type AIThread,
} from '../../api/client';
import { describeAIError } from './aiRunView';
import { AI_SETTINGS_KEY } from './aiSetup';

export interface AIChatRun {
  id: string;
  events: AIRunEvent[];
}

interface ChatState {
  /** Null in a new chat, until its first question. */
  threadId: string | null;
  runs: AIChatRun[];
  /** The question that has no run yet: it is on its way, or it failed. */
  pending: AIRunRequest | null;
  /** A chat loads, or a run is active. */
  busy: boolean;
  reconnecting: boolean;
  error: string | null;
  /** The chat was deleted elsewhere. The next question starts a new one. */
  deleted: boolean;
}

type ChatAction =
  | { type: 'reset' }
  | { type: 'loading' }
  | { type: 'loaded'; runs: AIChatRun[] }
  | { type: 'asked'; request: AIRunRequest }
  | { type: 'opened'; threadId: string }
  | { type: 'event'; event: AIRunEvent }
  | { type: 'reconnecting' }
  | { type: 'failed'; error: unknown; deleted?: boolean }
  | { type: 'idle' };

const NEW_CHAT: ChatState = {
  threadId: null,
  runs: [],
  pending: null,
  busy: false,
  reconnecting: false,
  error: null,
  deleted: false,
};

const EMPTY_THREADS: AIThread[] = [];

export function chatReducer(state: ChatState, action: ChatAction): ChatState {
  switch (action.type) {
    case 'reset':
      return NEW_CHAT;
    case 'loading':
      return { ...state, busy: true, error: null };
    case 'loaded':
      return { ...state, runs: action.runs };
    case 'asked':
      return { ...state, pending: action.request, busy: true, error: null, deleted: false };
    case 'opened':
      return { ...state, threadId: action.threadId };
    case 'event':
      return {
        ...state,
        runs: addEvent(state.runs, action.event),
        pending: action.event.type === 'run.started' ? null : state.pending,
        reconnecting: false,
      };
    case 'reconnecting':
      return { ...state, reconnecting: true };
    case 'failed':
      return action.deleted
        ? {
            ...NEW_CHAT,
            pending: state.pending,
            error: 'This chat was deleted.',
            deleted: true,
          }
        : { ...state, error: describeAIError(action.error) };
    case 'idle':
      return { ...state, busy: false, reconnecting: false };
  }
}

/** Adds an event to its run. An event that the run has already changes nothing. */
function addEvent(runs: AIChatRun[], event: AIRunEvent): AIChatRun[] {
  const run = runs.find(({ id }) => id === event.run_id);
  if (!run) {
    return [...runs, { id: event.run_id, events: [event] }];
  }
  if (event.seq <= run.events[run.events.length - 1].seq) {
    return runs;
  }
  return runs.map((other) =>
    other === run ? { ...run, events: [...run.events, event] } : other
  );
}

function isNotFound(error: unknown): boolean {
  return error instanceof ApiError && error.status === 404;
}

export type AIChat = ReturnType<typeof useChat>['chat'];

type Send = (action: ChatAction) => void;

/**
 * The conversations about one trace, session or engine run. It opens the last
 * used one and follows its active run. A run goes on in the server when this
 * unmounts.
 */
export function useAIChat(scope: AIScope, projectId: string | undefined): AIChat {
  const { chat, openLatest, release } = useChat(scope, projectId);

  useEffect(() => {
    void openLatest();
    return release;
  }, [openLatest, release]);

  return { ...chat, reload: () => (chat.threadId ? chat.reload() : openLatest()) };
}

/**
 * The conversations about a project, where the URL names the open one. A change
 * of threadId opens that thread, and null is a new chat. `go` changes the URL:
 * it replaces the address when a new chat gets its thread.
 */
export function useProjectAIChat(
  projectId: string | undefined,
  threadId: string | null,
  go: (threadId: string | null, options?: { replace: boolean }) => void
): AIChat {
  const shown = useRef<string | null>();
  const { chat, openThread, release, reset } = useChat({ kind: 'project' }, projectId, (created) => {
    shown.current = created;
    go(created, { replace: true });
  });

  useEffect(() => {
    if (threadId === shown.current) {
      return;
    }
    shown.current = threadId;
    if (threadId) {
      void openThread(threadId);
    } else {
      reset();
    }
  }, [openThread, reset, threadId]);

  useEffect(
    () => () => {
      release();
      shown.current = undefined;
    },
    [release]
  );

  return {
    ...chat,
    openThread: async (id) => go(id),
    newChat: () => {
      shown.current = null;
      reset();
      go(null);
    },
  };
}

function useChat(
  { kind, id }: AIScope,
  projectId: string | undefined,
  onCreated?: (threadId: string) => void
) {
  const queryClient = useQueryClient();
  const threadsKey = useMemo(() => ['ai-threads', projectId, kind, id], [id, kind, projectId]);
  const fetchThreads = useCallback(() => fetchAIThreads({ kind, id }), [id, kind]);
  const threadsQuery = useQuery({ queryKey: threadsKey, queryFn: fetchThreads });
  const [state, dispatch] = useReducer(chatReducer, NEW_CHAT);
  const work = useRef<AbortController | null>(null);
  const shownThread = useRef(state.threadId);
  shownThread.current = state.threadId;

  // One task runs at a time. A new task ends the last one, which then changes nothing more.
  const start = useCallback(
    async (task: (send: Send, signal: AbortSignal) => Promise<void>) => {
      work.current?.abort();
      const { signal } = (work.current = new AbortController());
      // React can reduce an action of this task before the ones that came first, so the
      // task, not the state of the reducer, knows whether a chat was open.
      let open = shownThread.current !== null;
      const send: Send = (action) => {
        if (!signal.aborted) {
          open = action.type === 'opened' || (open && action.type !== 'reset');
          dispatch(action);
        }
      };
      try {
        await task(send, signal);
      } catch (error) {
        send({ type: 'failed', error, deleted: isNotFound(error) && open });
        if (isNotFound(error)) {
          void queryClient.invalidateQueries({ queryKey: threadsKey });
        }
      }
      send({ type: 'idle' });
    },
    [queryClient, threadsKey]
  );

  const openLatest = useCallback(
    () =>
      start(async (send, signal) => {
        send({ type: 'loading' });
        const [latest] = await queryClient.fetchQuery({
          queryKey: threadsKey,
          queryFn: fetchThreads,
        });
        if (latest) {
          await load(latest.id, send, signal);
        }
      }),
    [fetchThreads, queryClient, start, threadsKey]
  );

  const openThread = useCallback(
    (threadId: string) =>
      start(async (send, signal) => {
        send({ type: 'reset' });
        send({ type: 'loading' });
        await load(threadId, send, signal);
      }),
    [start]
  );

  /** Leaves the open chat as it is. Its active run goes on in the server. */
  const release = useCallback(() => work.current?.abort(), []);

  const reset = useCallback(() => {
    release();
    dispatch({ type: 'reset' });
  }, [release]);

  const ask = (request: AIRunRequest) =>
    start(async (send, signal) => {
      send({ type: 'asked', request });
      const threadId = state.threadId ?? (await createAIThread({ kind, id })).id;
      const openCreated = () => {
        if (!state.threadId && !signal.aborted) {
          send({ type: 'opened', threadId });
          onCreated?.(threadId);
        }
      };
      let events: AsyncGenerator<AIRunEvent>;
      try {
        events = await startAIRun(threadId, request, signal);
        openCreated();
      } catch (error) {
        if (!state.threadId && error instanceof ApiError) {
          // The server refused the question, so the new chat would stay empty.
          await deleteAIThread(threadId);
          throw error;
        }
        // Without an answer of the server, the run can exist.
        openCreated();
        if (error instanceof ApiError && error.status === 409) {
          // The model setup changed, or another window asked in this chat.
          void queryClient.invalidateQueries({ queryKey: AI_SETTINGS_KEY });
          if (error.code === 'run_active') {
            send({ type: 'failed', error });
            return load(threadId, send, signal);
          }
        }
        throw error;
      }
      let last: AIRunEvent | null = null;
      for await (const event of events) {
        send({ type: 'event', event });
        if (!last) {
          // The first question gives the chat its title and moves it to the top.
          void queryClient.invalidateQueries({ queryKey: threadsKey });
        }
        last = event;
      }
      if (!last) {
        send({ type: 'reset' });
        return load(threadId, send, signal);
      }
      if (last.type !== 'run.finished') {
        await follow(last.run_id, last.seq, send, signal);
      }
    });

  /** Stops the run. Its stream then brings the end. */
  const stop = async (runId: string) => {
    try {
      await cancelAIRun(runId);
    } catch (error) {
      dispatch({ type: 'failed', error, deleted: isNotFound(error) && state.threadId !== null });
    }
  };

  return {
    openLatest,
    openThread,
    release,
    reset,
    chat: {
      ...state,
      threads: threadsQuery.data ?? EMPTY_THREADS,
      threadsQuery,
      ask,
      stop,
      openThread,
      /** Loads the chat again, after an error. */
      reload: async () => {
        if (state.threadId) {
          await openThread(state.threadId);
        }
      },
      newChat: reset,
    },
  };
}

async function load(threadId: string, send: Send, signal: AbortSignal): Promise<void> {
  send({ type: 'opened', threadId });
  const { runs } = await fetchAIThread(threadId, signal);
  send({
    type: 'loaded',
    runs: runs.map(({ run, events }) => ({ id: run.id, events })),
  });
  const last = runs.at(-1);
  const lastEvent = last?.events.at(-1);
  if (last && lastEvent?.type !== 'run.finished') {
    await follow(last.run.id, lastEvent?.seq ?? 0, send, signal);
  }
}

async function follow(
  runId: string,
  after: number,
  send: Send,
  signal: AbortSignal
): Promise<void> {
  const onReconnect = () => send({ type: 'reconnecting' });
  for await (const event of followAIRun(runId, after, signal, onReconnect)) {
    send({ type: 'event', event });
  }
}
