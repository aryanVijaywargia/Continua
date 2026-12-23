import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { Label, MAIN_ACTION } from '../kit';
import { PATHS } from '../words';
import { typeOf, TYPES, type SuggestionType } from './types';
import { placeOf, type Suggestion } from './useSuggestions';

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
    <div className="mt-2.5 overflow-hidden rounded-[8px] border border-line font-mono text-xs leading-[1.7] [overflow-wrap:anywhere]">
      <div className="border-b border-line bg-soft px-3 py-1.5 text-fg-2">{file}</div>
      <div className="flex gap-3 bg-good px-3 py-2.5 text-fg">
        <span className="select-none text-ok">+</span>
        <span className="min-w-0">{text}</span>
      </div>
    </div>
  );
}

/** The sign of what a suggestion is. */
export function TypeIcon({ type }: { type: SuggestionType }) {
  const { color, Icon } = TYPES[type];
  return (
    <span
      aria-hidden="true"
      className="flex h-7 w-7 shrink-0 items-center justify-center rounded-[7px]"
      style={{ background: `color-mix(in oklab, ${color} 16%, transparent)`, color }}
    >
      <Icon className="h-3.5 w-3.5" />
    </span>
  );
}

/** What a suggestion is, and whether it is about one project or all that the agents share. */
export function TypeAndPlace({ suggestion }: { suggestion: Suggestion }) {
  return (
    <span className="block text-xs text-fg-3">
      {TYPES[typeOf(suggestion)].name} · <span>{placeOf(suggestion.claim)}</span>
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
