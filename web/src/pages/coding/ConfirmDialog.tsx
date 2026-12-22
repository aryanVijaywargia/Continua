import type { ReactNode } from 'react';
import { Dialog } from '../../components/ui/Dialog';
import { Action, HERO, SECOND_ACTION } from './kit';

/** Asks once more before a step that cannot be undone. */
export function ConfirmDialog({
  action,
  busy,
  children,
  error,
  onClose,
  onConfirm,
  title,
}: {
  action: string;
  busy: boolean;
  children: ReactNode;
  error?: Error | null;
  onClose: () => void;
  onConfirm: () => void;
  title: string;
}) {
  return (
    <Dialog
      label={title}
      onClose={onClose}
      closeOnBackdrop
      overlayClassName="app-overlay-enter fixed inset-0 z-[80] flex items-center justify-center bg-black/55 p-4"
      className="logbook w-full max-w-md rounded-[10px] border border-line-strong !bg-raised px-5 pb-5 pt-[18px] shadow-[0_16px_40px_rgba(0,0,0,.35)]"
    >
      <h2 className={HERO}>{title}</h2>
      <div className="mt-2 text-fg-2">{children}</div>
      {error ? (
        <p role="alert" className="m-0 mt-3 text-err">
          {error.message}
        </p>
      ) : null}
      <div className="mt-5 flex flex-wrap justify-end gap-2">
        <button type="button" autoFocus className={SECOND_ACTION} onClick={onClose}>
          Cancel
        </button>
        <Action busy={busy} main onClick={onConfirm}>
          {action}
        </Action>
      </div>
    </Dialog>
  );
}
