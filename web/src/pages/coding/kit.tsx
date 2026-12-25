/** The parts that the coding agents pages are built from, with the sizes of the design. */

import { useContext, type ButtonHTMLAttributes, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { ArrowLeft } from 'lucide-react';
import { Link, type To } from 'react-router-dom';
import { BarPlaceContext } from './barPlace';
import { sentenceParts } from './words';

const ACTION =
  'inline-flex min-h-[28px] items-center justify-center gap-1.5 whitespace-nowrap rounded-[6px] border px-3 py-1 text-xs font-medium max-md:min-h-[40px] disabled:cursor-not-allowed disabled:opacity-50';
/** The one thing that a part of a page asks for. */
export const MAIN_ACTION = `${ACTION} border-transparent bg-fg text-ground hover:opacity-[.88]`;
export const SECOND_ACTION = `${ACTION} border-line-strong text-fg-2 hover:bg-hover hover:text-fg`;
export const QUIET_ACTION =
  'inline-flex min-h-[28px] items-center gap-1.5 whitespace-nowrap rounded-[6px] px-2 text-xs font-medium text-fg-2 hover:bg-hover hover:text-fg max-md:min-h-[40px]';
export const TEXT_LINK =
  'font-medium text-fg underline decoration-fg-3 underline-offset-[3px] hover:decoration-fg';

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

/** A page has the whole width beside the menu. Only text and forms stay as wide as they read well. */
export const PAGE = 'w-full px-3 pb-10 pt-3 md:px-6 md:pb-12 md:pt-4';

/** The cards of a page or a column, one below the other. */
export const STACK = 'flex min-w-0 flex-col gap-3';
/** The card of the picked one stays in view beside a long list. */
export const PICKED_CARD =
  'min-[1417px]:sticky min-[1417px]:top-[calc(var(--top)+16px)] min-[1417px]:max-h-[calc(100*var(--vh)-var(--top)-32px)] min-[1417px]:overflow-y-auto';
/** A wide column of cards beside a narrow one. */
export const DUO =
  'grid items-start gap-3 min-[1417px]:grid-cols-[minmax(0,1.75fr)_minmax(300px,1fr)] min-[2160px]:grid-cols-[minmax(0,1fr)_600px]';

/** A part of a page on its own surface. */
export function Card({
  children,
  className = '',
  label,
  labelledBy,
}: {
  children: ReactNode;
  className?: string;
  /** Names the part for a screen reader. Not needed with a title in `labelledBy`. */
  label?: string;
  labelledBy?: string;
}) {
  return (
    <section
      aria-label={label}
      aria-labelledby={labelledBy}
      className={`min-w-0 rounded-[10px] border border-line bg-panel px-3 pb-3.5 pt-3 tabular-nums md:px-4 ${className}`}
    >
      {children}
    </section>
  );
}

/** The title of a card, what it is about in a few words, and what changes it. */
export function CardHead({
  children,
  id,
  note,
  title,
}: {
  /** At the end of the line, such as a choice or a link. */
  children?: ReactNode;
  id?: string;
  note?: ReactNode;
  title: ReactNode;
}) {
  return (
    <div className="mb-1.5 flex min-h-[32px] flex-wrap items-center gap-x-2.5 gap-y-1">
      <SectionTitle id={id}>{title}</SectionTitle>
      {note ? <span className="text-xs text-fg-3">{note}</span> : null}
      {children ? (
        <div className="ml-auto flex flex-wrap items-center gap-x-2.5 gap-y-1">{children}</div>
      ) : null}
    </div>
  );
}

/** A small round mark before a word, in the color of what it stands for. */
export function Dot({ color = 'var(--alarm)' }: { color?: string }) {
  return (
    <span
      aria-hidden="true"
      className="inline-block h-[7px] w-[7px] shrink-0 rounded-full"
      style={{ background: color }}
    />
  );
}

/** Marks what is not built yet, so nobody takes it for something that works. */
export function Planned({ children = 'Planned' }: { children?: ReactNode }) {
  return (
    <span className="inline-block whitespace-nowrap rounded-[5px] border border-dashed border-line-strong px-1.5 align-[1px] text-[11px] font-medium leading-[18px] text-fg-3">
      {children}
    </span>
  );
}

/** Something that the person will be able to do here later. It takes no click. */
export function PlannedAction({ children }: { children: ReactNode }) {
  return (
    <span className="inline-flex min-h-[28px] items-center gap-2 whitespace-nowrap rounded-[6px] border border-dashed border-line-strong px-3 py-1 text-xs font-medium text-fg-3 max-md:min-h-[40px]">
      {children} <Planned />
    </span>
  );
}

/** The title of the one thing that a page or a card is about. */
export const HERO =
  'm-0 text-lg font-semibold leading-[1.3] tracking-[-0.01em] text-fg [overflow-wrap:anywhere]';

/** Puts the title of a page, or the way back from it, into the top bar. */
export function InBar({ children }: { children: ReactNode }) {
  const place = useContext(BarPlaceContext);
  return place ? createPortal(children, place) : children;
}

/** The title of a page, and one sentence on what the page is for. */
export function PageTitle({ children, lead }: { children: ReactNode; lead?: ReactNode }) {
  const inBar = useContext(BarPlaceContext) !== null;
  return (
    <>
      <InBar>
        <h1 className={inBar ? 'm-0 min-w-0 text-sm font-semibold text-fg' : HERO}>{children}</h1>
      </InBar>
      {lead ? <p className="m-0 max-w-[76ch] text-fg-3">{lead}</p> : null}
    </>
  );
}

export function SectionTitle({
  as: Tag = 'h2',
  children,
  id,
}: {
  as?: 'h2' | 'h3';
  children: ReactNode;
  id?: string;
}) {
  return (
    <Tag id={id} className="m-0 text-[13px] font-semibold leading-[1.45] text-fg">
      {children}
    </Tag>
  );
}

/** A small title over a part of a card. */
export function Label({
  as: Tag = 'h2',
  children,
  className = '',
}: {
  as?: 'div' | 'h2' | 'h3';
  children: ReactNode;
  className?: string;
}) {
  return <Tag className={`m-0 text-xs font-medium text-fg-3 ${className}`}>{children}</Tag>;
}

const CHIP_TONES = {
  plain: 'bg-sel text-fg',
  accent: 'bg-accent-bg text-accent',
  bad: 'bg-err-bg text-err',
  look: 'bg-warn-bg text-warn',
  good: 'bg-good text-ok',
} as const;
export type ChipTone = keyof typeof CHIP_TONES;

export function Chip({ children, tone = 'plain' }: { children: ReactNode; tone?: ChipTone }) {
  return (
    <span
      className={`inline-block rounded-[5px] px-2 py-0.5 text-xs font-medium leading-[1.4] ${CHIP_TONES[tone]}`}
    >
      {children}
    </span>
  );
}

export function Code({ children }: { children: string }) {
  return <code className="break-words font-mono text-[12px] text-fg">{children}</code>;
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
      className="inline-flex max-w-full flex-wrap gap-0.5 rounded-[8px] bg-soft p-0.5"
    >
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          aria-pressed={option.value === value}
          onClick={() => onChange(option.value)}
          className={`min-h-[26px] whitespace-nowrap rounded-[6px] border px-2.5 text-xs font-medium max-md:min-h-[38px] ${
            option.value === value
              ? 'border-line-strong bg-raised text-fg'
              : 'border-transparent text-fg-3 hover:text-fg'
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
      className={`relative inline-flex h-[18px] w-8 shrink-0 items-center rounded-full transition-colors after:absolute after:-inset-2.5 after:content-[''] ${
        on ? 'bg-block' : 'bg-bar'
      }`}
    >
      <span
        aria-hidden="true"
        className={`h-3.5 w-3.5 rounded-full transition-transform ${
          on ? 'translate-x-4 bg-white' : 'translate-x-0.5 bg-white dark:bg-fg-2'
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
    <Link to={to} state={state} className={`-ml-2 ${QUIET_ACTION}`}>
      <ArrowLeft aria-hidden="true" className="h-3.5 w-3.5" />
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
      className="max-w-[720px] rounded-[10px] border border-err-line bg-panel px-4 py-3.5"
    >
      <p className="m-0 flex items-center gap-2 font-semibold">
        <Dot /> {title}
      </p>
      {/* The browser gives this error when nothing answers. */}
      {error instanceof TypeError ? (
        <p className="m-0 mt-1 text-fg-2">
          Continua does not answer. If it is not running, start it with <Code>continua</Code>.
        </p>
      ) : (
        <p className="m-0 mt-1 font-mono text-xs text-fg-2">{error.message}</p>
      )}
      <Action busy={retrying} className="mt-3" onClick={onRetry}>
        Try again
      </Action>
    </div>
  );
}

/** Holds the place of content while it loads. */
export function Waiting({ className = '' }: { className?: string }) {
  return (
    <div
      aria-hidden="true"
      className={`shown-late rounded-[10px] border border-line bg-panel ${className}`}
    />
  );
}

/** The cells of a table. On a phone, a table with many columns uses `StackedRow` instead. */
export const TH =
  'h-[30px] whitespace-nowrap border-b border-line py-1 pl-0 pr-3.5 text-left text-xs font-medium text-fg-3 last:pr-0';
export const TD =
  'h-9 border-b border-line py-1 pl-0 pr-3.5 align-middle last:pr-0 [tr:last-child>&]:border-b-0';
export const NUMBER = 'text-right tabular-nums whitespace-nowrap';

/** So many letters at the end of a name stay in view, because many names begin with the same words. */
const END = 7;
const PLAIN = /^[\x20-\x7e]+$/;

/**
 * A name in the font with letters of one width, cut in its middle when there is no room. Its element needs a
 * title, and a link also a label, because a screen reader can take the two parts for two words. In other
 * scripts a part of a name can look different or go the other way, so there only the end is cut.
 */
export function CutName({ children }: { children: string }) {
  if (children.length <= 2 * END || !PLAIN.test(children)) {
    return (
      <span dir="auto" className="block truncate">
        {children}
      </span>
    );
  }
  return (
    <span className="block whitespace-pre">
      {/* One pixel more, or a name that just fits would be cut. */}
      <span className="inline-block max-w-[calc(100%-7ch+1px)] overflow-hidden text-ellipsis align-bottom">
        {children.slice(0, -END)}
      </span>
      {children.slice(-END)}
    </span>
  );
}

/** A thin bar for a part of the largest value in a table. */
export function Bar({ color = 'var(--series-1)', share }: { color?: string; share: number }) {
  return (
    <span aria-hidden="true" className="block h-1 w-full rounded-[2px] bg-[var(--heat-0)]">
      <span
        className="block h-full min-w-[2px] rounded-[2px]"
        style={{ background: color, width: `${Math.min(1, share) * 100}%` }}
      />
    </span>
  );
}
