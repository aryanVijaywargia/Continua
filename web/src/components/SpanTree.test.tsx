import { render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { getAccessibleSummary, type RetrySafetyAssessment } from '../utils/retrySafety';
import { buildSpanTree, deriveVisibleRows } from '../utils/spanTree';
import {
  createSpan,
  createSpanChain,
  resetTestEntityCounter,
} from '../test/traceFixtures';
import { mockElementWidth } from '../test/elementWidth';
import { SpanTree } from './SpanTree';

beforeEach(() => {
  resetTestEntityCounter();
});

describe('SpanTree retry safety', () => {
  it('shows a classified retry-safety badge on failed spans with the failure chips', () => {
    const rootSpan = createSpan({
      span_id: 'root-span',
      name: 'Root span',
      status: 'COMPLETED',
    });
    const failedSpan = createSpan({
      span_id: 'failed-span',
      name: 'Failed span',
      parent_span_id: rootSpan.span_id,
      status: 'FAILED',
    });
    const completedSpan = createSpan({
      span_id: 'completed-span',
      name: 'Completed span',
      parent_span_id: rootSpan.span_id,
      status: 'COMPLETED',
    });

    const rows = deriveVisibleRows(buildSpanTree([rootSpan, failedSpan, completedSpan]), new Set([rootSpan.span_id]));

    render(
      <SpanTree
        rows={rows}
        expandedSpanIds={new Set([rootSpan.span_id])}
        selectedSpanId={failedSpan.span_id}
        onSelectSpan={vi.fn()}
        onToggleExpand={vi.fn()}
        failedSpanIds={new Set([failedSpan.span_id])}
        primaryAncestorPath={new Set([rootSpan.span_id, failedSpan.span_id])}
        revealPath={new Set()}
        inlineErrorPreviews={new Map()}
        spanAssessments={
          new Map<string, RetrySafetyAssessment>([
            [
              failedSpan.span_id,
              {
                classification: 'unsafe',
                reason: 'mutating_non_idempotent',
                decisiveSpanId: failedSpan.span_id,
                decisiveSpanName: failedSpan.name,
                decisiveEventId: 'effect-1',
              },
            ],
          ])
        }
      />
    );

    const failedRow = screen.getByRole('button', { name: 'Select span Failed span' });
    expect(failedRow).toHaveAttribute('aria-pressed', 'true');
    expect(within(failedRow).getByText('Failed')).toBeInTheDocument();
    expect(
      within(screen.getByRole('button', { name: 'Select span Root span' })).getByText('Failure path')
    ).toBeInTheDocument();
    expect(
      within(failedRow).getByLabelText(getAccessibleSummary('unsafe'))
    ).toBeInTheDocument();

    const completedRow = screen.getByRole('button', { name: 'Select span Completed span' });
    expect(
      within(completedRow).queryByLabelText(getAccessibleSummary('unsafe'))
    ).not.toBeInTheDocument();
  });

  it('does not repeat an unknown verdict on failed rows', () => {
    const failedSpan = createSpan({ span_id: 'failed-span', name: 'Failed span', status: 'FAILED' });

    render(
      <SpanTree
        rows={deriveVisibleRows(buildSpanTree([failedSpan]), new Set())}
        expandedSpanIds={new Set()}
        selectedSpanId={null}
        onSelectSpan={vi.fn()}
        failedSpanIds={new Set([failedSpan.span_id])}
        primaryAncestorPath={new Set([failedSpan.span_id])}
        revealPath={new Set()}
        inlineErrorPreviews={new Map()}
        spanAssessments={
          new Map<string, RetrySafetyAssessment>([
            [failedSpan.span_id, { classification: 'unknown', reason: 'no_effect_events' }],
          ])
        }
      />
    );

    expect(screen.queryByLabelText(getAccessibleSummary('unknown'))).not.toBeInTheDocument();
  });
});

describe('SpanTree reveal', () => {
  const scrollIntoView = vi.fn();

  beforeEach(() => {
    scrollIntoView.mockReset();
    Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', {
      configurable: true,
      value: scrollIntoView,
    });
  });

  afterEach(() => {
    delete (HTMLElement.prototype as Partial<HTMLElement>).scrollIntoView;
  });

  /** The workspace's reveal path: the selected span and its ancestors. */
  const revealPathOf = (spanId: string | null) => new Set(spanId ? ['root', spanId] : []);

  function renderTree() {
    const root = createSpan({ span_id: 'root', name: 'Root span' });
    const first = createSpan({ span_id: 'first', name: 'First span', parent_span_id: 'root' });
    const second = createSpan({ span_id: 'second', name: 'Second span', parent_span_id: 'root' });
    const tree = buildSpanTree([root, first, second]);
    const element = (
      selectedSpanId: string | null,
      {
        expandedSpanIds = new Set(['root']),
        revealPath = revealPathOf(selectedSpanId),
      }: { expandedSpanIds?: Set<string>; revealPath?: Set<string> } = {}
    ) => (
      <SpanTree
        rows={deriveVisibleRows(tree, expandedSpanIds)}
        expandedSpanIds={expandedSpanIds}
        selectedSpanId={selectedSpanId}
        onSelectSpan={vi.fn()}
        failedSpanIds={new Set()}
        primaryAncestorPath={new Set()}
        revealPath={revealPath}
        inlineErrorPreviews={new Map()}
      />
    );
    return { element, ...render(element(null)) };
  }

  const rowOf = (name: string) =>
    screen.getByRole('button', { name: `Select span ${name}` }).closest('li');

  it('scrolls to a new selection once and not again when the rows change', () => {
    const { element, rerender } = renderTree();
    expect(scrollIntoView).not.toHaveBeenCalled();

    rerender(element('second'));
    expect(scrollIntoView).toHaveBeenCalledTimes(1);
    expect(scrollIntoView).toHaveBeenLastCalledWith({ block: 'nearest' });
    expect(scrollIntoView.mock.contexts[0]).toBe(rowOf('Second span'));

    // A live refresh rebuilds the rows and the reveal path.
    rerender(element('second'));
    expect(scrollIntoView).toHaveBeenCalledTimes(1);

    rerender(element('first'));
    expect(scrollIntoView).toHaveBeenCalledTimes(2);
    expect(scrollIntoView.mock.contexts[1]).toBe(rowOf('First span'));
  });

  it('scrolls to a selected span once its collapsed parent expands', () => {
    const { element, rerender } = renderTree();
    const revealPath = revealPathOf('second');

    rerender(element('second', { expandedSpanIds: new Set(), revealPath }));
    expect(scrollIntoView).not.toHaveBeenCalled();

    rerender(element('second', { revealPath }));
    expect(scrollIntoView).toHaveBeenCalledTimes(1);
    expect(scrollIntoView.mock.contexts[0]).toBe(rowOf('Second span'));
  });
});

describe('SpanTree deep nesting', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  function renderChain(length: number) {
    const spans = createSpanChain(length);
    const expandedSpanIds = new Set(spans.map((span) => span.span_id));
    render(
      <SpanTree
        rows={deriveVisibleRows(buildSpanTree(spans), expandedSpanIds)}
        expandedSpanIds={expandedSpanIds}
        selectedSpanId={null}
        onSelectSpan={vi.fn()}
        onToggleExpand={vi.fn()}
        failedSpanIds={new Set()}
        primaryAncestorPath={new Set()}
        revealPath={new Set()}
        inlineErrorPreviews={new Map()}
      />
    );
    return spans;
  }

  const rowOf = (name: string) =>
    screen.getByRole('button', { name: `Select span ${name}` }).closest('li');

  it('stops indenting where a name would get less than 120 px and shows the real depth', () => {
    // 600 px leaves 290 px of indent (18 levels) beside the other parts of a row.
    mockElementWidth(600);
    const spans = renderChain(60);

    spans.forEach((span, depth) => {
      expect(rowOf(span.name)).toHaveStyle({ paddingLeft: `${8 + Math.min(depth, 18) * 16}px` });
    });
    expect(screen.queryByTitle('Depth 18')).not.toBeInTheDocument();
    expect(screen.getByTitle('Depth 19')).toBeInTheDocument();
    const deepest = screen.getByRole('button', { name: `Select span ${spans[59].name}` });
    expect(deepest).toHaveAccessibleDescription(/^Depth 59/);
    expect(within(deepest).getByTitle(spans[59].name)).toHaveClass('truncate');
  });

  it('indents shallow steps as before', () => {
    mockElementWidth(600);
    const spans = renderChain(5);

    spans.forEach((span, depth) => {
      expect(rowOf(span.name)).toHaveStyle({ paddingLeft: `${8 + depth * 16}px` });
    });
    expect(screen.queryByText(/^Depth/)).not.toBeInTheDocument();
  });
});
