import { useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { ChevronDown, ChevronUp } from 'lucide-react';

/**
 * Caps content at a fixed height. Content that is taller gets a button to show
 * all of it and to show less again; short content shows as it is.
 */
export function ClampedContent({ children, label }: { children: ReactNode; label: string }) {
  const regionId = useId();
  const regionRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [overflowing, setOverflowing] = useState(false);

  useLayoutEffect(() => {
    const region = regionRef.current;
    const content = contentRef.current;
    if (expanded || !region || !content) {
      return;
    }
    if (typeof ResizeObserver === 'undefined') {
      // The height cannot be followed, so keep the button: no value is cut off without it.
      setOverflowing(true);
      return;
    }
    const measure = () => setOverflowing(region.scrollHeight > region.clientHeight + 1);
    measure();
    // The content height changes with the panel width and with new data.
    const observer = new ResizeObserver(measure);
    observer.observe(content);
    return () => observer.disconnect();
  }, [expanded]);

  return (
    <div>
      <div
        id={regionId}
        ref={regionRef}
        className={expanded ? undefined : 'relative max-h-40 overflow-hidden'}
      >
        <div ref={contentRef}>{children}</div>
        {!expanded && overflowing ? (
          // Fades the last lines into the panel and closes the cut box with a line.
          // It is inset by 1px so that the side borders of the box meet that line.
          <div
            aria-hidden="true"
            data-testid="clamp-edge"
            className="pointer-events-none absolute inset-x-px bottom-0 h-8 border-b border-line bg-gradient-to-t from-panel"
          />
        ) : null}
      </div>
      {expanded || overflowing ? (
        <button
          type="button"
          aria-controls={regionId}
          aria-expanded={expanded}
          onClick={() => setExpanded((value) => !value)}
          // relative: the sr-only text is positioned inside the button, not far down the page.
          className="relative mt-1.5 inline-flex items-center gap-1 text-xs text-accent hover:underline"
        >
          {expanded ? (
            <ChevronUp aria-hidden="true" className="h-3.5 w-3.5" />
          ) : (
            <ChevronDown aria-hidden="true" className="h-3.5 w-3.5" />
          )}
          {expanded ? 'Show less' : 'Show all'}
          <span className="sr-only"> of the {label}</span>
        </button>
      ) : null}
    </div>
  );
}
