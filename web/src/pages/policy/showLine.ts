/** The height of a line of the policy editor, in pixels. */
export const LINE_HEIGHT = 20;

/** Selects the line, gives the editor the focus, and scrolls to it. */
export function showLine(editor: HTMLTextAreaElement, line: number) {
  const lines = editor.value.split('\n');
  const start = lines.slice(0, line - 1).reduce((length, text) => length + text.length + 1, 0);
  const text = lines[line - 1] ?? '';
  const indent = text.length - text.trimStart().length;
  editor.focus({ preventScroll: true });
  editor.setSelectionRange(start + indent, start + text.length);
  const frame = editor.parentElement!;
  frame.scrollTop = (line - 1) * LINE_HEIGHT - frame.clientHeight / 3;
  editor.scrollLeft = 0;
  const { top, bottom } = frame.getBoundingClientRect();
  if (top < 0 || bottom > window.innerHeight) {
    window.scrollBy({ top: top - 60 });
  }
}
