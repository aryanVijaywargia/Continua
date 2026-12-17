import { describe, expect, it } from 'vitest';
import type { AIEntity, AIRunEvent } from '../../api/client';
import { describeRun } from '../../components/ai/aiRunView';
import { collectEvidence, evidenceCsv } from './evidence';

const trace = (id: string, more: Partial<AIEntity> = {}): AIEntity => ({
  kind: 'trace',
  id,
  url: `/traces/${id}`,
  ...more,
});

function view(...events: Array<Partial<AIRunEvent>>) {
  return describeRun(
    events.map((event, index) => ({ seq: index + 1, run_id: 'run-1', ...event }) as AIRunEvent)
  );
}

describe('collectEvidence', () => {
  const rows = collectEvidence(
    view(
      { type: 'tool.started', tool: 'search_traces' },
      { type: 'tool.started', tool: 'get_trace' },
      { type: 'tool.finished', tool_seq: 1, entities: [trace('a', { name: 'checkout' }), trace('b')] },
      { type: 'tool.finished', tool_seq: 2, entities: [trace('b', { name: 'refund', status: 'FAILED' })] },
      { type: 'evidence', entities: [trace('b')] },
      { type: 'evidence', entities: [{ kind: 'span', trace_id: 'a', id: 's1', url: '/traces/a?span=s1' }] }
    )
  );

  it('puts the cited records first, with the steps that read them and what each step knew', () => {
    expect(rows.map(({ entity, cited, steps }) => [entity.id, entity.name, entity.status, cited, steps]))
      .toEqual([
        ['b', 'refund', 'FAILED', true, [1, 2]],
        ['s1', undefined, undefined, true, []],
        ['a', 'checkout', undefined, false, [1]],
      ]);
  });

  it('exports each record on one row', () => {
    expect(evidenceCsv(rows).split('\r\n')).toEqual([
      '\uFEFF"Kind","Name","ID","Trace ID","Status","Cited","Read in step"',
      '"Trace","refund","b","","FAILED","Yes","1, 2"',
      '"Step","","s1","a","","Yes","Earlier answer"',
      '"Trace","checkout","a","","","No","1"',
      '',
    ]);
  });
});
