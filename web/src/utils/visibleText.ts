// The characters that do not show, or that change the order in which others show. A line break and a
// tab show, and U+200C and U+200D are a part of the text of some languages and of emoji.
const HIDDEN = /(?![\n\r\t\u200c\u200d])[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/gu;

/**
 * Text with an escape for each character that does not show. With U+202E in them, the arguments of
 * a call could look like those of another call.
 */
export function visibleText(text: string): string {
  return text.replace(HIDDEN, (char) => {
    const code = char.codePointAt(0)!.toString(16);
    return code.length > 4 ? `\\u{${code}}` : `\\u${code.padStart(4, '0')}`;
  });
}
