/**
 * JSON text of recorded data. JSON.stringify runs out of stack on a payload that nests
 * thousands of levels deep, and an error while rendering takes the whole page down.
 */

/** Indented; on one line when the value nests too deep to indent. */
export function indentedJson(value: unknown): string {
  try {
    return JSON.stringify(value, null, 2) ?? 'null';
  } catch {
    return compactJson(value);
  }
}

/** On one line. */
export function compactJson(value: unknown): string {
  try {
    return JSON.stringify(value) ?? 'null';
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
      parts.push(JSON.stringify(value) ?? 'null');
      continue;
    }
    const isArray = Array.isArray(value);
    parts.push(isArray ? '[' : '{');
    next.push({ text: isArray ? ']' : '}' });
    const entries = Object.entries(value);
    for (let index = entries.length - 1; index >= 0; index -= 1) {
      const [key, child] = entries[index]!;
      const comma = index > 0 ? ',' : '';
      next.push({ value: child }, { text: isArray ? comma : `${comma}${JSON.stringify(key)}:` });
    }
  }
  return parts.join('');
}
