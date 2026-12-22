import { describe, expect, it } from 'vitest';
import { parseExactJson, stringifyExactJson } from './exactJson';

describe('exact JSON', () => {
  it('keeps the digits of the integers that a number cannot hold', () => {
    const text = '{"id":9007199254740993,"list":[-12345678901234567890,7],"text":"9007199254740993"}';

    const value = parseExactJson(text);

    expect(value).toEqual({
      id: 9007199254740993n,
      list: [-12345678901234567890n, 7],
      text: '9007199254740993',
    });
    expect(stringifyExactJson(value)).toBe(text);
    expect(stringifyExactJson(parseExactJson('9007199254740993'), 2)).toBe('9007199254740993');
  });

  it('reads and writes any other JSON as JSON.parse and JSON.stringify do', () => {
    for (const text of [
      '{"a":[1,-2.5,1e3,1E+400,0.1,true,null],"b":{},"c":"\\"9007199254740993\\\\"}',
      '"a \\"quoted\\" 9007199254740993"',
      '9007199254740991',
      'null',
    ]) {
      expect(parseExactJson(text)).toEqual(JSON.parse(text));
      expect(stringifyExactJson(parseExactJson(text), 2)).toBe(
        JSON.stringify(JSON.parse(text), null, 2)
      );
    }
    expect(stringifyExactJson(undefined)).toBe('');
  });

  it('refuses text that is not JSON', () => {
    for (const text of ['', '{"a":09007199254740993}', '[9007199254740993', '{a:1}']) {
      expect(() => parseExactJson(text)).toThrow(SyntaxError);
    }
  });

  it('reads a value of 8 MiB', () => {
    for (const part of ['\\n', '\\"', '\\\\', 'x']) {
      const long = part.repeat(8_000_000 / part.length);
      expect(parseExactJson(`{"text":"${long}","id":9007199254740993}`)).toMatchObject({
        id: 9007199254740993n,
      });
    }
  });

  it('reads a value that is too deep for the stack', () => {
    const text = `[9007199254740993,${'['.repeat(20_000)}${']'.repeat(20_000)}]`;
    expect(parseExactJson(text)).toHaveLength(2);
  });
});
