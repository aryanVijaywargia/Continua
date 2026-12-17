import type { Span } from '../api/client';

export interface SpanTreeNode {
  span: Span;
  children: SpanTreeNode[];
}

export interface SpanTreeRow {
  span: Span;
  depth: number;
  hasChildren: boolean;
}

export function buildSpanTree(spans: Span[]): SpanTreeNode[] {
  const spanMap = new Map<string, SpanTreeNode>();
  const spanIndex = new Map<string, Span>();
  const inputOrder = new Map<string, number>();
  const roots: SpanTreeNode[] = [];
  const rootIds = new Set<string>();

  for (const [index, span] of spans.entries()) {
    spanMap.set(span.span_id, { span, children: [] });
    spanIndex.set(span.span_id, span);
    inputOrder.set(span.span_id, index);
  }

  const hasCycleInChain = cycleChecker(spanIndex);

  // One node per span_id, linked by the span that the node shows (the last one
  // with that id), so the cycle check and the links read the same parents and
  // no node can become its own ancestor. The store keeps span_id unique within
  // a trace, so this matters only for malformed input.
  for (const span of spanIndex.values()) {
    const node = spanMap.get(span.span_id);
    if (!node) {
      continue;
    }

    if (span.parent_span_id) {
      const parent = spanMap.get(span.parent_span_id);
      if (parent && !hasCycleInChain(span.span_id)) {
        parent.children.push(node);
        continue;
      }
    }

    addRoot(node, roots, rootIds);
  }

  sortTreeNodes(roots, inputOrder);
  return roots;
}

export function flattenPreorder(nodes: SpanTreeNode[]): SpanTreeRow[] {
  const rows: SpanTreeRow[] = [];
  walkPreorder(nodes, (node, depth) => {
    rows.push({
      span: node.span,
      depth,
      hasChildren: node.children.length > 0,
    });
    return true;
  });
  return rows;
}

export function deriveVisibleRows(
  nodes: SpanTreeNode[],
  expandedSpanIds: ReadonlySet<string>
): SpanTreeRow[] {
  const rows: SpanTreeRow[] = [];
  walkPreorder(nodes, (node, depth) => {
    const hasChildren = node.children.length > 0;
    rows.push({
      span: node.span,
      depth,
      hasChildren,
    });
    return hasChildren && expandedSpanIds.has(node.span.span_id);
  });
  return rows;
}

export function getAncestorIds(
  spanId: string,
  spanIndex: ReadonlyMap<string, Span>
): string[] {
  const ancestors: string[] = [];
  const visited = new Set<string>([spanId]);
  let current = spanIndex.get(spanId);

  while (current?.parent_span_id) {
    const parent = spanIndex.get(current.parent_span_id);
    if (!parent || visited.has(parent.span_id)) {
      break;
    }

    ancestors.push(parent.span_id);
    visited.add(parent.span_id);
    current = parent;
  }

  return ancestors.reverse();
}

export function collectExpandableSpanIds(nodes: SpanTreeNode[]): Set<string> {
  const expandableSpanIds = new Set<string>();
  walkPreorder(nodes, (node) => {
    if (node.children.length === 0) {
      return false;
    }
    expandableSpanIds.add(node.span.span_id);
    return true;
  });
  return expandableSpanIds;
}

/**
 * Visits nodes in preorder with their depth, with an explicit stack: a trace can
 * nest spans thousands of levels deep, past the call stack (#320). The visitor
 * returns whether to descend into the node's children.
 */
export function walkPreorder(
  nodes: readonly SpanTreeNode[],
  visit: (node: SpanTreeNode, depth: number) => boolean
) {
  const stack: { node: SpanTreeNode; depth: number }[] = [];
  for (let index = nodes.length - 1; index >= 0; index -= 1) {
    stack.push({ node: nodes[index], depth: 0 });
  }

  while (stack.length > 0) {
    const { node, depth } = stack.pop()!;
    if (!visit(node, depth)) {
      continue;
    }
    for (let index = node.children.length - 1; index >= 0; index -= 1) {
      stack.push({ node: node.children[index], depth: depth + 1 });
    }
  }
}

function addRoot(node: SpanTreeNode, roots: SpanTreeNode[], rootIds: Set<string>) {
  if (rootIds.has(node.span.span_id)) {
    return;
  }

  roots.push(node);
  rootIds.add(node.span.span_id);
}

/**
 * Returns a check that tells whether the parent chain of a span, the span
 * included, comes back to a span it already passed. Such a span is shown as a
 * root. Each span's answer is computed once, so the whole tree costs linear
 * time, not one walk per span (#320).
 */
function cycleChecker(spanIndex: ReadonlyMap<string, Span>): (spanId: string) => boolean {
  const known = new Map<string, boolean>();

  return (spanId) => {
    const path: string[] = [];
    const onPath = new Set<string>();
    let current = spanIndex.get(spanId);
    let result = false;

    while (current) {
      const cached = known.get(current.span_id);
      if (cached !== undefined) {
        result = cached;
        break;
      }
      if (onPath.has(current.span_id)) {
        result = true;
        break;
      }
      path.push(current.span_id);
      onPath.add(current.span_id);
      current = current.parent_span_id ? spanIndex.get(current.parent_span_id) : undefined;
    }

    for (const id of path) {
      known.set(id, result);
    }
    return result;
  };
}

function sortTreeNodes(nodes: SpanTreeNode[], inputOrder: ReadonlyMap<string, number>) {
  const compare = (left: SpanTreeNode, right: SpanTreeNode) => {
    const delta =
      new Date(left.span.started_at).getTime() -
      new Date(right.span.started_at).getTime();

    if (delta !== 0) {
      return delta;
    }

    return (
      (inputOrder.get(left.span.span_id) ?? Number.MAX_SAFE_INTEGER) -
      (inputOrder.get(right.span.span_id) ?? Number.MAX_SAFE_INTEGER)
    );
  };

  const visited = new Set<string>();
  const pending: SpanTreeNode[][] = [nodes];
  while (pending.length > 0) {
    const siblings = pending.pop()!;
    siblings.sort(compare);
    for (const node of siblings) {
      if (visited.has(node.span.span_id)) {
        continue;
      }
      visited.add(node.span.span_id);
      pending.push(node.children);
    }
  }
}
