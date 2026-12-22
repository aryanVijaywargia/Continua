import { describe, expect, it } from 'vitest';
import { argumentDiff } from './argumentDiff';

describe('argumentDiff', () => {
  it('finds no change in equal arguments', () => {
    expect(argumentDiff({ a: [1, { b: 'x' }] }, { a: [1, { b: 'x' }] })).toEqual([]);
  });

  it('names each changed, added, and missing path, in document order', () => {
    expect(
      argumentDiff(
        { repo: 'acme/app', title: 'Fix it now', labels: ['bug', 'p1'], 'x-id': 7 },
        { repo: 'acme/app', title: 'Fix it', labels: ['bug'], body: 'old' }
      )
    ).toEqual([
      { path: '$.title', call: 'Fix it now', recorded: 'Fix it' },
      { path: '$.labels[1]', call: 'p1' },
      { path: '$["x-id"]', call: 7 },
      { path: '$.body', recorded: 'old' },
    ]);
  });

  it('compares values of different types as a whole', () => {
    expect(argumentDiff({ n: { a: 1 } }, { n: [1] })).toEqual([
      { path: '$.n', call: { a: 1 }, recorded: [1] },
    ]);
    const deep = (value: string): unknown => JSON.parse('['.repeat(5_000) + value + ']'.repeat(5_000));
    expect(argumentDiff(deep('1'), deep('1'))).toEqual([]);
    expect(argumentDiff(deep('1'), deep('2'))).toHaveLength(1);
    expect(argumentDiff('a', null)).toEqual([{ path: '$', call: 'a', recorded: null }]);
  });
});
