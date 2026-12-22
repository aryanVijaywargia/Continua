/** The parts that the coding agents pages are built from, with the sizes of the design. */

import type { ButtonHTMLAttributes, ReactNode } from 'react';
import { ArrowLeft } from 'lucide-react';
import { Link, type To } from 'react-router-dom';
import { sentenceParts } from './words';

const ACTION =
  'inline-flex min-h-[36px] items-center justify-center gap-2 whitespace-nowrap rounded-[7px] border px-[13px] py-1.5 text-sm font-semibold max-md:min-h-[40px] disabled:cursor-not-allowed disabled:opacity-50';
/** The one thing that a part of a page asks for. */
export const MAIN_ACTION = `${ACTION} border-transparent bg-fg text-ground hover:opacity-90`;
export const SECOND_ACTION = `${ACTION} border-line-strong bg-ground text-fg hover:border-fg-3`;
export const QUIET_ACTION =
  'inline-flex min-h-[36px] items-center whitespace-nowrap rounded-[5px] px-1 text-sm font-semibold text-accent hover:underline max-md:min-h-[40px]';
export const TEXT_LINK = 'font-semibold text-accent hover:underline';

export function Action({
  busy = false,
  className = '',
  main = false,
  onClick,
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  /** Takes no clicks for now, but keeps the focus, which a disabled button loses. */
  busy?: boolean;
  main?: boolean;
}) {
  return (
    <button
      type="button"
      {...props}
      aria-disabled={busy || undefined}
      onClick={busy ? (event) => event.preventDefault() : onClick}
      className={`${main ? MAIN_ACTION : SECOND_ACTION} aria-disabled:cursor-not-allowed aria-disabled:opacity-50 ${className}`}
    />
  );
}

/** The space around a page, and how wide its text and tables get. */
export const PAGE = 'w-full max-w-[1180px] px-4 pb-14 pt-5 md:px-8 md:pb-[72px] md:pt-7';

/** Marks what is not built yet, so nobody takes it for something that works. */
export function Planned({ children = 'Planned' }: { children?: ReactNode }) {
  return (
    <span className="inline-block whitespace-nowrap rounded-[5px] border border-dashed border-fg-3 px-[7px] py-px align-[1px] text-xs font-semibold normal-case tracking-[0.01em] text-fg-3">
      {children}
    </span>
  );
}

/** Something that the person will be able to do here later. It takes no click. */
export function PlannedAction({ children }: { children: ReactNode }) {
  return (
    <span className="inline-flex min-h-[36px] items-center gap-2 whitespace-nowrap rounded-[7px] border border-dashed border-line-strong px-[13px] py-1 text-sm font-semibold text-fg-3 max-md:min-h-[40px]">
      {children} <Planned />
    </span>
  );
}

export function PageTitle({ children, lead }: { children: ReactNode; lead?: ReactNode }) {
  return (
    <header>
      <h1 className="m-0 text-[28px] font-extrabold leading-[1.15] tracking-[-0.015em] text-fg">
        {children}
      </h1>
      {lead ? <p className="m-0 mt-1.5 max-w-[68ch] leading-[1.5] text-fg-2">{lead}</p> : null}
    </header>
  );
}

export function SectionTitle({ children, id }: { children: ReactNode; id?: string }) {
  return (
    <h2 id={id} className="m-0 text-base font-bold leading-[1.3] text-fg">
      {children}
    </h2>
  );
}

/** A small title in capitals, over a part that needs no large one. */
export function Label({
  as: Tag = 'h2',
  children,
  className = '',
}: {
  as?: 'div' | 'h2' | 'h3';
  children: ReactNode;
  className?: string;
}) {
  return (
    <Tag className={`m-0 text-xs font-bold uppercase tracking-[0.06em] text-fg-3 ${className}`}>
      {children}
    </Tag>
  );
}

const CHIP_TONES = {
  plain: 'bg-soft text-fg-2',
  accent: 'bg-accent-bg text-accent',
  bad: 'bg-err-bg text-err',
  look: 'bg-warn-bg text-warn',
  good: 'bg-good text-ok',
} as const;
export type ChipTone = keyof typeof CHIP_TONES;

export function Chip({ children, tone = 'plain' }: { children: ReactNode; tone?: ChipTone }) {
  return (
    <span
      className={`inline-block rounded-[5px] px-2 py-0.5 text-[12.5px] font-semibold leading-[1.4] ${CHIP_TONES[tone]}`}
    >
      {children}
    </span>
  );
}

export function Code({ children }: { children: string }) {
  return <code className="break-words font-mono text-[0.92em] text-fg">{children}</code>;
}

/** A sentence of the server, with its commands as code. */
export function Sentence({ children }: { children: string }) {
  return sentenceParts(children).map(({ isCommand, text }, index) =>
    isCommand ? <Code key={index}>{text}</Code> : text
  );
}

/** One of a few choices, all in view. */
export function Segmented<T extends string>({
  label,
  onChange,
  options,
  value,
}: {
  label: string;
  onChange: (value: T) => void;
  options: ReadonlyArray<{ value: T; label: ReactNode }>;
  value: T;
}) {
  return (
    <div
      role="group"
      aria-label={label}
      className="inline-flex max-w-full flex-wrap gap-0.5 rounded-[9px] border border-line bg-soft p-[3px]"
    >
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          aria-pressed={option.value === value}
          onClick={() => onChange(option.value)}
          className={`min-h-[30px] whitespace-nowrap rounded-[6px] border px-3 text-[13px] font-semibold max-md:min-h-[38px] ${
            option.value === value
              ? 'border-line-strong bg-raised text-fg'
              : 'border-transparent text-fg-2 hover:text-fg'
          }`}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}

export function Switch({
  label,
  on,
  onChange,
}: {
  label: string;
  on: boolean;
  onChange: (on: boolean) => void;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={on}
      aria-label={label}
      onClick={() => onChange(!on)}
      className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors after:absolute after:-inset-2.5 after:content-[''] ${
        on ? 'border-accent bg-accent' : 'border-line-strong bg-raised'
      }`}
    >
      <span
        aria-hidden="true"
        className={`h-3.5 w-3.5 rounded-full transition-transform ${
          on ? 'translate-x-[18px] bg-accent-on' : 'translate-x-0.5 bg-fg-3'
        }`}
      />
    </button>
  );
}

export function BackLink({
  children,
  state,
  to,
}: {
  children: ReactNode;
  state?: unknown;
  to: To;
}) {
  return (
    <Link to={to} state={state} className={`inline-flex items-center gap-1.5 ${TEXT_LINK}`}>
      <ArrowLeft aria-hidden="true" className="h-4 w-4" />
      {children}
    </Link>
  );
}

/** What could not be done, at the place of the content that is missing. */
export function LoadError({
  error,
  onRetry,
  retrying,
  title,
}: {
  error: Error;
  onRetry: () => void;
  retrying?: boolean;
  title: string;
}) {
  return (
    <div
      role="alert"
      className="my-5 max-w-[720px] rounded-[10px] border border-line-strong px-5 py-4 shadow-[inset_4px_0_0_var(--alarm)]"
    >
      <p className="m-0 font-bold">{title}</p>
      {/* The browser gives this error when nothing answers. */}
      {error instanceof TypeError ? (
        <p className="m-0 mt-1 text-fg-2">
          Continua does not answer. If it is not running, start it with <Code>continua</Code>.
        </p>
      ) : (
        <p className="m-0 mt-1 font-mono text-[12.5px] text-fg-2">{error.message}</p>
      )}
      <Action busy={retrying} className="mt-3" onClick={onRetry}>
        Try again
      </Action>
    </div>
  );
}

/** Holds the place of content while it loads. */
export function Waiting({ className = '' }: { className?: string }) {
  return <div aria-hidden="true" className={`shown-late rounded-[10px] bg-soft ${className}`} />;
}

export function WaitingRows({ rows = 5 }: { rows?: number }) {
  return (
    <div className="mt-4 space-y-2" aria-hidden="true">
      {Array.from({ length: rows }, (_, index) => (
        <Waiting key={index} className="h-9" />
      ))}
    </div>
  );
}

/** The cells of a table. On a phone, a table with many columns uses `StackedRow` instead. */
export const TH =
  'whitespace-nowrap border-b border-line-strong px-2.5 py-2 text-left text-[12.5px] font-semibold text-fg-3 first:pl-0 last:pr-0';
export const TD = 'border-b border-line p-2.5 align-top first:pl-0 last:pr-0';
export const NUMBER = 'text-right tabular-nums whitespace-nowrap';

/** A thin bar for a part of the largest value in a table. */
export function Bar({ share, tone = 'bg-block' }: { share: number; tone?: string }) {
  return (
    <span aria-hidden="true" className="block h-[7px] w-full">
      <span
        className={`block h-full min-w-[2px] rounded-[3px] ${tone}`}
        style={{ width: `${Math.min(1, share) * 100}%` }}
      />
    </span>
  );
}
