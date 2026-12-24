import { useEffect, useRef, type ReactNode } from 'react';
import { Dialog } from '../../../components/ui/Dialog';
import { Action, Card, HERO, SECOND_ACTION, SectionTitle } from '../kit';

/** What to decide on the left, and beside it what comes of it. */
export const TWO =
  'grid items-start gap-3 min-[1240px]:grid-cols-[minmax(0,1.35fr)_minmax(320px,1fr)]';

export const LINK = 'underline underline-offset-[3px] max-md:min-h-[40px]';

/** Several things that ask for the same, below one title. */
export function Group({
  children,
  note,
  title,
}: {
  children: ReactNode;
  note?: ReactNode;
  title: string;
}) {
  return (
    <section className="border-t border-line pt-3 first:border-t-0 first:pt-0 [&+&]:mt-3">
      <SectionTitle as="h3">{title}</SectionTitle>
      {note ? <p className="m-0 max-w-[76ch] text-xs leading-[1.5] text-fg-3">{note}</p> : null}
      <ul className="m-0 mt-1 list-none divide-y divide-line p-0">{children}</ul>
    </section>
  );
}

/** The text of a file or a list of folders, on its own ground. */
export function FileText({ children, label }: { children: string; label: string }) {
  return (
    <pre
      tabIndex={0}
      aria-label={label}
      className="m-0 mt-2.5 max-h-[420px] min-[1240px]:max-h-[max(230px,calc(100*var(--vh)-510px))] overflow-auto whitespace-pre-wrap rounded-[8px] bg-code px-3 py-2.5 font-mono text-xs leading-[1.7] text-fg [overflow-wrap:anywhere]"
    >
      {children}
    </pre>
  );
}

/** Shows the exact change once more, before anything is saved. */
export function SaveDialog({
  action,
  children,
  onClose,
  onSave,
  title,
}: {
  action: string;
  children: ReactNode;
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
      <div className="min-h-0 flex-1 overflow-y-auto px-5 py-3 text-fg-2">{children}</div>
      <div className="flex flex-wrap justify-end gap-2 border-t border-line px-5 py-3.5">
        <button type="button" autoFocus className={SECOND_ACTION} onClick={onClose}>
          Cancel
        </button>
        <Action main onClick={onSave}>
          {action}
        </Action>
      </div>
    </Dialog>
  );
}

/** Says what was saved, with the way back. It takes the focus from the button that is gone. */
export function SavedNotice({
  children,
  onClose,
  onUndo,
}: {
  children: ReactNode;
  onClose: () => void;
  onUndo?: () => void;
}) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => box.current?.focus({ preventScroll: true }), []);
  return (
    <div
      ref={box}
      tabIndex={-1}
      role="status"
      className="fixed bottom-4 max-md:bottom-12 left-1/2 z-40 flex w-max max-w-[calc(100%-24px)] -translate-x-1/2 flex-wrap items-center gap-x-4 gap-y-1 rounded-[8px] border border-line-strong bg-tip px-3.5 py-2 font-medium text-tip-on shadow-lg focus-visible:!outline-none"
    >
      <span>{children}</span>
      {onUndo ? (
        <button type="button" className={LINK} onClick={onUndo}>
          Undo
        </button>
      ) : null}
      <button type="button" className={LINK} onClick={onClose}>
        Close
      </button>
    </div>
  );
}

/** A part that asks for nothing, with one sentence that says why. */
export const Nothing = ({ children, title }: { children: ReactNode; title: string }) => (
  <Card label={title}>
    <SectionTitle>{title}</SectionTitle>
    <p className="m-0 mt-1 max-w-[76ch] text-fg-2">{children}</p>
  </Card>
);
