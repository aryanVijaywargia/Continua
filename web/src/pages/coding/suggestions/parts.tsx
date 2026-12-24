import type { ReactNode } from 'react';
import { Label } from '../kit';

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

/** A line to add to a file. */
export function Change({ file, text }: { file: string; text: string }) {
  return (
    <div className="mt-2.5 overflow-hidden rounded-[8px] border border-line font-mono text-xs leading-[1.7] [overflow-wrap:anywhere]">
      <div className="border-b border-line bg-soft px-3 py-1.5 text-fg-2">{file}</div>
      <div className="flex gap-3 bg-good px-3 py-2.5 text-fg">
        <span className="select-none text-ok">+</span>
        <span className="min-w-0">{text}</span>
      </div>
    </div>
  );
}
