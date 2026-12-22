import type { ReactNode } from 'react';
import { Btn } from '../../components/DebuggerKit';
import { Dialog } from '../../components/ui/Dialog';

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
      className="w-full max-w-md rounded-md border border-line-strong bg-panel p-5"
    >
      <h2 className="m-0 font-condensed text-lg font-semibold text-fg">{title}</h2>
      <div className="mt-2 text-[13px] leading-5 text-fg-2">{children}</div>
      {error ? (
        <p role="alert" className="mt-3 text-[13px] text-err">
          {error.message}
        </p>
      ) : null}
      <div className="mt-5 flex justify-end gap-2">
        <Btn autoFocus kind="secondary" onClick={onClose}>
          Cancel
        </Btn>
        <Btn busy={busy} kind="primary" onClick={onConfirm}>
          {action}
        </Btn>
      </div>
    </Dialog>
  );
}
