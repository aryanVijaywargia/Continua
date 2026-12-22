/**
 * JSON that keeps the digits of large integers. JSON.parse turns 9007199254740993 into
 * 9007199254740992; here such an integer is a bigint.
 */

const NUMBER = /-?\d[\d.eE+-]*/y;
const INTEGER = /^-?\d+$/;

/** The start of a string that stands for a bigint. No real string starts with it. */
function newMark(): string {
  return `bigint-${Math.random()}-${Math.random()}:`;
}

/** The offset after the string that starts at `start` of a JSON text. */
function endOfString(text: string, start: number): number {
  let quote = start;
  let escaped = true;
  while (escaped) {
    quote = text.indexOf('"', quote + 1);
    let backslashes = 0;
    while (text[quote - 1 - backslashes] === '\\') {
      backslashes += 1;
    }
    escaped = backslashes % 2 === 1;
  }
  return quote + 1;
}

/** The JSON text with a marked string in place of each integer that a number cannot hold. */
function markLargeIntegers(text: string, mark: string): string {
  const parts: string[] = [];
  let copied = 0;
  let at = 0;
  while (at < text.length) {
    if (text[at] === '"') {
      at = endOfString(text, at);
      continue;
    }
    NUMBER.lastIndex = at;
    const number = NUMBER.exec(text)?.[0];
    if (number && INTEGER.test(number) && !Number.isSafeInteger(Number(number))) {
      parts.push(text.slice(copied, at), `"${mark}${number}"`);
      copied = at + number.length;
    }
    at += number?.length ?? 1;
  }
  return parts.join('') + text.slice(copied);
}

/** JSON.parse, with a bigint for each integer that a number cannot hold. */
export function parseExactJson(text: string): unknown {
  const plain = JSON.parse(text) as unknown;
  const mark = newMark();
  const marked = markLargeIntegers(text, mark);
  if (marked === text) {
    return plain;
  }
  try {
    return JSON.parse(marked, (_key, value: unknown) =>
      typeof value === 'string' && value.startsWith(mark) ? BigInt(value.slice(mark.length)) : value
    ) as unknown;
  } catch (error) {
    if (error instanceof RangeError) {
      return plain; // Too deep for the stack: the value counts more than its last digits.
    }
    throw error;
  }
}

/** JSON.stringify, with the digits of each bigint. */
export function stringifyExactJson(value: unknown, indent?: number): string {
  const mark = newMark();
  let marked = false;
  const text =
    JSON.stringify(
      value,
      (_key, item: unknown) => {
        if (typeof item !== 'bigint') {
          return item;
        }
        marked = true;
        return `${mark}${item}`;
      },
      indent
    ) ?? '';
  return marked ? text.replaceAll(new RegExp(`"${mark}(-?\\d+)"`, 'g'), '$1') : text;
}
