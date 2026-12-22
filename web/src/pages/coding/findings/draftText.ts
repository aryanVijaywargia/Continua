/** The text of a draft as the user takes it away. */

import type { CodingDraft, CodingDraftKind } from '../../../api/coding';

/** The words that the server puts where the history says nothing. */
export const FILL_IN = 'FILL IN';

type DraftFiles = CodingDraft['files'];

/** The name in the first lines of a SKILL.md. */
export const skillName = (text: string): string | undefined =>
  /^name:[ \t]*([a-z0-9-]+)[ \t]*$/m.exec(text)?.[1];

/** The folder of a skill has the name that the file gives it. */
export function skillFolder(folder: string, text: string): string {
  const name = skillName(text);
  return name ? folder.replace(/[^/]+$/, name) : folder;
}

/**
 * Shell commands that write the files, but never over a folder that is there. The quoted end mark
 * keeps the shell out of the text.
 */
export function folderScript(folder: string, files: DraftFiles): string {
  const folders = [
    ...new Set(files.map(({ path }) => `${folder}/${path}`.replace(/\/[^/]+$/, ''))),
  ];
  let end = 'END_OF_FILE';
  while (files.some(({ text }) => text.split('\n').includes(end))) end += '_';
  return [
    `if [ -e ${folder} ]; then`,
    `echo "${folder} is there already. Nothing was changed."`,
    'else',
    `mkdir -p ${folders.join(' ')}`,
    ...files.map(
      ({ path, text }) => `cat > ${folder}/${path} <<'${end}'\n${text.trimEnd()}\n${end}`
    ),
    'fi',
    '',
  ].join('\n');
}

export function improvePrompt(kind: CodingDraftKind, folder: string, files: DraftFiles): string {
  return [
    kind === 'skill'
      ? 'Improve this draft of a skill for this repository. Keep it short, and check each command before you keep it.'
      : `Improve this draft of an eval for this repository. Fill in each “${FILL_IN}”. Check that tests/test.sh fails before the task is done and passes after it.`,
    `Ask me before you save it in ${folder}.`,
    ...files.map(({ path, text }) => `<file path="${path}">\n${text.trimEnd()}\n</file>`),
    '',
  ].join('\n\n');
}
