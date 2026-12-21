import { describe, expect, it } from 'vitest';
import { JsonSyntaxError, lineCounter, rangeOfPlace, readRawJson } from './rawJson';

function syntaxError(text: string): string {
  try {
    readRawJson(text);
  } catch (error) {
    const { message, offset } = error as JsonSyntaxError;
    return `${offset} ${message}`;
  }
  return 'valid';
}

describe('readRawJson', () => {
  it('keeps each scalar as it was written', () => {
    const scalars = '[9007199254740993,1.0,-0.10e+5,1E400,"\\u0041\\/\u007f","é😀",true,null]';
    expect(readRawJson(scalars).formatted.replace(/\n */g, '')).toBe(scalars);
  });

  it('formats as JSON.stringify does with an indent of 2', () => {
    const value = { a: { b: [], c: {} }, 'd e': [1, [2, { f: 'g' }]], '': '' };
    const expected = JSON.stringify(value, null, 2);
    expect(readRawJson(JSON.stringify(value)).formatted).toBe(expected);
    expect(readRawJson(` ${expected}\r\n\t`).formatted).toBe(expected);
  });

  it('names the places as the server does', () => {
    const text = '{"servers": {"my server": {"tools": [{"match": "x"}, {"match": "y"}]}, "a-b_1": {}}}';
    const { places } = readRawJson(text);
    expect([...places.keys()].sort()).toEqual([
      'servers',
      'servers.a-b_1',
      'servers["my server"]',
      'servers["my server"].tools',
      'servers["my server"].tools[0]',
      'servers["my server"].tools[0].match',
      'servers["my server"].tools[1]',
      'servers["my server"].tools[1].match',
    ]);
    const match = places.get('servers["my server"].tools[1].match')!;
    expect(text.slice(match.start, match.end)).toBe('"match": "y"');
    expect(text.slice(match.valueStart, match.end)).toBe('"y"');
  });

  it.each([
    // The places are the output of strconv.Quote. See TestThePlacesOfNames in internal/api.
    ['a\\"b', 'a\\"b'],
    ['a\\\\b', 'a\\\\b'],
    ['a\\u0007\\u000b\\n\\u0001', 'a\\a\\v\\n\\x01'],
    ['a\x7f\x80b', 'a\\x7f\\u0080b'],
    ['my\u00a0server', 'my\\u00a0server'],
    ['a\u200bb', 'a\\u200bb'],
    ['é 😀 <&>', 'é 😀 <&>'],
    ['\u{e0001}', '\\U000e0001'],
    ['\\ud800', '\ufffd'],
    ['q.tools[0]', 'q.tools[0]'],
  ])('names the key %j as Go does', (key, quoted) => {
    const { places } = readRawJson(`{"servers": {"${key}": 1}}`);
    expect([...places.keys()]).toContain(`servers["${quoted}"]`);
  });

  it('finds the nearest part for a place that the text does not have', () => {
    const { places } = readRawJson('{"a": {"b": 1}, "ab": 2}');
    expect(rangeOfPlace(places, 'a.c')).toBe(places.get('a'));
    expect(rangeOfPlace(places, 'abc')).toBeUndefined();
    expect(rangeOfPlace(places, '')).toBeUndefined();
  });

  it.each([
    ['', '0 A JSON value is missing here'],
    ['{"a": 1,}', '8 Remove the comma before this "}"'],
    ['{"a": 1 "b": 2}', '8 "," or "}" is missing here'],
    ['{"a" 1}', '5 ":" is missing here'],
    ["{'a': 1}", '1 A name in double quotes is missing here'],
    ['[1, 2', '5 "," or "]" is missing here'],
    ['["a]', '1 This text has no closing quote, or a character that needs an escape'],
    ['["a\nb"]', '1 This text has no closing quote, or a character that needs an escape'],
    ['{} , "x": 1', '3 The JSON value ends before this'],
    ['[01]', '2 "," or "]" is missing here'],
    ['version: 1', '0 A JSON value is missing here'],
    ['['.repeat(100_000), '501 This is nested too deep'],
  ])('says where %j stops to be JSON', (text, expected) => {
    expect(syntaxError(text)).toBe(expected);
    expect(() => JSON.parse(text) as unknown).toThrow();
  });
});

describe('lineCounter', () => {
  it('counts from 1', () => {
    expect([0, 1, 2, 3, 4].map(lineCounter('a\nb\n'))).toEqual([1, 1, 2, 2, 3]);
  });
});
