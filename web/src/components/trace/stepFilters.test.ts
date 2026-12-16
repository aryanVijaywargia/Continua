import { beforeEach, describe, expect, it } from 'vitest';
import { createSpan, resetTestEntityCounter } from '../../test/traceFixtures';
import { buildSpanIndex } from '../../utils/failureAnalysis';
import { buildSpanTree, flattenPreorder } from '../../utils/spanTree';
import {
  filterStepRows,
  hasStepFilters,
  listSpanKinds,
  NO_STEP_FILTERS,
  parseStepFilters,
  serializeStepFilters,
  type StepFilters,
} from './stepFilters';
import { getStepDuration } from './traceSteps';

beforeEach(() => {
  resetTestEntityCounter();
});

function setup() {
  const root = createSpan({ span_id: 'root', name: 'root', kind: 'AGENT', latency_ms: 4000 });
  const plan = createSpan({ span_id: 'plan', name: 'plan', kind: 'LLM', parent_span_id: 'root' });
  const tool = createSpan({ span_id: 'tool', name: 'tool', kind: 'TOOL', parent_span_id: 'root' });
  const failed = createSpan({
    span_id: 'failed',
    name: 'failed',
    kind: 'TOOL',
    parent_span_id: 'tool',
    status: 'FAILED',
  });
  const fast = createSpan({ span_id: 'fast', name: 'fast', kind: 'LLM', parent_span_id: 'root', latency_ms: 2 });
  const spans = [root, plan, tool, failed, fast];
  const durations = new Map(spans.map((span) => [span.span_id, getStepDuration(span, 0, false)]));
  const rows = flattenPreorder(buildSpanTree(spans));
  const run = (filters: Partial<StepFilters>, selected: string | null = null) =>
    filterStepRows(rows, buildSpanIndex(spans), { ...NO_STEP_FILTERS, ...filters }, durations, selected).map(
      (row) => row.span.span_id
    );
  return { run, spans };
}

describe('filterStepRows', () => {
  it('keeps failed steps and their ancestors for errors only', () => {
    expect(setup().run({ errorsOnly: true })).toEqual(['root', 'tool', 'failed']);
  });

  it('filters by span kind and keeps the path to each match', () => {
    expect(setup().run({ kinds: new Set(['LLM']) })).toEqual(['root', 'plan', 'fast']);
  });

  it('combines filters and always keeps the selected step', () => {
    expect(setup().run({ kinds: new Set(['LLM']), slowOnly: true }, 'failed')).toEqual([
      'root',
      'plan',
      'tool',
      'failed',
    ]);
  });
});

describe('step filter helpers', () => {
  it('lists kinds in first-seen order and reports active filters', () => {
    expect(listSpanKinds(setup().spans)).toEqual(['AGENT', 'LLM', 'TOOL']);
    expect(hasStepFilters(NO_STEP_FILTERS)).toBe(false);
    expect(hasStepFilters({ ...NO_STEP_FILTERS, kinds: new Set(['TOOL']) })).toBe(true);
  });

  it('reads and writes the filters in the URL, keeping other params', () => {
    const params = new URLSearchParams('span=s1&errors=1&kinds=LLM,BOGUS,TOOL');
    const filters = parseStepFilters(params);
    expect(filters).toEqual({ errorsOnly: true, slowOnly: false, kinds: new Set(['LLM', 'TOOL']) });
    expect(parseStepFilters(new URLSearchParams('kinds=RETRIEVAL,GUARDRAIL')).kinds).toEqual(
      new Set(['RETRIEVAL', 'GUARDRAIL'])
    );

    const next = serializeStepFilters(params, { ...filters, errorsOnly: false, slowOnly: true });
    expect(next.toString()).toBe('span=s1&kinds=LLM%2CTOOL&slow=1');
    expect(serializeStepFilters(next, NO_STEP_FILTERS).toString()).toBe('span=s1');
  });
});
