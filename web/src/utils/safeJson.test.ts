import { describe, expect, it } from 'vitest';
import { compactJson, indentedJson } from './safeJson';

describe('safeJson', () => {
  it('writes a value that is nested too deep for JSON.stringify', () => {
    const inner = '{"a":[1,"\\"x\\"",null,{},[]],"b c":true,"d":';
    const text = `${inner.repeat(9_000)}0${'}'.repeat(9_000)}`;
    expect(compactJson(JSON.parse(text))).toBe(text);
    expect(indentedJson(JSON.parse(text))).toBe(text);
  });

  it('indents only a value with few levels', () => {
    const nested = (levels: number) => JSON.parse(`${'['.repeat(levels)}${']'.repeat(levels)}`);
    expect(indentedJson({ a: [1] })).toBe('{\n  "a": [\n    1\n  ]\n}');
    expect(indentedJson(nested(3_000))).toBe('['.repeat(3_000) + ']'.repeat(3_000));
  });

  it('leaves out a property without a value, like JSON.stringify', () => {
    const deep = JSON.parse('['.repeat(20_000) + ']'.repeat(20_000));
    expect(compactJson({ none: undefined, deep, last: undefined })).toBe(
      `{"deep":${'['.repeat(20_000)}${']'.repeat(20_000)}}`
    );
  });

  it('keeps the digits of large integers, also in a deep value', () => {
    const id = 9007199254740993n;
    expect(compactJson({ id })).toBe('{"id":9007199254740993}');
    expect(indentedJson({ id })).toBe('{\n  "id": 9007199254740993\n}');
    const deep = JSON.parse('['.repeat(20_000) + ']'.repeat(20_000));
    expect(compactJson([id, deep])).toBe(
      `[9007199254740993,${'['.repeat(20_000)}${']'.repeat(20_000)}]`
    );
  });

  it('does not loop on a cycle', () => {
    const cycle: Record<string, unknown> = {};
    cycle.self = cycle;
    expect(compactJson(cycle)).toBe('[object Object]');
    expect(indentedJson(cycle)).toBe('[object Object]');
  });
});
