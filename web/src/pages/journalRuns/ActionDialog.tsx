import {
  useEffect,
  useId,
  useRef,
  type FormEvent,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import { X } from 'lucide-react';

const FOCUSABLE =
  'a[href], button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])';

/** Keeps Tab and Shift+Tab inside the dialog: from its last control to its first, and back. */
function keepFocusInside(dialog: HTMLElement, event: KeyboardEvent<HTMLElement>) {
  const focusable = Array.from(dialog.querySelectorAll<HTMLElement>(FOCUSABLE));
  if (focusable.length === 0) {
    event.preventDefault();
    return;
  }
  const first = focusable[0];
  const last = focusable[focusable.length - 1];
  const active = document.activeElement;
  if (event.shiftKey && (active === first || active === dialog)) {
    event.preventDefault();
    last.focus();
  } else if (!event.shiftKey && active === last) {
    event.preventDefault();
    first.focus();
  }
}

/**
 * A modal dialog of the run panel. It takes the focus when it opens, keeps it inside while it
 * is open, and gives it back when it closes; Escape closes it. With onSubmit its body is a form.
 */
export function ActionDialog({
  children,
  footer,
  onClose,
  onSubmit,
  title,
}: {
  children: ReactNode;
  footer: ReactNode;
  onClose: () => void;
  onSubmit?: () => void;
  title: string;
}) {
  const titleId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const opener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    dialogRef.current?.focus();
    return () => opener?.focus();
  }, []);

  // The control with the focus can go away or become disabled while the dialog is open. The page
  // has the focus then, and the dialog does not get the keys.
  useEffect(() => {
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      const dialog = dialogRef.current;
      if (
        event.defaultPrevented || // a dialog in this one took the key, and can be gone by now
        event.target !== document.body ||
        !dialog ||
        dialog.querySelector('[role="dialog"]')
      ) {
        return;
      }
      if (event.key === 'Escape') {
        event.preventDefault();
        onClose();
      } else if (event.key === 'Tab') {
        event.preventDefault();
        const focusable = dialog.querySelectorAll<HTMLElement>(FOCUSABLE);
        (focusable[event.shiftKey ? focusable.length - 1 : 0] ?? dialog).focus();
      }
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, [onClose]);

  const body = (
    <>
      <div className="flex items-start justify-between gap-3 border-b border-line px-5 py-4">
        <h2 id={titleId} className="m-0 font-condensed text-lg font-semibold text-fg">
          {title}
        </h2>
        <button
          type="button"
          aria-label="Close"
          className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-[3px] border border-line-strong text-fg-2 hover:text-fg"
          onClick={onClose}
        >
          <X aria-hidden="true" className="h-4 w-4" />
        </button>
      </div>
      <div className="grid gap-4 px-5 py-4 text-[13px] leading-5 text-fg">{children}</div>
      <div className="flex justify-end gap-2 border-t border-line px-5 py-3">{footer}</div>
    </>
  );

  return (
    <div className="fixed inset-0 z-[90] flex items-center justify-center bg-black/45 p-4">
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        className="max-h-[92vh] w-full max-w-2xl overflow-y-auto rounded-[3px] border border-line-strong bg-panel shadow-xl outline-none"
        onKeyDown={(event) => {
          if (event.key === 'Escape') {
            event.stopPropagation();
            onClose();
          } else if (event.key === 'Tab') {
            keepFocusInside(event.currentTarget, event);
          }
        }}
      >
        {onSubmit ? (
          <form
            onSubmit={(event: FormEvent) => {
              event.preventDefault();
              onSubmit();
            }}
          >
            {body}
          </form>
        ) : (
          body
        )}
      </div>
    </div>
  );
}

/** A JSON text field with its label; error is shown under it. */
export function JsonField({
  error,
  help,
  label,
  onChange,
  value,
}: {
  error?: string | null;
  help?: ReactNode;
  label: string;
  onChange: (value: string) => void;
  value: string;
}) {
  const id = useId();
  return (
    <div className="grid gap-1.5">
      <label htmlFor={id} className="text-xs font-medium text-fg">
        {label}
      </label>
      <textarea
        id={id}
        aria-invalid={Boolean(error)}
        className="app-input min-h-[8rem] w-full rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-3 py-2 font-mono text-xs"
        spellCheck={false}
        value={value}
        onChange={(event) => onChange(event.target.value)}
      />
      {help ? <p className="m-0 text-xs text-fg-2">{help}</p> : null}
      {error ? <p className="m-0 text-xs text-err">{error}</p> : null}
    </div>
  );
}
