import { Lexer, Marked, type Token, type TokensList } from 'marked';

/**
 * A citation in the form that the server writes after its check (cite.go). Its id
 * can hold brackets, and the end of an unverified one can be missing. Other text in
 * double brackets, such as a nested array, is no citation.
 */
const CITATION =
  /^\[\[(?:((?:trace|span|session|run):(?:\[[^[\]\n]*\]|(?!\]\])[^[\n])*)\]\]|unverified:(?:((?:\[[^[\]\n]*\]|(?!\]\])[^[\n])*)\]\]|([^\s[\]]*)))/;

const { defaults } = new Marked({
  extensions: [
    {
      name: 'citation',
      level: 'inline',
      start: (source) => source.indexOf('[['),
      tokenizer: (source) => {
        const match = CITATION.exec(source);
        return match
          ? { type: 'citation', raw: match[0], verified: match[1], name: match[2] ?? match[3] }
          : undefined;
      },
    },
  ],
});

/** How deep quotes, lists and emphasis can nest. Deeper text stays as it is. */
const MAX_DEPTH = 12;

/**
 * The longest paragraph, in characters, with inline Markdown. The time of the
 * lexer grows with the square of it. A longer one stays as it is.
 */
const MAX_INLINE_LENGTH = 2_000;

/** A lexer whose time and stack have a limit, because the text can be hostile. */
class BoundedLexer extends Lexer {
  private depth = 0;

  override blockTokens(source: string, tokens?: Token[], clipped?: boolean): Token[];
  override blockTokens(source: string, tokens?: TokensList, clipped?: boolean): TokensList;
  override blockTokens(source: string, tokens: Token[] = [], clipped?: boolean): Token[] {
    return this.nest(source, tokens, () => super.blockTokens(source, tokens, clipped));
  }

  override inlineTokens(source: string, tokens: Token[] = []): Token[] {
    if (source.length > MAX_INLINE_LENGTH) {
      return plain(source, tokens);
    }
    return this.nest(source, tokens, () => super.inlineTokens(source, tokens));
  }

  private nest(source: string, tokens: Token[], lex: () => Token[]): Token[] {
    if (this.depth === MAX_DEPTH) {
      return plain(source, tokens);
    }
    this.depth += 1;
    const result = lex();
    this.depth -= 1;
    return result;
  }
}

function plain(source: string, tokens: Token[]): Token[] {
  tokens.push({ type: 'text', raw: source, text: withoutMarks(source) });
  return tokens;
}

export function parseMarkdown(text: string): Token[] {
  return new BoundedLexer(defaults).lex(text);
}

/** The text as the model wrote it, without the marks of the server's citation check. */
export function withoutMarks(text: string): string {
  return text.replaceAll('[[unverified:', '[[');
}
