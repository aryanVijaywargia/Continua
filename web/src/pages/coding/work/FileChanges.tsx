import { useMemo, useState } from 'react';
import { ChevronRight } from 'lucide-react';
import type { CodingRepairFile } from '../../../api/coding';
import { diffLines, type DiffLine } from '../../../utils/diffLines';

/** So many lines around a change show where it is, for a file that stands alone. */
const AROUND = 2;
/** A change of so few lines is in view without a click. */
const SHORT = 4;

/** The changed files, each with what goes and what comes. A single one is open at once. */
export function FileChanges({
  files,
  left = [],
  onLeave,
}: {
  files: readonly CodingRepairFile[];
  /** The skills that the person leaves out. */
  left?: readonly string[];
  onLeave?: (skill: string) => void;
}) {
  return (
    <ul className="m-0 mt-3 list-none divide-y divide-line overflow-hidden rounded-[8px] border border-line bg-panel p-0">
      {files.map((file, index) => (
        <FileChange
          key={file.path}
          file={file}
          isFirstOfSkill={files.findIndex(({ skill }) => skill === file.skill) === index}
          isLeft={left.includes(file.skill)}
          onLeave={onLeave}
          isAlone={files.length === 1}
        />
      ))}
    </ul>
  );
}

function FileChange({
  file: { after, before, path, skill },
  isFirstOfSkill,
  isLeft,
  isAlone,
  onLeave,
}: {
  file: CodingRepairFile;
  isFirstOfSkill: boolean;
  isLeft: boolean;
  isAlone: boolean;
  onLeave?: (skill: string) => void;
}) {
  const lines = useMemo(
    () =>
      before === undefined
        ? after.split('\n').map((text): DiffLine => ({ kind: 'added', text }))
        : diffLines(before, after),
    [after, before]
  );
  const count = (kind: DiffLine['kind']) => lines.filter((line) => line.kind === kind).length;
  const [isOpen, setIsOpen] = useState(() => isAlone || count('added') + count('removed') <= SHORT);
  return (
    <li>
      <div className="flex items-center gap-2 px-2.5">
        {onLeave ? (
          <input
            type="checkbox"
            aria-label={`Save the repair of ${skill}`}
            checked={!isLeft}
            onChange={() => onLeave(skill)}
            className={`h-4 w-4 shrink-0 accent-[var(--fg)] ${isFirstOfSkill ? '' : 'invisible'}`}
          />
        ) : null}
        <button
          type="button"
          aria-expanded={isOpen}
          onClick={() => setIsOpen(!isOpen)}
          className={`flex min-h-[34px] min-w-0 flex-1 items-center gap-2 text-left font-mono text-xs max-md:min-h-[44px] ${isLeft ? 'text-fg-3 line-through' : 'text-fg-2 hover:text-fg'}`}
        >
          <ChevronRight
            aria-hidden="true"
            className={`h-3.5 w-3.5 shrink-0 text-fg-3 ${isOpen ? 'rotate-90' : ''}`}
          />
          <span className="min-w-0 flex-1 py-1 [overflow-wrap:anywhere]">{path}</span>
          <span className="shrink-0 text-ok">+{count('added')}</span>
          {count('removed') > 0 ? (
            <span className="shrink-0 text-err">-{count('removed')}</span>
          ) : null}
        </button>
      </div>
      {isOpen ? (
        <div className="overflow-x-auto border-t border-line bg-code py-1.5 font-mono text-xs leading-[1.7]">
          {partsOf(lines, isAlone ? AROUND : 0).map((part, index) => (
            <div key={index} className="border-line [&+&]:mt-1.5 [&+&]:border-t [&+&]:pt-1.5">
              {part.map(({ kind, text }, line) => (
                <div
                  key={line}
                  className={`flex gap-2.5 px-3 ${kind === 'added' ? 'bg-good' : kind === 'removed' ? 'bg-err-bg' : 'text-fg-3'}`}
                >
                  <span
                    className={`w-2 shrink-0 select-none ${kind === 'added' ? 'text-ok' : 'text-err'}`}
                  >
                    {kind === 'added' ? '+' : kind === 'removed' ? '-' : ''}
                  </span>
                  <span className="min-w-0 whitespace-pre-wrap [overflow-wrap:anywhere]">
                    {text}
                  </span>
                </div>
              ))}
            </div>
          ))}
        </div>
      ) : null}
    </li>
  );
}

/** The changed lines with a few around them, without the rest of the file. */
function partsOf(lines: readonly DiffLine[], around: number): DiffLine[][] {
  const parts: DiffLine[][] = [];
  let last = -2;
  lines.forEach((line, index) => {
    const isNear = lines
      .slice(Math.max(0, index - around), index + around + 1)
      .some(({ kind }) => kind !== 'same');
    if (!isNear) return;
    if (index !== last + 1) parts.push([]);
    parts.at(-1)!.push(line);
    last = index;
  });
  return parts;
}
