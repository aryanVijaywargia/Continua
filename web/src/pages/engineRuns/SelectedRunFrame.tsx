import { useEffect, useRef, type ReactNode } from 'react';
import { X } from 'lucide-react';
import { useMediaQuery } from '../../hooks/useMediaQuery';

/** Matches the `xl:` classes that put the panel beside the table. */
const SIDE_BY_SIDE_QUERY = '(min-width: 1280px)';

/** The pane of the selected run: beside the table, or below it and scrolled into view. */
export function SelectedRunFrame({ children, selectedId }: { children: ReactNode; selectedId: string }) {
  const panelRef = useRef<HTMLElement>(null);
  const sideBySide = useMediaQuery(SIDE_BY_SIDE_QUERY);

  useEffect(() => {
    if (!sideBySide) {
      panelRef.current?.scrollIntoView({ block: 'start' });
    }
  }, [sideBySide, selectedId]);

  return (
    <aside
      ref={panelRef}
      aria-label="Selected run"
      className="min-w-0 scroll-mt-11 border-t border-line bg-panel xl:w-[380px] xl:shrink-0 xl:border-l xl:border-t-0"
    >
      <div className="xl:sticky xl:top-0 xl:max-h-screen xl:overflow-y-auto">{children}</div>
    </aside>
  );
}

export function CloseButton({ onClick }: { onClick: () => void }) {
  return (
    <button
      type="button"
      aria-label="Close panel"
      className="flex rounded p-0.5 text-fg-3 hover:bg-hover hover:text-fg"
      onClick={onClick}
    >
      <X aria-hidden="true" className="h-4 w-4" strokeWidth={1.5} />
    </button>
  );
}
