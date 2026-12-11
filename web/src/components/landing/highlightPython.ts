export interface PythonToken {
  kind: 'comment' | 'string' | 'keyword' | 'plain';
  text: string;
}

const PYTHON_TOKEN =
  /(#.*)|("[^"\n]*")|\b(as|def|except|for|from|if|import|in|raise|return|try|with)\b/g;

/** Splits a short Python sample into comment, string, keyword, and plain runs. */
export function highlightPython(source: string): PythonToken[] {
  const tokens: PythonToken[] = [];
  let end = 0;

  for (const match of source.matchAll(PYTHON_TOKEN)) {
    const start = match.index ?? 0;
    if (start > end) {
      tokens.push({ kind: 'plain', text: source.slice(end, start) });
    }
    tokens.push({
      kind: match[1] ? 'comment' : match[2] ? 'string' : 'keyword',
      text: match[0],
    });
    end = start + match[0].length;
  }

  if (end < source.length) {
    tokens.push({ kind: 'plain', text: source.slice(end) });
  }

  return tokens;
}
