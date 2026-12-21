import { useEffect, useRef, type RefObject } from 'react';
import { isModalOpen } from '../ui/modal';

/**
 * Cmd+I (Ctrl+I) opens and closes the copilot. When it closes, the focus goes to
 * returnFocusTo, which is the button unless the close names another element.
 */
export function useCopilotKeys(
  enabled: boolean,
  isOpen: boolean,
  setOpen: (open: boolean) => void
) {
  const buttonRef = useRef<HTMLButtonElement>(null);
  const returnFocusTo = useRef<RefObject<HTMLElement>>(buttonRef);
  const wasOpen = useRef(isOpen);

  useEffect(() => {
    if (wasOpen.current && !isOpen) {
      returnFocusTo.current.current?.focus({ preventScroll: true });
      returnFocusTo.current = buttonRef;
    }
    wasOpen.current = isOpen;
  }, [isOpen]);

  useEffect(() => {
    if (!enabled) {
      return;
    }
    const onKeyDown = (event: KeyboardEvent) => {
      const pressed =
        (event.metaKey || event.ctrlKey) &&
        !event.shiftKey &&
        !event.altKey &&
        event.key.toLowerCase() === 'i';
      // A dialog, such as the command palette, has the keyboard while it is open.
      if (pressed && !isModalOpen()) {
        event.preventDefault();
        setOpen(!isOpen);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [enabled, isOpen, setOpen]);

  return { buttonRef, returnFocusTo };
}
