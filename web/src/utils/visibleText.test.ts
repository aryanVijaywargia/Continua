import { describe, expect, it } from 'vitest';
import { visibleText } from './visibleText';

describe('visibleText', () => {
  it.each([
    ['rm -rf \u202e/tmp/safe\u202c', 'rm -rf \\u202e/tmp/safe\\u202c'],
    ['a\u200bb\ufeff\u001b[31m', 'a\\u200bb\\ufeff\\u001b[31m'],
    ['tag \u{e0041}', 'tag \\u{e0041}'],
  ])('escapes the characters of %j that do not show', (text, shown) => {
    expect(visibleText(text)).toBe(shown);
  });

  it('leaves text that shows as it is', () => {
    const text = 'two\n\tlines, \u05e9\u05dc\u05d5\u05dd, \u{1f469}\u200d\u{1f4bb}';
    expect(visibleText(text)).toBe(text);
  });
});
