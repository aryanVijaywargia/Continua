import { fireEvent, render, screen, within } from '@testing-library/react';
import type { Span } from '../api/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { buildSpanTree, deriveVisibleRows } from '../utils/spanTree';
import {
  createSpan,
  createSpanChain,
  resetTestEntityCounter,
} from '../test/traceFixtures';
import { mockElementWidth } from '../test/elementWidth';
import {
  DERIVED_DURATION_NOTE,
  ExecutionWaterfall,
  WATERFALL_ROW_HEIGHT,
} from './ExecutionWaterfall';
import { getStepDuration, type StepDuration } from './trace/traceSteps';
import { useStepDurations, type StepDurations } from './trace/useStepDurations';

function buildDurations(spans: Span[]): StepDurations {
  const nowMs = Date.parse('2026-03-14T10:00:10.000Z');
  const byId = new Map<string, StepDuration>();
  for (const span of spans) {
    byId.set(span.span_id, getStepDuration(span, nowMs, false));
  }
  const values = [...byId.values()];
  return {
    byId,
    anyDerived: values.some((value) => value.derived),
    allDerived: values.length > 0 && values.every((value) => value.derived),
    runningUntilMs: values.some((value) => value.running) ? nowMs : null,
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

  it.each(['', '   '])('labels a step named %j "Unnamed step" in muted text (#674)', (name) => {
    const rootSpan = createSpan({
      span_id: 'root',
      name: 'agent.run',
      started_at: '2026-03-14T10:00:00.000Z',
      ended_at: '2026-03-14T10:00:02.000Z',
    });
    const blankSpan = createSpan({
      span_id: 'blank',
      name,
      parent_span_id: rootSpan.span_id,
      started_at: '2026-03-14T10:00:01.000Z',
      ended_at: '2026-03-14T10:00:02.000Z',
    });
    renderWaterfall([rootSpan, blankSpan]);

    const row = screen.getByRole('button', { name: 'Select step Unnamed step' }).parentElement!;
    expect(row).toHaveAttribute('title', 'Unnamed step');
    expect(within(row).getByText('Unnamed step')).toHaveClass('text-fg-3');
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
    const element = (
      revealTarget: string | null,
      expandedSpanIds = new Set(['root']),
      revealRequest = 0
    ) => (
      <ExecutionWaterfall
        events={[]}
        rows={deriveVisibleRows(tree, expandedSpanIds)}
        spans={spans}
        durations={durations}
        selectedSpanId={revealTarget}
        onSelectSpan={vi.fn()}
        revealTarget={revealTarget}
        revealRequest={revealRequest}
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

  it('scrolls to the selected step again on a reveal request (#657)', () => {
    const { element, rerender } = renderLongWaterfall(buildLongTrace());

    rerender(element('step-50'));
    stepList().scrollTop = 0;
    fireEvent.scroll(stepList());
    rerender(element('step-50'));
    expect(stepList().scrollTop).toBe(0);

    rerender(element('step-50', new Set(['root']), 1));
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

describe('ExecutionWaterfall deep nesting', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  /** The Step cell that holds a step's name, or null when the row is not rendered. */
  function stepCell(name: string): HTMLElement | null {
    return screen.queryByText(name, { exact: true })?.parentElement ?? null;
  }

  it('stops indenting where a name would get less than 120 px and shows the real depth', () => {
    mockElementWidth(290);
    const spans = createSpanChain(60);
    const tree = buildSpanTree(spans);
    const element = (revealTarget: string | null) => (
      <ExecutionWaterfall
        events={[]}
        rows={deriveVisibleRows(tree, new Set(spans.map((span) => span.span_id)))}
        spans={spans}
        durations={buildDurations(spans)}
        selectedSpanId={revealTarget}
        onSelectSpan={vi.fn()}
        revealTarget={revealTarget}
        traceStartedAt={spans[0].started_at}
        traceEndedAt={spans[0].ended_at}
      />
    );
    const { rerender } = render(element(null));

    // 290 px leaves 84 px of indent (6 levels) beside the toggle, depth mark,
    // kind tag, and a 120 px name.
    const expectStep = (depth: number) => {
      const cell = stepCell(spans[depth].name);
      if (!cell) {
        return false;
      }
      expect(cell.style.paddingLeft).toBe(`${Math.min(depth, 6) * 14}px`);
      if (depth > 6) {
        expect(within(cell).getByText(`Depth ${depth}`)).toHaveClass('sr-only');
      } else {
        expect(within(cell).queryByText(/^Depth/)).not.toBeInTheDocument();
      }
      return true;
    };
    expect(spans.filter((_, depth) => expectStep(depth)).length).toBeGreaterThan(20);
    // A row's tooltip names the step in full, with the depth once the indent stops.
    expect(screen.getByTitle(spans[3].name)).toContainElement(
      screen.getByRole('button', { name: `Select step ${spans[3].name}` })
    );

    rerender(element('d-59'));
    expect(expectStep(59)).toBe(true);
    expect(
      screen.getByRole('button', { name: 'Select step tool.search_documents.59' })
    ).toHaveAccessibleDescription('Depth 59');
    expect(screen.getByTitle('tool.search_documents.59 · depth 59')).toContainElement(
      screen.getByRole('button', { name: 'Select step tool.search_documents.59' })
    );
  });

  it('indents shallow steps as before', () => {
    mockElementWidth(290);
    const spans = createSpanChain(7);
    renderWaterfall(spans);

    spans.forEach((span, depth) => {
      expect(stepCell(span.name)?.style.paddingLeft).toBe(`${depth * 14}px`);
    });
    expect(screen.queryByText(/^Depth/)).not.toBeInTheDocument();
  });
});

describe('ExecutionWaterfall time axis (#633)', () => {
  const at = (ms: number) => new Date(Date.parse('2026-03-14T10:00:00.000Z') + ms).toISOString();

  /**
   * Measures durations with the page's own hook. The page measures running
   * steps to its last span fetch; here that is 1m 45s after the start.
   */
  function LiveWaterfall({
    spans,
    traceEndedAt,
    traceRunning = false,
  }: {
    spans: Span[];
    traceEndedAt?: string;
    traceRunning?: boolean;
  }) {
    const durations = useStepDurations(spans, Date.parse(at(105_000)), traceRunning);
    const rows = deriveVisibleRows(
      buildSpanTree(spans),
      new Set(spans.map((span) => span.span_id))
    );
    return (
      <ExecutionWaterfall
        events={[]}
        rows={rows}
        spans={spans}
        durations={durations}
        selectedSpanId={null}
        onSelectSpan={vi.fn()}
        revealTarget={null}
        traceStartedAt={spans[0].started_at}
        traceEndedAt={traceEndedAt}
        traceRunning={traceRunning}
      />
    );
  }

  /** A root step that ended at 2 s and a child that started at 1 s and was never closed. */
  function traceWithOpenStep(): Span[] {
    return [
      createSpan({ span_id: 'root', name: 'agent.run', started_at: at(0), ended_at: at(2000) }),
      createSpan({
        span_id: 'child',
        name: 'tool_left_open',
        status: 'STARTED',
        parent_span_id: 'root',
        started_at: at(1000),
      }),
    ].map((span) => ({ ...span, latency_ms: undefined }));
  }

  /** A root step and a child that starts 1 s later; neither has ended or has a recorded duration. */
  function runningTrace(): Span[] {
    return [
      createSpan({ span_id: 'root', name: 'agent.run', kind: 'AGENT', status: 'STARTED', started_at: at(0) }),
      createSpan({
        span_id: 'child',
        name: 'tool_in_flight',
        kind: 'TOOL',
        status: 'STARTED',
        parent_span_id: 'root',
        started_at: at(1000),
      }),
    ].map((span) => ({ ...span, latency_ms: undefined }));
  }

  const tickLabels = () =>
    Array.from(screen.getByTestId('time-axis').children).map((tick) => tick.textContent);

  it('runs the axis of a running trace to the time the Duration column measures to', () => {
    render(<LiveWaterfall spans={runningTrace()} traceRunning />);

    // The root step has run for 1m 45s, so the axis ends at 1.75 min.
    expect(screen.getByText('1m 45s')).toBeInTheDocument();
    expect(tickLabels()).toEqual(['0ms', '26.3s', '52.5s', '1.3m', '1.8m']);

    // Both running bars reach the right edge of the axis.
    const [rootBar, childBar] = screen.getAllByTestId('step-bar');
    expect(parseFloat(rootBar.style.width)).toBeCloseTo(100);
    expect(parseFloat(childBar.style.width)).toBeGreaterThan(90);
    expect(parseFloat(childBar.style.left) + parseFloat(childBar.style.width)).toBeCloseTo(100);
  });

  it('keeps the axis of a finished trace on its recorded end', () => {
    const spans = [
      createSpan({ span_id: 'root', name: 'agent.run', started_at: at(0), ended_at: at(2000) }),
      createSpan({
        span_id: 'child',
        name: 'tool',
        parent_span_id: 'root',
        started_at: at(1000),
        ended_at: at(1500),
      }),
    ].map((span) => ({ ...span, latency_ms: undefined }));
    render(<LiveWaterfall spans={spans} traceEndedAt={at(2000)} />);

    expect(tickLabels()).toEqual(['0ms', '500ms', '1.0s', '1.5s', '2.0s']);
  });

  it('ends a finished trace without an end time at its last activity, even with an open step', () => {
    // A terminal trace without an end has no known duration (getTraceTiming).
    render(<LiveWaterfall spans={traceWithOpenStep()} traceRunning={false} />);

    expect(tickLabels()).toEqual(['0ms', '500ms', '1.0s', '1.5s', '2.0s']);
    expect(screen.getByText('derived')).toHaveAttribute(
      'title',
      'Computed from recorded start and end timestamps. A step with no recorded end is measured to the trace end.'
    );
  });

  it('does not say the axis runs to the last update for a finished trace with an open step', () => {
    render(<LiveWaterfall spans={traceWithOpenStep()} traceEndedAt={at(2000)} traceRunning={false} />);

    expect(tickLabels()).toEqual(['0ms', '500ms', '1.0s', '1.5s', '2.0s']);
    expect(screen.getByText('derived')).toHaveAttribute(
      'title',
      'Computed from recorded start and end timestamps. A step with no recorded end is measured to the trace end.'
    );
  });

  it('stacks the derived badge over the Duration label, outside the time axis', () => {
    render(<LiveWaterfall spans={runningTrace()} traceRunning />);

    const badge = screen.getByText('derived');
    expect(badge.parentElement).toHaveClass('flex-col');
    expect(badge.nextElementSibling).toHaveTextContent(/^Duration$/);
    expect(screen.getByTestId('time-axis')).not.toContainElement(badge);
    expect(badge).toHaveAttribute('title', expect.stringContaining('time axis'));
  });
});
