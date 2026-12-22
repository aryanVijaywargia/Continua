import { useEffect, useLayoutEffect, useRef, type ReactNode } from 'react';
import { useLocation } from 'react-router-dom';
import { X } from 'lucide-react';
import { useMediaQuery } from '../../hooks/useMediaQuery';

/** Matches the `xl:` classes that put the panel beside the table. */
const SIDE_BY_SIDE_QUERY = '(min-width: 1280px)';

/** What a user does to scroll, or to act on what is on screen now. */
const USER_INPUT_EVENTS = ['wheel', 'touchmove', 'pointerdown', 'keydown'] as const;

/** How far the pane was scrolled at each entry of the browser history, by location.key. */
const scrollTops = new Map<string, number>();

/**
 * The pane of the selected run: beside the table, or below it and scrolled into view.
 * While the table or the run still loads, the page is too short to bring the pane to the
 * top, and the table pushes it down later. So the pane scrolls once more when it is
 * `ready`, unless the user did something in the meantime.
 *
 * Beside the table, the pane scrolls on its own. Back to the page brings it to where it was.
 */
export function SelectedRunFrame({
  children,
  ready = true,
  selectedId,
}: {
  children: ReactNode;
  ready?: boolean;
  /** Names what the pane shows. A new value brings the pane into view. */
  selectedId: string;
}) {
  const panelRef = useRef<HTMLElement>(null);
  const scrollerRef = useRef<HTMLDivElement>(null);
  const { key: historyKey } = useLocation();
  const placedId = useRef<string>();
  const sideBySide = useMediaQuery(SIDE_BY_SIDE_QUERY);

  useEffect(() => {
    if (sideBySide || placedId.current === selectedId) {
      return;
    }
    const keepPlace = () => {
      placedId.current = selectedId;
    };
    panelRef.current?.scrollIntoView({ block: 'start' });
    if (ready) {
      keepPlace();
      return;
    }
    USER_INPUT_EVENTS.forEach((type) =>
      window.addEventListener(type, keepPlace, { passive: true })
    );
    return () => USER_INPUT_EVENTS.forEach((type) => window.removeEventListener(type, keepPlace));
  }, [ready, sideBySide, selectedId]);

  useLayoutEffect(() => {
    const scroller = scrollerRef.current;
    if (!scroller || !ready) {
      return;
    }
    // Before it is ready, the pane has not its height yet.
    scroller.scrollTop = scrollTops.get(historyKey) ?? scroller.scrollTop;
    return () => {
      scrollTops.set(historyKey, scroller.scrollTop);
    };
  }, [historyKey, ready]);

  return (
    <aside
      ref={panelRef}
      aria-label="Selected run"
      className="min-w-0 scroll-mt-11 border-t border-line bg-panel xl:w-[380px] xl:shrink-0 xl:border-l xl:border-t-0"
    >
      <div
        ref={scrollerRef}
        className="xl:sticky xl:top-0 xl:max-h-screen xl:overflow-y-auto"
      >
        {children}
      </div>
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
