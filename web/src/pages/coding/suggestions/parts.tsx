import { useEffect, useRef, type ReactNode } from 'react';
import type { CodingCheckout, CodingClaim } from '../../../api/coding';
import { Code, Label } from '../kit';
import { WritesInto } from '../work/WritesInto';

/** For what is scrolled to, below the bar. */
export const BELOW_BAR = 'scroll-mt-[calc(var(--top)+12px)]';

/** Beside a title, where it moves nothing. It stays for as long as an agent works. */
export function Updating() {
  return (
    <span title="An agent did something since the last search. The list follows by itself.">
      Updating
    </span>
  );
}

export function Part({ children, title }: { children: ReactNode; title: string }) {
  return (
    <div className="mt-5">
      <Label as="h3">{title}</Label>
      <div className="mt-1.5 max-w-[76ch] leading-[1.5]">{children}</div>
    </div>
  );
}

/** Commands and lines of a file, on their own ground. */
export function Block({ children, className = '' }: { children: ReactNode; className?: string }) {
  return (
    <div
      className={`rounded-[8px] bg-code px-3 py-2.5 font-mono text-xs leading-[1.7] text-fg [overflow-wrap:anywhere] ${className}`}
    >
      {children}
    </div>
  );
}

/** Says that a line goes into a file, because people took it for a change of the tool that it is about. */
export const OneLine = ({ children, file }: { children?: ReactNode; file: string }) => (
  <>
    Add this line to {file}, so that your agent knows it.{children} Nothing else changes.
  </>
);

/** Which copies of the project get a line, when that is not all of them. */
function Reach({ branch, has_worktrees }: CodingCheckout) {
  return (
    <span className="block text-fg-3">
      {branch ? (
        <>
          This folder is on the branch <Code>{branch}</Code>
        </>
      ) : (
        'No branch is open in this folder'
      )}
      , so other {has_worktrees ? 'worktrees' : 'branches'} get the line only after you commit and
      merge it.
    </span>
  );
}

/**
 * A line to add to a file. The path is there when Continua can write it: the name of the project is not enough for
 * somebody who has several copies of it.
 */
export function Change({
  file,
  into: { checkout, file: path, file_is_new } = {},
  text,
}: {
  file: string;
  into?: Pick<CodingClaim, 'checkout' | 'file' | 'file_is_new'>;
  text: string;
}) {
  return (
    <div className="mt-2.5 overflow-hidden rounded-[8px] border border-line font-mono text-xs leading-[1.7] [overflow-wrap:anywhere]">
      <div className="border-b border-line bg-soft px-3 py-1.5 text-fg-2">
        {path ? (
          <span className="font-sans">
            <WritesInto files={[path]} isNew={file_is_new} />
            {checkout ? <Reach {...checkout} /> : null}
          </span>
        ) : (
          file
        )}
      </div>
      <div className="flex gap-3 bg-good px-3 py-2.5 text-fg">
        <span className="select-none text-ok">+</span>
        <span className="min-w-0">{text}</span>
      </div>
    </div>
  );
}

/** Comes into view, once it is there, when a link leads to it. In a list, its whole row does. */
export function Linked({ children, isHere }: { children: ReactNode; isHere: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!isHere) return;
    (box.current?.closest('li') ?? box.current)?.scrollIntoView();
    box.current?.focus({ preventScroll: true });
  }, [isHere]);
  return (
    <div
      ref={box}
      tabIndex={-1}
      className={`empty:hidden ${BELOW_BAR} focus-visible:!outline-none`}
    >
      {children}
    </div>
  );
}
