import type { Token } from 'marked';
import { describe, expect, it } from 'vitest';
import { parseMarkdown } from './markdown';

/** The citation tokens of one paragraph, as verified key or unverified name. */
function citations(text: string): Array<{ verified?: string; name?: string }> {
  const [paragraph] = parseMarkdown(text);
  return ((paragraph as { tokens?: Token[] }).tokens ?? [])
    .filter(({ type }) => type === 'citation')
    .map((token) => {
      const { verified, name } = token as { verified?: string; name?: string };
      return { verified, name };
    });
}

describe('parseMarkdown', () => {
  it.each(['[[1, 2, 3]]', '[[ -f x ]]', '[[Home]]', '[[spanner:1]]', '[[span:a'])(
    'takes %s as text',
    (text) => expect(citations(`See ${text} here`)).toEqual([])
  );

  it.each([
    ['[[span:t/a]]', { verified: 'span:t/a' }],
    ['[[span:t/task[RETRY_2]]]', { verified: 'span:t/task[RETRY_2]' }],
    ['[see [[run:r]]]', { verified: 'run:r' }],
    ['[[unverified:span:t/a]]', { name: 'span:t/a' }],
    ['[[unverified:span:t/tool[0]]]', { name: 'span:t/tool[0]' }],
    ['[[unverified:Span : t/a b]]', { name: 'Span : t/a b' }],
    ['[[unverified:span:t/cut', { name: 'span:t/cut' }],
  ])('reads the citation in %s', (text, citation) =>
    expect(citations(`See ${text}`)).toEqual([citation])
  );

  it('keeps a citation after an unverified one that does not end', () => {
    expect(citations('[[unverified:span:x and [[span:t/a]]')).toEqual([
      { name: 'span:x' },
      { verified: 'span:t/a' },
    ]);
  });

  it.each([
    ['quotes', '>'.repeat(5_000)],
    ['lists', `${'- '.repeat(1_500)}x`],
    ['brackets', '['.repeat(30_000)],
    ['emphasis', '_a*'.repeat(10_000)],
    ['citations', '[[unverified:['.repeat(2_000)],
  ])('reads hostile %s', (_name, text) => {
    expect(
      parseMarkdown(text)
        .map(({ raw }) => raw)
        .join('')
    ).toContain(text.slice(0, 100));
  }, 1_000);
});
