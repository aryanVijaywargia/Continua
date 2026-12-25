import { useState, type ReactNode } from 'react';
import { Dialog } from '../../../components/ui/Dialog';
import { Action, Code, HERO, SECOND_ACTION, SectionTitle, Sentence } from '../kit';

/** What to decide on the left, and beside it what comes of it. */
export const TWO =
  'grid items-start gap-3 min-[1240px]:grid-cols-[minmax(0,1.35fr)_minmax(320px,1fr)]';

export const LINK =
  'text-xs font-medium text-fg-2 underline underline-offset-[3px] hover:text-fg max-md:min-h-[40px]';

/** So many of a long list are in view before the person asks for more. */
const FIRST = 6;

/** Several rules that ask for the same, below one title. */
export function Group<T>({
  all,
  children,
  extra,
  note,
  title,
}: {
  all: readonly T[];
  children: (one: T) => ReactNode;
  /** Stands above the list, such as one button for all of it. */
  extra?: ReactNode;
  note?: ReactNode;
  title: string;
}) {
  const [isAll, setIsAll] = useState(false);
  if (all.length === 0) return null;
  // One more line is as good as a button for it.
  const shown = isAll || all.length <= FIRST + 1 ? all : all.slice(0, FIRST);
  return (
    <section
      aria-label={title}
      className="border-t border-line pt-3 first:border-t-0 first:pt-0 [&+&]:mt-3"
    >
      <SectionTitle as="h3">{title}</SectionTitle>
      {note ? <p className="m-0 max-w-[76ch] text-xs leading-[1.5] text-fg-3">{note}</p> : null}
      {extra}
      <ul className="m-0 mt-1 list-none divide-y divide-line p-0">{shown.map(children)}</ul>
      {shown.length < all.length ? (
        <button type="button" className={`mb-1 mt-1 ${LINK}`} onClick={() => setIsAll(true)}>
          Show {all.length - shown.length} more
        </button>
      ) : null}
    </section>
  );
}

const LONG = 220;
const LONG_LINES = 3;

/** A rule as it is in the file, without the sign of its list. A long one opens with a click. */
export function RuleText({ children }: { children: string }) {
  const [isOpen, setIsOpen] = useState(false);
  const text = children.replace(/^[-*+] /, '');
  const isLong = text.length > LONG || text.split('\n').length > LONG_LINES;
  return (
    <>
      <span
        className={`whitespace-pre-wrap [overflow-wrap:anywhere] ${
          isLong && !isOpen ? 'line-clamp-3' : 'block'
        }`}
      >
        <Sentence>{text}</Sentence>
      </span>
      {isLong ? (
        <button
          type="button"
          aria-expanded={isOpen}
          className={LINK}
          onClick={(event) => {
            event.preventDefault(); // It can stand in the label of a choice.
            setIsOpen(!isOpen);
          }}
        >
          {isOpen ? 'Show less' : 'Show all of it'}
        </button>
      ) : null}
    </>
  );
}

/** The text of a file, on its own ground. */
export function FileText({ children, label }: { children: string; label: string }) {
  return (
    <pre
      tabIndex={0}
      aria-label={label}
      className="m-0 mt-2.5 max-h-[420px] min-[1240px]:max-h-[max(230px,calc(100*var(--vh)-430px))] overflow-auto whitespace-pre-wrap rounded-[8px] bg-code px-3 py-2.5 font-mono text-xs leading-[1.7] text-fg [overflow-wrap:anywhere]"
    >
      {children}
    </pre>
  );
}

/** What to know before something is saved. */
export const Warnings = ({ of }: { of: readonly string[] }) =>
  of.map((warning) => (
    <p
      key={warning}
      className="m-0 mt-2.5 max-w-[76ch] rounded-[8px] bg-warn-bg px-3 py-2 text-xs leading-[1.5] text-fg"
    >
      {warning}
    </p>
  ));

/** Shows the exact change once more, before anything is saved, and in which folder it is. */
export function SaveDialog({
  children,
  folder,
  isSaving,
  onClose,
  onSave,
  title,
}: {
  children: ReactNode;
  folder: string;
  isSaving: boolean;
  onClose: () => void;
  onSave: () => void;
  title: string;
}) {
  return (
    <Dialog
      label={title}
      onClose={onClose}
      closeOnBackdrop
      overlayClassName="app-overlay-enter fixed inset-0 z-[80] flex items-center justify-center bg-black/55 p-3 md:p-6"
      className="logbook flex max-h-full w-full max-w-[720px] flex-col rounded-[10px] border border-line-strong !bg-raised shadow-[0_16px_40px_rgba(0,0,0,.35)]"
    >
      <h2 className={`${HERO} px-5 pt-[18px]`}>{title}</h2>
      <p className="m-0 px-5 pt-1.5 text-fg-2 [overflow-wrap:anywhere]">
        Continua writes into this folder: <Code>{folder}</Code>
      </p>
      <div className="min-h-0 flex-1 overflow-y-auto px-5 py-3 text-fg-2">{children}</div>
      <div className="flex flex-wrap justify-end gap-2 border-t border-line px-5 py-3.5">
        <button type="button" autoFocus className={SECOND_ACTION} onClick={onClose}>
          Cancel
        </button>
        <Action main busy={isSaving} onClick={onSave}>
          Save
        </Action>
      </div>
    </Dialog>
  );
}
