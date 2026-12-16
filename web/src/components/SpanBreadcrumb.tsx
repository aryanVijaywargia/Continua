import type { BreadcrumbSegment } from '../utils/failureAnalysis';
import { stepLabel } from '../utils/format';
import { StepName } from './ui/TraceName';

interface SpanBreadcrumbProps {
  path: BreadcrumbSegment[];
  onSelectSpan?: (spanId: string) => void;
  ariaLabel?: string;
  className?: string;
}

export function SpanBreadcrumb({
  path,
  onSelectSpan,
  ariaLabel = 'Span breadcrumb',
  className = '',
}: SpanBreadcrumbProps) {
  if (path.length === 0) {
    return null;
  }

  const lastIndex = path.length - 1;

  return (
    <nav
      aria-label={ariaLabel}
      className={`overflow-x-auto ${className}`.trim()}
    >
      <ol className="flex min-w-0 flex-wrap items-center gap-1.5 font-mono text-xs text-fg-3">
        {path.map((segment, index) => {
          const isCurrent = index === lastIndex;
          const isInteractive = !isCurrent && Boolean(onSelectSpan);

          return (
            <li key={segment.spanId} className="flex min-w-0 items-center gap-1.5">
              {isInteractive ? (
                <button
                  type="button"
                  className="truncate rounded-[3px] border border-line px-1.5 py-0.5 text-fg-2 hover:bg-hover hover:text-fg focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent"
                  aria-label={`Select ancestor span ${stepLabel(segment.name)}`}
                  onClick={() => onSelectSpan?.(segment.spanId)}
                >
                  <StepName name={segment.name} />
                </button>
              ) : (
                <span
                  className={`truncate rounded-[3px] border px-1.5 py-0.5 ${
                    isCurrent ? 'border-line-strong bg-sel text-fg' : 'border-line text-fg-2'
                  }`}
                  aria-current={isCurrent ? 'page' : undefined}
                >
                  <StepName name={segment.name} />
                </span>
              )}

              {!isCurrent && <span aria-hidden="true">/</span>}
            </li>
          );
        })}
      </ol>
    </nav>
  );
}
