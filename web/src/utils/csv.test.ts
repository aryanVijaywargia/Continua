import { describe, expect, it } from 'vitest';
import { toCsv } from './csv';

describe('toCsv', () => {
  it('quotes every field and doubles the quotes in it', () => {
    expect(toCsv([['Name', 'ID'], ['a "b", c\nd', 'x']])).toBe(
      '"Name","ID"\r\n"a ""b"", c\nd","x"\r\n'
    );
  });

  it.each(['=1+1', '+1', '-1', '@SUM(A1)', '\t=1', '\r=1', '\n=1', '＝1+1'])(
    'keeps %j from running as a formula',
    (value) => {
      expect(toCsv([[value]])).toBe(`"'${value}"\r\n`);
    }
  );

  it('leaves other text as it is', () => {
    expect(toCsv([['a=b', "it's", '']])).toBe('"a=b","it\'s",""\r\n');
  });
});
