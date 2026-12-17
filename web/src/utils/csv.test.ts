import { describe, expect, it } from 'vitest';
import { toCsv } from './csv';

describe('toCsv', () => {
  it('starts with a byte order mark, quotes every field and doubles the quotes in it', () => {
    expect(toCsv([['Name', 'ID'], ['a "b", c\nd', 'x']])).toBe(
      '\uFEFF"Name","ID"\r\n"a ""b"", c\nd","x"\r\n'
    );
  });

  it.each([
    '=1+1',
    '+1',
    '-1',
    '@SUM(A1)',
    '\tx',
    '\rx',
    '\nx',
    '＝1+1',
    '﹦1+1',
    '﹢1',
    '﹣1',
    '﹫SUM(A1)',
    '  =1+1',
    '\u00A0=1+1',
    '\u200B\uFEFF =1+1',
  ])('keeps %j from running as a formula', (value) => {
    expect(toCsv([[value]])).toBe(`\uFEFF"'${value}"\r\n`);
  });

  it('leaves other text as it is', () => {
    expect(toCsv([['a=b', "it's", ' x', '']])).toBe('\uFEFF"a=b","it\'s"," x",""\r\n');
  });
});
