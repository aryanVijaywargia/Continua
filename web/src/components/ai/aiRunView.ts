import {
  ApiError,
  type AIEntity,
  type AIRunEvent,
  type AIRunFilters,
  type AIRunMode,
} from '../../api/client';

/** What the console calls each kind of record. */
export const KIND_LABELS: Record<AIEntity['kind'], string> = {
  trace: 'Trace',
  span: 'Step',
  session: 'Session',
  run: 'Run',
};

/** A tool call of a run. It has no result fields until it ends. */
export interface AIToolCall {
  seq: number;
  tool: string;
  done: boolean;
  failed: boolean;
  summary: string;
  args: AIRunEvent['args'];
  /** The records that the result names. */
  entities: AIEntity[];
  /** The seq that the result has in the run. */
  resultSeq?: number;
  durationMs?: number;
}

/** The parts of an answer in the order in which the run made them. */
export type AIRunPart =
  | { kind: 'text'; seq: number; text: string }
  | { kind: 'tools'; seq: number; calls: AIToolCall[] };

/** What the events of a run say, ready to show. */
export interface AIRunView {
  question: string;
  /** What the searches and counts of the run were limited to. */
  filters: AIRunFilters;
  mode: AIRunMode;
  model: string;
  plan: string;
  parts: AIRunPart[];
  /** The entities that the answer cites, by {@link entityKey}. The server checked each one. */
  evidence: ReadonlyMap<string, AIEntity>;
  running: boolean;
  /** Input and output tokens so far. */
  tokens: number;
  /** How the run ended, when it is not a complete answer. */
  end: { tone: 'err' | 'warn'; text: string; planLimit?: boolean } | null;
}

/** The text of a citation without its brackets: span:<trace id>/<span_id>, trace:<id>. */
export function entityKey(entity: AIEntity): string {
  return entity.kind === 'span'
    ? `span:${entity.trace_id}/${entity.id}`
    : `${entity.kind}:${entity.id}`;
}

/** Builds the view of a run from its events. It skips the types that it does not know. */
export function describeRun(events: AIRunEvent[]): AIRunView {
  const evidence = new Map<string, AIEntity>();
  const calls = new Map<number, AIToolCall>();
  const view: AIRunView = {
    question: '',
    filters: {},
    mode: 'fast',
    model: '',
    plan: '',
    parts: [],
    evidence,
    running: true,
    tokens: 0,
    end: null,
  };
  let limits: AIRunEvent['limits'];
  let error = '';

  for (const event of events) {
    const last = view.parts.at(-1);
    switch (event.type) {
      case 'run.started':
        view.question = event.text ?? '';
        view.filters = event.filters ?? {};
        view.mode = event.mode ?? 'fast';
        view.model = event.model ?? '';
        limits = event.limits;
        break;
      case 'plan':
        view.plan += event.text ?? '';
        break;
      case 'tool.started': {
        const call: AIToolCall = {
          seq: event.seq,
          tool: event.tool ?? '',
          done: false,
          failed: false,
          summary: '',
          args: event.args,
          entities: [],
        };
        calls.set(event.seq, call);
        if (last?.kind === 'tools') {
          last.calls.push(call);
        } else {
          view.parts.push({ kind: 'tools', seq: event.seq, calls: [call] });
        }
        break;
      }
      case 'tool.finished': {
        const call = calls.get(event.tool_seq ?? 0);
        if (call) {
          call.done = true;
          call.failed = event.failed ?? false;
          call.summary = event.text ?? '';
          call.entities = event.entities ?? [];
          call.resultSeq = event.seq;
          call.durationMs = event.duration_ms;
        }
        break;
      }
      case 'evidence':
        event.entities?.forEach((entity) => evidence.set(entityKey(entity), entity));
        break;
      case 'text.delta':
        if (last?.kind === 'text') {
          last.text += event.text ?? '';
        } else {
          view.parts.push({ kind: 'text', seq: event.seq, text: event.text ?? '' });
        }
        break;
      case 'error':
        error = event.text ?? '';
        break;
      case 'run.finished':
        view.running = false;
        view.end = describeEnd(event, limits, error);
        break;
    }
    if (event.usage) {
      view.tokens = event.usage.input_tokens + event.usage.output_tokens;
    }
  }
  return view;
}

function describeEnd(
  finish: AIRunEvent,
  limits: AIRunEvent['limits'],
  error: string
): AIRunView['end'] {
  switch (finish.status) {
    case 'failed':
      return { tone: 'err', text: `The answer failed: ${error || 'the server gave no reason'}` };
    case 'cancelled':
      return { tone: 'warn', text: 'You stopped this answer.' };
    case 'interrupted':
      return { tone: 'warn', text: 'The Continua server stopped before this answer was complete.' };
    case 'budget':
      return {
        tone: 'warn',
        text: describeLimit(finish.reason, limits),
        planLimit: finish.reason === 'plan_limit',
      };
    default:
      return null;
  }
}

function describeLimit(reason: AIRunEvent['reason'], limits: AIRunEvent['limits']): string {
  const reached = (limit: string) =>
    `This answer reached its limit of ${limit}, so it can be incomplete.`;
  const count = (value: number | undefined) => value?.toLocaleString('en-US') ?? '';
  switch (reason) {
    case 'turns':
      return reached(`${count(limits?.turns)} model turns`);
    case 'tool_calls':
      return reached(`${count(limits?.tool_calls)} tool calls`);
    case 'input_tokens':
      return reached(`${count(limits?.input_tokens)} input tokens`);
    case 'time':
      return reached(`${count(limits?.seconds)} seconds`);
    case 'output_tokens':
      return 'The answer is longer than the model can write in one turn, so its end is missing.';
    case 'context_window':
      return 'This chat is too large for the context window of the model, so the answer can be incomplete. Start a new chat to make room.';
    case 'plan_limit':
      return "Usage limit reached, so this answer stopped. Review your plan or this app's limit in ChatGPT settings.";
    case 'daily_tokens':
      return 'The daily token cap is used up, so this answer stopped. You can ask again after 00:00 UTC.';
    default:
      return 'This answer reached a limit, so it can be incomplete.';
  }
}

/** Why a request about a chat failed, in plain words. */
export function describeAIError(error: unknown): string {
  // fetch fails with a TypeError when it gets no answer.
  if (error instanceof TypeError) {
    return 'The Continua server did not answer. Check that it runs, then try again.';
  }
  switch (error instanceof ApiError ? error.code : '') {
    case 'daily_token_cap':
      return 'The daily token cap is used up. You can ask again after 00:00 UTC.';
    case 'too_many_runs':
      return 'Two other answers are in progress on this server. Wait for one to end, or stop it.';
    case 'run_active':
      return 'This chat already has an answer in progress. Ask again when it ends.';
    default:
      return error instanceof Error ? error.message : 'Unknown error';
  }
}
