import { describe, expect, it } from 'vitest';
import { diffLines, followLines } from './diffLines';

function diff(before: string, after: string): string[] {
  const signs = { same: ' ', removed: '-', added: '+' };
  return diffLines(before, after).map(({ kind, text }) => signs[kind] + text);
}

describe('diffLines', () => {
  it('keeps the lines that both texts have between two changes', () => {
    expect(diff('a\nb\nc\nd\ne', 'a\nB\nc\nd\nx\ne')).toEqual([
      ' a',
      '-b',
      '+B',
      ' c',
      ' d',
      '+x',
      ' e',
    ]);
    expect(diff('a', 'a')).toEqual([' a']);
    expect(diff('a\na', 'a')).toEqual([' a', '-a']);
  });

  it('shows a very large change as a whole', () => {
    const before = Array.from({ length: 1001 }, (_, index) => `a${index}`);
    const after = [...before].reverse();
    const kinds = diffLines(before.join('\n'), after.join('\n')).map(({ kind }) => kind);
    expect(kinds.indexOf('added')).toBe(1001);
  });
});

describe('followLines', () => {
  it('gives the new number of each line that did not change', () => {
    expect([...followLines('a\nb\nc\nd', 'x\na\nB\nc\nd')]).toEqual([
      [1, 2],
      [3, 4],
      [4, 5],
    ]);
  });
});
