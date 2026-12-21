import { describe, expect, it } from 'vitest';
import type { AIRunEvent } from '../../api/client';
import { describeRun } from './aiRunView';

const LIMITS = {
  turns: 8,
  tool_calls: 16,
  input_tokens: 150_000,
  output_tokens: 2_000,
  seconds: 120,
};

function run(...events: Array<Partial<AIRunEvent> | { type: string }>): AIRunEvent[] {
  const started = { type: 'run.started', text: 'Why?', mode: 'fast', model: 'm', limits: LIMITS };
  return [started, ...events].map(
    (event, index) => ({ seq: index + 1, run_id: 'run-1', ...event }) as AIRunEvent
  );
}

describe('describeRun', () => {
  it('keeps text and tool calls in their order and skips an unknown event', () => {
    const view = describeRun(
      run(
        { type: 'text.delta', text: 'I will ' },
        { type: 'from.the.future' },
        { type: 'text.delta', text: 'look.' },
        { type: 'tool.started', tool: 'list_spans' },
        { type: 'tool.started', tool: 'get_span' },
        { type: 'tool.finished', tool_seq: 5, text: '2 spans', duration_ms: 3 },
        { type: 'tool.finished', tool_seq: 6, text: 'not found', failed: true },
        { type: 'text.delta', text: 'Done.' }
      )
    );
    expect(view.running).toBe(true);
    expect(view.parts).toMatchObject([
      { kind: 'text', text: 'I will look.' },
      {
        kind: 'tools',
        calls: [
          { tool: 'list_spans', done: true, failed: false, summary: '2 spans', durationMs: 3 },
          { tool: 'get_span', done: true, failed: true, summary: 'not found' },
        ],
      },
      { kind: 'text', text: 'Done.' },
    ]);
  });

  it.each([
    [{ status: 'done' }, undefined],
    [{ status: 'cancelled' }, 'You stopped this answer.'],
    [{ status: 'interrupted' }, 'The Continua server stopped before this answer was complete.'],
    [{ status: 'failed' }, 'The answer failed: no route to host'],
    [{ status: 'budget', reason: 'turns' }, /limit of 8 model turns/],
    [{ status: 'budget', reason: 'tool_calls' }, /limit of 16 tool calls/],
    [{ status: 'budget', reason: 'input_tokens' }, /limit of 150,000 input tokens/],
    [{ status: 'budget', reason: 'time' }, /limit of 120 seconds/],
    [{ status: 'budget', reason: 'output_tokens' }, /its end is missing/],
    [{ status: 'budget', reason: 'context_window' }, /Start a new chat/],
    [{ status: 'budget', reason: 'plan_limit' }, /^Usage limit reached.*Review your plan or this app's limit in ChatGPT settings\./],
    [{ status: 'budget', reason: 'daily_tokens' }, /daily token cap .* after 00:00 UTC/],
  ] as const)('says how a run ended: %o', (finish, text) => {
    const view = describeRun(
      run({ type: 'error', text: 'no route to host' }, { type: 'run.finished', ...finish })
    );
    expect(view.running).toBe(false);
    if (text === undefined) {
      expect(view.end).toBeNull();
    } else {
      expect(view.end?.text).toMatch(text);
    }
  });
});
