import { fireEvent, render, screen, within } from '@testing-library/react';
import type { Span } from '../api/client';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { buildSpanTree, deriveVisibleRows } from '../utils/spanTree';
import {
  createSpan,
  resetTestEntityCounter,
} from '../test/traceFixtures';
import {
  DERIVED_DURATION_NOTE,
  ExecutionWaterfall,
  WATERFALL_ROW_HEIGHT,
} from './ExecutionWaterfall';
import { getStepDuration, type StepDuration } from './trace/traceSteps';
import type { StepDurations } from './trace/useStepDurations';

function buildDurations(spans: Span[]): StepDurations {
  const byId = new Map<string, StepDuration>();
  for (const span of spans) {
    byId.set(span.span_id, getStepDuration(span, Date.parse('2026-03-14T10:00:10.000Z')));
  }
  const values = [...byId.values()];
  return {
    byId,
    anyDerived: values.some((value) => value.derived),
    allDerived: values.length > 0 && values.every((value) => value.derived),
  };
}

function renderWaterfall(spans: Span[], onSelectSpan = vi.fn()) {
  const tree = buildSpanTree(spans);
  const rows = deriveVisibleRows(tree, new Set(spans.map((span) => span.span_id)));
  render(
    <ExecutionWaterfall
      events={[]}
      rows={rows}
      spans={spans}
      durations={buildDurations(spans)}
      selectedSpanId={null}
      onSelectSpan={onSelectSpan}
      revealTarget={null}
      traceStartedAt={spans[0].started_at}
      traceEndedAt={spans[0].ended_at}
    />
  );
  return onSelectSpan;
}

beforeEach(() => {
  resetTestEntityCounter();
});

describe('ExecutionWaterfall', () => {
  it('shows kind, tokens, and cost per row and no retry-safety pill on failed rows', () => {
    const rootSpan = createSpan({
      span_id: 'waterfall-root',
      name: 'Waterfall root',
      kind: 'AGENT',
      status: 'FAILED',
      started_at: '2026-03-14T10:00:00.000Z',
      ended_at: '2026-03-14T10:00:04.000Z',
      latency_ms: 4000,
    });
    const failedSpan = createSpan({
      span_id: 'waterfall-failed',
      name: 'Failed waterfall span',
      kind: 'TOOL',
      parent_span_id: rootSpan.span_id,
      status: 'FAILED',
      started_at: '2026-03-14T10:00:01.000Z',
      ended_at: '2026-03-14T10:00:02.000Z',
      latency_ms: 1000,
    });
    const llmSpan = createSpan({
      span_id: 'waterfall-llm',
      name: 'Plan step',
      kind: 'LLM',
      parent_span_id: rootSpan.span_id,
      started_at: '2026-03-14T10:00:02.000Z',
      ended_at: '2026-03-14T10:00:03.000Z',
      latency_ms: 1000,
      tokens_in: 900,
      tokens_out: 304,
      cost_usd: 0.002,
    });
    renderWaterfall([rootSpan, failedSpan, llmSpan]);

    const section = screen.getByRole('region', { name: 'Execution steps' });
    expect(within(section).queryByText(/retry/i)).not.toBeInTheDocument();
    expect(within(section).getByText('Failed waterfall span')).toHaveClass('truncate', 'text-err');
    expect(within(section).getByText('Plan step')).toHaveClass('text-fg');
    expect(within(section).getByText('1.2K')).toBeInTheDocument();
    expect(within(section).getByText('$0.0020')).toBeInTheDocument();
    expect(
      Array.from(section.querySelectorAll('[data-kind]')).map((tag) => tag.textContent)
    ).toEqual(['AGENT', 'TOOL', 'LLM']);

    const [rootBar, failedBar, llmBar] = screen.getAllByTestId('step-bar');
    expect(rootBar.style.border).toContain('var(--err)');
    expect(failedBar.style.background).toBe('var(--err)');
    expect(llmBar.style.background).toBe('var(--kind-llm)');
  });

  it('uses a uniform row height and selects a step from its row', () => {
    expect(WATERFALL_ROW_HEIGHT).toBe(30);
    const root = createSpan({
      span_id: 'root',
      name: 'Root step',
      started_at: '2026-03-14T10:00:00.000Z',
      ended_at: '2026-03-14T10:00:02.000Z',
      latency_ms: 2000,
    });
    const onSelectSpan = renderWaterfall([root]);

    expect(screen.getByText('0ms')).toBeInTheDocument();
    expect(screen.getByText('2.0s')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Select step Root step' }));
    expect(onSelectSpan).toHaveBeenCalledWith('root');
    expect(screen.queryByText(DERIVED_DURATION_NOTE)).not.toBeInTheDocument();
  });

  it('marks derived durations and shows the honesty note', () => {
    const root = {
      ...createSpan({
        span_id: 'derived-root',
        name: 'Derived root',
        started_at: '2026-03-14T10:00:00.000Z',
        ended_at: '2026-03-14T10:00:01.500Z',
      }),
      latency_ms: undefined,
    };
    renderWaterfall([root]);

    expect(screen.getByText(DERIVED_DURATION_NOTE)).toBeInTheDocument();
    expect(screen.getAllByText(/derived/i).length).toBeGreaterThan(0);
  });

  it('says when the filters leave no rows', () => {
    const root = createSpan({ span_id: 'only', name: 'Only step' });
    render(
      <ExecutionWaterfall
        events={[]}
        rows={[]}
        spans={[root]}
        durations={buildDurations([root])}
        selectedSpanId={null}
        onSelectSpan={vi.fn()}
        revealTarget={null}
        traceStartedAt={root.started_at}
      />
    );
    expect(screen.getByText('No steps match these filters.')).toBeInTheDocument();
  });

  it('shows an empty state without steps', () => {
    render(
      <ExecutionWaterfall
        events={[]}
        rows={[]}
        spans={[]}
        durations={buildDurations([])}
        selectedSpanId={null}
        onSelectSpan={vi.fn()}
        revealTarget={null}
      />
    );
    expect(screen.getByText('No steps were recorded for this trace.')).toBeInTheDocument();
  });
});

describe('ExecutionWaterfall reveal', () => {
  const at = (ms: number) => new Date(Date.parse('2026-03-14T10:00:00.000Z') + ms).toISOString();

  function buildLongTrace(): Span[] {
    const root = createSpan({
      span_id: 'root',
      name: 'Root step',
      started_at: at(0),
      ended_at: at(10_000),
      latency_ms: 10_000,
    });
    const steps = Array.from({ length: 60 }, (_, index) =>
      createSpan({
        span_id: `step-${index + 1}`,
        name: `Step ${index + 1}`,
        parent_span_id: 'root',
        started_at: at((index + 1) * 100),
        ended_at: at((index + 1) * 100 + 80),
        latency_ms: 80,
      })
    );
    return [root, ...steps];
  }

  function renderLongWaterfall(spans: Span[]) {
    const tree = buildSpanTree(spans);
    const durations = buildDurations(spans);
    const element = (revealTarget: string | null, expandedSpanIds = new Set(['root'])) => (
      <ExecutionWaterfall
        events={[]}
        rows={deriveVisibleRows(tree, expandedSpanIds)}
        spans={spans}
        durations={durations}
        selectedSpanId={revealTarget}
        onSelectSpan={vi.fn()}
        revealTarget={revealTarget}
        expandedSpanIds={expandedSpanIds}
        traceStartedAt={spans[0].started_at}
        traceEndedAt={spans[0].ended_at}
      />
    );
    return { element, ...render(element(null)) };
  }

  function stepList(): HTMLElement {
    const list = screen
      .getByRole('region', { name: 'Execution steps' })
      .querySelector<HTMLElement>('.overflow-y-auto');
    if (!list) {
      throw new Error('The step list is not rendered.');
    }
    return list;
  }

  it('scrolls to a new selection once and keeps the scroll position when the rows change', () => {
    const { element, rerender } = renderLongWaterfall(buildLongTrace());

    rerender(element('step-50'));
    expect(stepList().scrollTop).toBeGreaterThan(0);
    expect(screen.getByRole('button', { name: 'Select step Step 50' })).toBeInTheDocument();

    // The operator scrolls away; a live refresh then rebuilds the rows.
    stepList().scrollTop = 0;
    fireEvent.scroll(stepList());
    rerender(element('step-50', new Set(['root'])));
    expect(stepList().scrollTop).toBe(0);

    rerender(element('step-40'));
    expect(stepList().scrollTop).toBeGreaterThan(0);
  });

  it('scrolls to a selected step once its collapsed parent expands', () => {
    const { element, rerender } = renderLongWaterfall(buildLongTrace());

    rerender(element('step-50', new Set()));
    expect(stepList().scrollTop).toBe(0);

    rerender(element('step-50'));
    expect(stepList().scrollTop).toBeGreaterThan(0);
  });
});
