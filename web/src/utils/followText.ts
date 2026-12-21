/** A part of a JSON text, from start to end. */
export interface TextPart {
  start: number;
  end: number;
}

interface Token {
  text: string;
  start: number;
}

// A string that is not closed yet ends with its line: the user can be writing it.
const TOKEN = /"(?:[^"\\\n]|\\.)*"?|[{}[\],:]|[^\s{}[\],:"]+/g;

function tokenize(text: string): Token[] {
  return Array.from(text.matchAll(TOKEN), (match) => ({ text: match[0], start: match.index }));
}

/** The index of the first token that starts at the offset or after it. */
function tokenAt(tokens: Token[], offset: number): number {
  let low = 0;
  let high = tokens.length;
  while (low < high) {
    const middle = (low + high) >> 1;
    if (tokens[middle].start < offset) {
      low = middle + 1;
    } else {
      high = middle;
    }
  }
  return low;
}

function textOf(tokens: Token[], from: number, to: number): string {
  let text = '';
  for (let index = from; index < to; index += 1) {
    text += `${tokens[index].text}\n`;
  }
  return text;
}

/** The objects that are elements of a list, by their text: the index of the first token of each. */
function listObjects(tokens: Token[]): Map<string, number[]> {
  const found = new Map<string, number[]>();
  const open: number[] = [];
  tokens.forEach(({ text }, index) => {
    if (text === '{') {
      open.push(index);
    } else if (text === '}') {
      const start = open.pop();
      const before = start === undefined ? undefined : tokens[start - 1]?.text;
      if (start !== undefined && (before === '[' || before === ',')) {
        const key = textOf(tokens, start, index + 1);
        found.set(key, [...(found.get(key) ?? []), start]);
      }
    }
  });
  return found;
}

/**
 * Finds parts of the text before again in the text after, which the user made from it. Spaces
 * and line breaks do not count. The result gives the offset in after of an offset inside a part,
 * or undefined when the part changed, or when it is not certain which part it is now.
 *
 * A part that is an object of a list, such as a rule, can move. Any other part must be in the
 * unchanged start or end of the text.
 */
export function followText(
  before: string,
  after: string
): (offset: number, part: TextPart, isListObject: boolean) => number | undefined {
  if (before === after) {
    return (offset) => offset;
  }
  const a = tokenize(before);
  const b = tokenize(after);
  const shortest = Math.min(a.length, b.length);
  let head = 0;
  while (head < shortest && a[head].text === b[head].text) {
    head += 1;
  }
  let tail = 0;
  while (tail < shortest && a[a.length - 1 - tail].text === b[b.length - 1 - tail].text) {
    tail += 1;
  }
  const objectsBefore = listObjects(a);
  const objectsAfter = listObjects(b);

  return (offset, part, isListObject) => {
    const first = tokenAt(a, part.start);
    const end = Math.max(tokenAt(a, part.end), first + 1);
    const isInHead = end <= head;
    const isInTail = first >= a.length - tail;
    let move: number | undefined;
    if (isInHead !== isInTail) {
      move = isInHead ? 0 : b.length - a.length;
    } else if (isInHead && a.length === b.length) {
      move = 0;
    }
    if (isListObject) {
      const key = textOf(a, first, end);
      const from = objectsBefore.get(key) ?? [];
      const to = objectsAfter.get(key) ?? [];
      if (from.length !== to.length) {
        // A copy came or went, so nothing says which of them this one is.
        return undefined;
      }
      if (from.length === 1) {
        move = to[0] - first;
      }
    }
    return move === undefined ? undefined : b[tokenAt(a, offset) + move]?.start;
  };
}
