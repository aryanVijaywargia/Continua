import { useEffect, useRef, useState, type ReactNode, type RefObject } from 'react';

const CONTROLS =
  ':is(a[href], button, input, select, textarea, [tabindex]):not([tabindex="-1"])';

/** Focuses the first or the last control of the dialog, or the dialog when it has none. */
function focusEdge(dialog: HTMLElement, edge: 'first' | 'last') {
  const controls = Array.from(dialog.querySelectorAll<HTMLElement>(CONTROLS));
  if (edge === 'last') {
    controls.reverse();
  }
  // A disabled or hidden control does not take the focus.
  const taken = controls.some((control) => {
    control.focus();
    return document.activeElement === control;
  });
  if (!taken) {
    dialog.focus();
  }
}

/**
 * A modal dialog; render it only while it is open. It keeps the focus inside, closes on Escape,
 * and gives the focus back to the element that had it. The control with autoFocus gets the focus
 * first, else the dialog itself.
 */
export function Dialog({
  children,
  className,
  closeOnBackdrop = false,
  describedBy,
  label,
  onClose,
  overlayClassName,
  returnFocusRef,
}: {
  children: ReactNode;
  className: string;
  closeOnBackdrop?: boolean;
  describedBy?: string;
  label: string;
  onClose: () => void;
  /** Places the dialog and dims the page behind it. */
  overlayClassName: string;
  /** Gets the focus on close when the opener is gone or disabled. */
  returnFocusRef?: RefObject<HTMLElement>;
}) {
  const overlayRef = useRef<HTMLDivElement>(null);
  const dialogRef = useRef<HTMLDivElement>(null);
  // Read in the first render, because autoFocus moves the focus before an effect runs.
  const [opener] = useState(() => document.activeElement as HTMLElement | null);

  useEffect(() => {
    const overlay = overlayRef.current!;
    const dialog = dialogRef.current!;
    const fallback = returnFocusRef?.current;
    if (!dialog.contains(document.activeElement)) {
      dialog.focus();
    }
    // A control that becomes disabled loses the focus, and the next Tab can start at the page.
    const keepFocusInside = (event: FocusEvent) => {
      if (!overlay.contains(event.target as Node)) {
        focusEdge(dialog, 'first');
      }
    };
    document.addEventListener('focusin', keepFocusInside);
    return () => {
      document.removeEventListener('focusin', keepFocusInside);
      // What the dialog opened can have the focus already.
      if (document.activeElement === document.body) {
        opener?.focus();
      }
      if (document.activeElement === document.body) {
        fallback?.focus();
      }
    };
  }, [opener, returnFocusRef]);

  useEffect(() => {
    const closeOnEscape = (event: KeyboardEvent) => {
      // Escape also cancels a composed character, such as in Japanese.
      if (event.key === 'Escape' && !event.isComposing) {
        onClose();
      }
    };
    window.addEventListener('keydown', closeOnEscape);
    return () => window.removeEventListener('keydown', closeOnEscape);
  }, [onClose]);

  return (
    <div ref={overlayRef} className={overlayClassName}>
      {closeOnBackdrop ? (
        <div
          data-testid="dialog-backdrop"
          className="absolute inset-0 -z-10"
          onClick={onClose}
        />
      ) : null}
      <div tabIndex={0} onFocus={() => focusEdge(dialogRef.current!, 'last')} />
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-label={label}
        aria-describedby={describedBy}
        tabIndex={-1}
        className={`outline-none ${className}`}
      >
        {children}
      </div>
      <div tabIndex={0} onFocus={() => focusEdge(dialogRef.current!, 'first')} />
    </div>
  );
}
