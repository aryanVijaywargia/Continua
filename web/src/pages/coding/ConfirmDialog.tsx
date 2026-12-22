import type { ReactNode } from 'react';
import { Dialog } from '../../components/ui/Dialog';
import { Action, SECOND_ACTION } from './kit';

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
      overlayClassName="app-overlay-enter fixed inset-0 z-[80] flex items-center justify-center bg-black/40 p-4"
      className="logbook w-full max-w-md rounded-[12px] border border-line-strong !bg-raised p-6"
    >
      <h2 className="m-0 text-lg font-bold text-fg">{title}</h2>
      <div className="mt-2 leading-[1.5] text-fg-2">{children}</div>
      {error ? (
        <p role="alert" className="mt-3 text-[13px] text-err">
          {error.message}
        </p>
      ) : null}
      <div className="mt-5 flex justify-end gap-2">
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
