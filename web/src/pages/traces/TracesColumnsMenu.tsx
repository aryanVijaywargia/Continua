import { useEffect, useRef, useState } from 'react';
import { TRACE_COLUMNS, type TraceColumnId } from './traceColumns';

const MENU_ID = 'traces-columns-menu';

export function TracesColumnsMenu({
  buttonClassName,
  hidden,
  onToggle,
}: {
  buttonClassName: string;
  hidden: ReadonlySet<TraceColumnId>;
  onToggle: (id: TraceColumnId, hidden: boolean) => void;
}) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!open) {
      return;
    }
    const closeOnOutsideClick = (event: MouseEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) {
        setOpen(false);
      }
    };
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setOpen(false);
        buttonRef.current?.focus();
      }
    };
    document.addEventListener('mousedown', closeOnOutsideClick);
    document.addEventListener('keydown', closeOnEscape);
    return () => {
      document.removeEventListener('mousedown', closeOnOutsideClick);
      document.removeEventListener('keydown', closeOnEscape);
    };
  }, [open]);

  return (
    <div ref={rootRef} className="relative">
      <button
        ref={buttonRef}
        type="button"
        aria-expanded={open}
        aria-controls={MENU_ID}
        onClick={() => setOpen((isOpen) => !isOpen)}
        className={`${buttonClassName} text-fg-2`}
      >
        Columns
      </button>
      {open ? (
        <fieldset
          id={MENU_ID}
          className="absolute right-0 top-full z-20 mt-1 min-w-[180px] rounded-[3px] border border-line-strong bg-panel p-1 shadow-[0_8px_24px_rgba(0,0,0,0.12)]"
        >
          <legend className="sr-only">Visible columns</legend>
          {TRACE_COLUMNS.map((column) => (
            <label
              key={column.id}
              className="flex cursor-pointer items-center gap-2 rounded-[3px] px-2 py-1.5 text-[13px] text-fg hover:bg-hover"
            >
              <input
                type="checkbox"
                checked={!hidden.has(column.id)}
                onChange={(event) => onToggle(column.id, !event.target.checked)}
                className="h-[13px] w-[13px] accent-[var(--accent)]"
              />
              {column.label}
            </label>
          ))}
        </fieldset>
      ) : null}
    </div>
  );
}
