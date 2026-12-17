import { Sparkles } from 'lucide-react';
import { Suspense, type ReactNode, type Ref } from 'react';
import { shortcutLabel } from '../../utils/platform';
import { Btn } from '../DebuggerKit';
import { ErrorBoundary } from '../ui/ErrorBoundary';

/** The button in the header of a page that opens and closes its copilot. */
export function CopilotButton({
  buttonRef,
  isOpen,
  onToggle,
  subject,
}: {
  buttonRef: Ref<HTMLButtonElement>;
  isOpen: boolean;
  onToggle: () => void;
  subject: 'trace' | 'session';
}) {
  return (
    <button
      ref={buttonRef}
      type="button"
      aria-expanded={isOpen}
      aria-keyshortcuts="Meta+I Control+I"
      className="inline-flex h-7 items-center gap-1.5 rounded-[3px] border border-line-strong px-2.5 text-xs text-fg-2 hover:bg-hover hover:text-fg"
      title={`Ask about this ${subject} (${shortcutLabel('I')})`}
      onClick={onToggle}
    >
      <Sparkles aria-hidden="true" className="h-3.5 w-3.5" />
      Copilot
    </button>
  );
}

/** The place of the panel, whose code loads when it opens. Give it the open record as its key. */
export function CopilotDock({ children, onClose }: { children: ReactNode; onClose: () => void }) {
  return (
    <ErrorBoundary fallback={<CopilotLoadError onClose={onClose} />}>
      <Suspense fallback={null}>{children}</Suspense>
    </ErrorBoundary>
  );
}

/** Takes the place of the panel when its code did not load, such as after an upgrade of the server. */
function CopilotLoadError({ onClose }: { onClose: () => void }) {
  return (
    <aside
      aria-label="Copilot"
      className="flex w-full flex-col items-start gap-3 p-4 text-xs text-err md:w-[25rem] md:shrink-0 md:border-l md:border-line-strong"
    >
      <p role="alert" className="m-0">
        The copilot stopped because of an error. Load the page again.
      </p>
      <Btn kind="secondary" size="sm" type="button" onClick={onClose}>
        Close
      </Btn>
    </aside>
  );
}
