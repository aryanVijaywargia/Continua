export interface DiffLine {
  kind: 'same' | 'removed' | 'added';
  text: string;
}

/** Over this many pairs of lines, a changed part shows as removed and added as a whole. */
const MAX_PAIRS = 1_000_000;

/** The lines of before and after in one list: the ones they share, and what differs. */
export function diffLines(before: string, after: string): DiffLine[] {
  const a = before.split('\n');
  const b = after.split('\n');
  let head = 0;
  while (head < a.length && head < b.length && a[head] === b[head]) {
    head += 1;
  }
  let tail = 0;
  while (
    tail < a.length - head &&
    tail < b.length - head &&
    a[a.length - 1 - tail] === b[b.length - 1 - tail]
  ) {
    tail += 1;
  }
  return [
    ...lines('same', a.slice(0, head)),
    ...diffMiddle(a.slice(head, a.length - tail), b.slice(head, b.length - tail)),
    ...lines('same', a.slice(a.length - tail)),
  ];
}

function lines(kind: DiffLine['kind'], texts: string[]): DiffLine[] {
  return texts.map((text) => ({ kind, text }));
}

function diffMiddle(a: string[], b: string[]): DiffLine[] {
  if (a.length * b.length > MAX_PAIRS) {
    return [...lines('removed', a), ...lines('added', b)];
  }
  // shared[i][j] is how many lines a from i and b from j have in common, in order.
  const shared = Array.from({ length: a.length + 1 }, () => new Uint32Array(b.length + 1));
  for (let i = a.length - 1; i >= 0; i -= 1) {
    for (let j = b.length - 1; j >= 0; j -= 1) {
      shared[i][j] =
        a[i] === b[j] ? shared[i + 1][j + 1] + 1 : Math.max(shared[i + 1][j], shared[i][j + 1]);
    }
  }
  const out: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < a.length || j < b.length) {
    if (i < a.length && j < b.length && a[i] === b[j]) {
      out.push({ kind: 'same', text: a[i] });
      i += 1;
      j += 1;
    } else if (j === b.length || (i < a.length && shared[i + 1][j] >= shared[i][j + 1])) {
      out.push({ kind: 'removed', text: a[i] });
      i += 1;
    } else {
      out.push({ kind: 'added', text: b[j] });
      j += 1;
    }
  }
  return out;
}

/**
 * For each line of before, by its number from 1, its number in after. A line that after
 * changed or removed has none.
 */
export function followLines(before: string, after: string): Map<number, number> {
  const numbers = new Map<number, number>();
  let from = 0;
  let to = 0;
  for (const { kind } of diffLines(before, after)) {
    from += kind === 'added' ? 0 : 1;
    to += kind === 'removed' ? 0 : 1;
    if (kind === 'same') {
      numbers.set(from, to);
    }
  }
  return numbers;
}
