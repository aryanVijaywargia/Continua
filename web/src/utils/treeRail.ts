import { walkPreorder, type SpanTreeNode } from './spanTree';

export const EXPAND_ALL_REVEAL_COUNT_THRESHOLD = 700;

export function estimateExpandAllRevealCount(
  nodes: SpanTreeNode[],
  expandedSpanIds: ReadonlySet<string>
): number {
  let revealCount = 0;
  walkPreorder(nodes, (node) => {
    if (node.children.length === 0) {
      return false;
    }
    if (expandedSpanIds.has(node.span.span_id)) {
      return true;
    }
    revealCount += countTreeRows(node.children);
    return false;
  });
  return revealCount;
}

function countTreeRows(nodes: SpanTreeNode[]): number {
  let rowCount = 0;
  walkPreorder(nodes, () => {
    rowCount += 1;
    return true;
  });
  return rowCount;
}
