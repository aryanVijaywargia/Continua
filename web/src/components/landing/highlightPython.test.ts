import { describe, expect, it } from 'vitest';
import { highlightPython } from './highlightPython';

describe('highlightPython', () => {
  it('marks comments, strings, and keywords and keeps every character', () => {
    const source = '# note\nfrom continua import span\nwith span("a#b") as s:  # tail';

    const tokens = highlightPython(source);

    expect(tokens.map((token) => token.text).join('')).toBe(source);
    expect(tokens.filter((token) => token.kind !== 'plain')).toEqual([
      { kind: 'comment', text: '# note' },
      { kind: 'keyword', text: 'from' },
      { kind: 'keyword', text: 'import' },
      { kind: 'keyword', text: 'with' },
      { kind: 'string', text: '"a#b"' },
      { kind: 'keyword', text: 'as' },
      { kind: 'comment', text: '# tail' },
    ]);
  });

  it('does not mark keywords inside longer names', () => {
    expect(highlightPython('index = format_input')).toEqual([
      { kind: 'plain', text: 'index = format_input' },
    ]);
  });
});
