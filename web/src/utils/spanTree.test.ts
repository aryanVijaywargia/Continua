import { beforeEach, describe, expect, it } from 'vitest';
import {
  createSpan,
  resetTestEntityCounter,
} from '../test/traceFixtures';
import { buildSpanIndex } from './failureAnalysis';
import {
  buildSpanTree,
  collectExpandableSpanIds,
  deriveVisibleRows,
  flattenPreorder,
  getAncestorIds,
} from './spanTree';

beforeEach(() => {
  resetTestEntityCounter();
});

describe('spanTree utilities', () => {
  it('builds a sorted tree and flattens it in preorder', () => {
    const spans = [
      createSpan({
        span_id: 'child-b',
        parent_span_id: 'root',
        name: 'Child B',
        started_at: '2026-03-14T10:00:02.000Z',
      }),
      createSpan({
        span_id: 'root',
        name: 'Root',
        started_at: '2026-03-14T10:00:00.000Z',
      }),
      createSpan({
        span_id: 'child-a',
        parent_span_id: 'root',
        name: 'Child A',
        started_at: '2026-03-14T10:00:01.000Z',
      }),
    ];

    const tree = buildSpanTree(spans);
    const rows = flattenPreorder(tree);

    expect(rows.map((row) => row.span.span_id)).toEqual(['root', 'child-a', 'child-b']);
    expect(rows.map((row) => row.depth)).toEqual([0, 1, 1]);
    expect(collectExpandableSpanIds(tree)).toEqual(new Set(['root']));
  });

  it('promotes orphaned spans to roots and breaks parent cycles deterministically', () => {
    const spans = [
      createSpan({
        span_id: 'cycle-a',
        parent_span_id: 'cycle-b',
        started_at: '2026-03-14T10:00:00.000Z',
      }),
      createSpan({
        span_id: 'cycle-b',
        parent_span_id: 'cycle-a',
        started_at: '2026-03-14T10:00:01.000Z',
      }),
      createSpan({
        span_id: 'orphan',
        parent_span_id: 'missing',
        started_at: '2026-03-14T10:00:02.000Z',
      }),
    ];

    const rows = flattenPreorder(buildSpanTree(spans));

    expect(rows.map((row) => row.span.span_id)).toEqual(['cycle-a', 'cycle-b', 'orphan']);
    expect(rows.map((row) => row.depth)).toEqual([0, 0, 0]);
  });

  it('derives visible rows from the shared expansion set and computes ancestor ids', () => {
    const spans = [
      createSpan({ span_id: 'root', name: 'Root' }),
      createSpan({
        span_id: 'child',
        name: 'Child',
        parent_span_id: 'root',
      }),
      createSpan({
        span_id: 'leaf',
        name: 'Leaf',
        parent_span_id: 'child',
      }),
    ];

    const tree = buildSpanTree(spans);
    const visibleRows = deriveVisibleRows(tree, new Set(['root']));

    expect(visibleRows.map((row) => row.span.span_id)).toEqual(['root', 'child']);
    expect(getAncestorIds('leaf', buildSpanIndex(spans))).toEqual(['root', 'child']);
  });
});

describe('spanTree utilities on deep trees (#320)', () => {
  const DEPTH = 10_000;
  const chain = () =>
    Array.from({ length: DEPTH }, (_, index) =>
      createSpan({
        span_id: `s${index}`,
        parent_span_id: index > 0 ? `s${index - 1}` : undefined,
        started_at: new Date(Date.UTC(2026, 2, 14, 10) + index).toISOString(),
      })
    );

  it('builds, flattens and expands a 10,000-level parent chain', () => {
    const tree = buildSpanTree(chain());
    expect(tree).toHaveLength(1);

    const rows = flattenPreorder(tree);
    expect(rows).toHaveLength(DEPTH);
    expect(rows[DEPTH - 1]).toMatchObject({ depth: DEPTH - 1, hasChildren: false });
    expect(rows.map((row) => row.span.span_id).slice(0, 3)).toEqual(['s0', 's1', 's2']);

    const expandable = collectExpandableSpanIds(tree);
    expect(expandable.size).toBe(DEPTH - 1);
    expect(deriveVisibleRows(tree, expandable)).toHaveLength(DEPTH);
    expect(deriveVisibleRows(tree, new Set())).toHaveLength(1);
  });

  it('still turns every span whose parent chain loops into a root', () => {
    const spans = [
      createSpan({ span_id: 'a', parent_span_id: 'c' }),
      createSpan({ span_id: 'b', parent_span_id: 'a' }),
      createSpan({ span_id: 'c', parent_span_id: 'b' }),
      createSpan({ span_id: 'tail', parent_span_id: 'a' }),
      createSpan({ span_id: 'root' }),
      createSpan({ span_id: 'leaf', parent_span_id: 'root' }),
    ];
    const rootIds = buildSpanTree(spans)
      .map((node) => node.span.span_id)
      .sort();
    expect(rootIds).toEqual(['a', 'b', 'c', 'root', 'tail']);
  });

  it('never makes a node its own ancestor when a span_id repeats', () => {
    const tree = buildSpanTree([
      createSpan({ span_id: 'a', parent_span_id: 'a' }),
      createSpan({ span_id: 'a' }),
    ]);
    expect(tree).toHaveLength(1);
    expect(tree[0].children).toHaveLength(0);
    expect(flattenPreorder(tree)).toHaveLength(1);
  });
});
