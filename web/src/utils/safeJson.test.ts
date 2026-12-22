import { describe, expect, it } from 'vitest';
import { compactJson, indentedJson } from './safeJson';

describe('safeJson', () => {
  it('writes a value that is nested too deep for JSON.stringify', () => {
    const inner = '{"a":[1,"\\"x\\"",null,{},[]],"b c":true,"d":';
    const text = `${inner.repeat(9_000)}0${'}'.repeat(9_000)}`;
    expect(compactJson(JSON.parse(text))).toBe(text);
    expect(indentedJson(JSON.parse(text))).toBe(text);
  });

  it('does not loop on a cycle', () => {
    const cycle: Record<string, unknown> = {};
    cycle.self = cycle;
    expect(compactJson(cycle)).toBe('[object Object]');
  });
});
