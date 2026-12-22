import { stringifyExactJson } from './exactJson';

/**
 * JSON text of recorded data, with all digits of large integers. JSON.stringify runs out of
 * stack on a payload that nests thousands of levels deep, and an error while rendering takes
 * the whole page down.
 */

const MAX_INDENTED_DEPTH = 200;

/**
 * Indented; on one line when the value nests too deep to indent. The indent of a line grows
 * with its depth, so a small payload with thousands of levels becomes megabytes of spaces.
 */
export function indentedJson(value: unknown): string {
  if (isDeeperThan(value, MAX_INDENTED_DEPTH)) {
    return compactJson(value);
  }
  return stringifyExactJson(value, 2) || 'null';
}

function isDeeperThan(root: unknown, limit: number): boolean {
  let level: unknown[] = [root];
  for (let depth = 0; level.length > 0; depth += 1) {
    if (depth > limit) {
      return true;
    }
    level = level.flatMap((value) =>
      value !== null && typeof value === 'object' ? Object.values(value) : []
    );
  }
  return false;
}

/** On one line. */
export function compactJson(value: unknown): string {
  try {
    return stringifyExactJson(value) || 'null';
  } catch (error) {
    // The stack ran out. Any other value that has no JSON text, such as a cycle, is a TypeError.
    return error instanceof RangeError ? deepJson(value) : String(value);
  }
}

function deepJson(root: unknown): string {
  const parts: string[] = [];
  const next: Array<{ text: string } | { value: unknown }> = [{ value: root }];
  for (let item = next.pop(); item; item = next.pop()) {
    if ('text' in item) {
      parts.push(item.text);
      continue;
    }
    const { value } = item;
    if (value === null || typeof value !== 'object') {
      parts.push(stringifyExactJson(value) || 'null');
      continue;
    }
    const isArray = Array.isArray(value);
    parts.push(isArray ? '[' : '{');
    next.push({ text: isArray ? ']' : '}' });
    // JSON leaves out a property without a value.
    const entries = Object.entries(value).filter(([, child]) => isArray || child !== undefined);
    for (let index = entries.length - 1; index >= 0; index -= 1) {
      const [key, child] = entries[index]!;
      const comma = index > 0 ? ',' : '';
      next.push({ value: child }, { text: isArray ? comma : `${comma}${JSON.stringify(key)}:` });
    }
  }
  return parts.join('');
}
