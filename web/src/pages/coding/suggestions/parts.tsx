import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { Label, MAIN_ACTION } from '../kit';
import { PATHS } from '../words';
import { projectOf, WHOLE_SETUP, type Suggestion } from './useSuggestions';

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

/** A line to add to a file. */
export function Change({ file, text }: { file: string; text: string }) {
  return (
    <Block className="mt-3">
      <div className="text-fg-3">{file}</div>+ {text}
    </Block>
  );
}

const TYPES: Partial<Record<Suggestion['claim']['kind'], string>> = {
  unmarked_failures: 'Problem',
  worked_instead: 'Problem',
  said_passed: 'Problem',
  long_sessions: 'Cost',
  repeated: 'Repeated work',
  unused_extension: 'Clean up',
};

/** What a suggestion is, and whether it is about one project or all that the agents share. */
export function TypeAndPlace({ suggestion: { claim } }: { suggestion: Suggestion }) {
  return (
    <span className="block text-xs text-fg-3">
      {TYPES[claim.kind] ?? 'Worth a look'} · <span>{projectOf(claim)?.name ?? WHOLE_SETUP}</span>
    </span>
  );
}

/** To the page that switches off what no session used, with one yes. */
export function ToCleanUp() {
  return (
    <Link to={PATHS.cleanUp} className={MAIN_ACTION}>
      Choose what to switch off
    </Link>
  );
}
