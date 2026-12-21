import { describe, expect, it } from 'vitest';
import { followText } from './followText';

/** The text at the place in after where the part of before is now. */
function follow(before: string, after: string, part: string, isListObject: boolean, from = 0) {
  const start = before.indexOf(part, from);
  const found = followText(before, after)(start, { start, end: start + part.length }, isListObject);
  return found === undefined ? undefined : after.slice(found);
}

describe('followText', () => {
  it('ignores spaces between the words, and not the ones in a string', () => {
    expect(follow('{"a": [1, 2]}', '{\n"a" : [ 1,2 ]\n}', '"a": [1, 2]', false)).toBe('"a" : [ 1,2 ]\n}');
    expect(follow('{"a": "b c"}', '{"a": "bc"}', '"a": "b c"', false)).toBeUndefined();
  });

  it('follows an object of a list that moved, with an offset inside it', () => {
    const before = '[{"a": 1}, {"b": 2}]';
    const start = before.indexOf('{"b"');
    const found = followText(before, '[{"b": 2}, {"a": 1}]')(
      before.indexOf('"b"'),
      { start, end: start + 8 },
      true
    );
    expect(found).toBe(2);
  });

  it('does not take another part with the same text', () => {
    // The part came again elsewhere, so the start and the end of the text do not agree.
    expect(follow('[1, 1]', '[1, 1, 1]', '1', false)).toBeUndefined();
    expect(follow('[{"a": 1}]', '[{"a": 1}, {"a": 1}]', '{"a": 1}', true)).toBeUndefined();
    expect(follow('{"x": {"a": 1}}', '{"y": 0, "z": {"a": 1}}', '"x": {"a": 1}', false)).toBeUndefined();
  });

  it('reads a text that is not complete JSON', () => {
    const rule = '{"a": 1}';
    expect(follow(`[${rule}, {"b": 2}]`, `[${rule}, {"b": "x\n}]`, rule, true)).toBe(
      `${rule}, {"b": "x\n}]`
    );
  });
});
