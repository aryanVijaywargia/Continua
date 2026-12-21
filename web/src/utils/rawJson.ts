/**
 * JSON as text. JSON.parse changes a number such as 9007199254740993 and forgets where each
 * part was, so a text that must keep its digits, or has problems to point at, is read here.
 */

/** Where a member of an object or an element of a list is, and where its value starts. */
export interface JsonRange {
  start: number;
  valueStart: number;
  end: number;
}

export interface RawJson {
  /** The text with an indent of two spaces. Each scalar is as it was. */
  formatted: string;
  /**
   * The parts of the value by their place, such as servers.github.tools[0]. The names are the
   * ones of the problems and warnings of the server (internal/engine/policy).
   */
  places: Map<string, JsonRange>;
}

export class JsonSyntaxError extends Error {
  constructor(
    message: string,
    public offset: number
  ) {
    super(message);
    this.name = 'JsonSyntaxError';
  }
}

const SPACE = /[ \t\n\r]*/y;
const STRING = /"(?:[^"\\\p{Cc}]|[\x7f-\x9f]|\\(?:["\\/bfnrt]|u[0-9a-fA-F]{4}))*"/uy;
const NUMBER_OR_WORD = /-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?|true|false|null/y;
const PLAIN_KEY = /^[A-Za-z0-9_-]+$/;
const MAX_DEPTH = 500;

// What strconv.Quote of Go writes for a character that it does not show.
const SHOWN = /^[\p{L}\p{M}\p{N}\p{P}\p{S} ]$/u;
const SHORT_ESCAPES: Record<string, string> = {
  '"': '\\"',
  '\\': '\\\\',
  '\x07': '\\a',
  '\b': '\\b',
  '\f': '\\f',
  '\n': '\\n',
  '\r': '\\r',
  '\t': '\\t',
  '\v': '\\v',
};

/** The key as strconv.Quote of Go writes it, because the server names the places with that. */
function quoteAsGo(key: string): string {
  const quoted = Array.from(key, (character) => {
    const code = character.codePointAt(0)!;
    if (code >= 0xd800 && code <= 0xdfff) {
      return '\ufffd'; // Go reads half of a surrogate pair as this character.
    }
    if (SHORT_ESCAPES[character] !== undefined || SHOWN.test(character)) {
      return SHORT_ESCAPES[character] ?? character;
    }
    const [prefix, digits] =
      code < 0x20 || code === 0x7f ? ['\\x', 2] : code < 0x10000 ? ['\\u', 4] : ['\\U', 8];
    return prefix + code.toString(16).padStart(digits, '0');
  });
  return `"${quoted.join('')}"`;
}

function placeOfKey(parent: string, key: string): string {
  if (!PLAIN_KEY.test(key)) {
    return `${parent}[${quoteAsGo(key)}]`;
  }
  return parent ? `${parent}.${key}` : key;
}

/** Reads a JSON text, or throws a JsonSyntaxError that says where it stops to be JSON. */
export function readRawJson(text: string): RawJson {
  const places = new Map<string, JsonRange>();
  let at = 0;

  const fail = (message: string): never => {
    throw new JsonSyntaxError(message, at);
  };
  const take = (pattern: RegExp): string | undefined => {
    pattern.lastIndex = at;
    const found = pattern.exec(text)?.[0];
    at += found?.length ?? 0;
    return found;
  };
  const takeString = () =>
    take(STRING) ??
    (text[at] === '"' ? fail('This text has no closing quote, or a character that needs an escape') : undefined);

  const value = (place: string, depth: number): string => {
    const open = text[at];
    if (open !== '{' && open !== '[') {
      return takeString() ?? take(NUMBER_OR_WORD) ?? fail('A JSON value is missing here');
    }
    if (depth > MAX_DEPTH) {
      fail('This is nested too deep');
    }
    const close = open === '{' ? '}' : ']';
    const parts: string[] = [];
    at += 1;
    take(SPACE);
    while (text[at] !== close) {
      if (parts.length > 0) {
        if (text[at] !== ',') {
          fail(`"," or "${close}" is missing here`);
        }
        at += 1;
        take(SPACE);
        if (text[at] === close) {
          fail(`Remove the comma before this "${close}"`);
        }
      }
      const start = at;
      let inner = `${place}[${parts.length}]`;
      let key = '';
      if (open === '{') {
        key = takeString() ?? fail('A name in double quotes is missing here');
        inner = placeOfKey(place, JSON.parse(key) as string);
        take(SPACE);
        if (text[at] !== ':') {
          fail('":" is missing here');
        }
        at += 1;
        take(SPACE);
      }
      const valueStart = at;
      const formatted = value(inner, depth + 1);
      parts.push(key ? `${key}: ${formatted}` : formatted);
      places.set(inner, { start, valueStart, end: at });
      take(SPACE);
    }
    at += 1;
    const indent = '  '.repeat(depth);
    return parts.length === 0
      ? open + close
      : `${open}\n${parts.map((part) => `${indent}  ${part}`).join(',\n')}\n${indent}${close}`;
  };

  take(SPACE);
  const formatted = value('', 0);
  take(SPACE);
  if (at < text.length) {
    fail('The JSON value ends before this');
  }
  return { formatted, places };
}

/** The range of the place, or of the nearest part around it that the text has. */
export function rangeOfPlace(places: RawJson['places'], place: string): JsonRange | undefined {
  const exact = places.get(place);
  if (exact) {
    return exact;
  }
  let nearest = '';
  for (const known of places.keys()) {
    if (known.length > nearest.length && place.startsWith(known) && /[.[]/.test(place[known.length])) {
      nearest = known;
    }
  }
  return places.get(nearest);
}

/** Returns the number of the line, from 1, that has an offset of the text. */
export function lineCounter(text: string): (offset: number) => number {
  const ends = Array.from(text.matchAll(/\n/g), ({ index }) => index);
  return (offset) => {
    let low = 0;
    let high = ends.length;
    while (low < high) {
      const middle = (low + high) >> 1;
      if (ends[middle] < offset) {
        low = middle + 1;
      } else {
        high = middle;
      }
    }
    return low + 1;
  };
}
