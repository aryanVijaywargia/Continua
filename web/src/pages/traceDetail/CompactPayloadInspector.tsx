import { useState, type ReactNode } from 'react';
import { ChevronDown, ChevronRight } from 'lucide-react';

export function InspectorEmptyState({ children }: { children: ReactNode }) {
  return (
    <div className="rounded-[3px] border border-dashed border-line-strong px-4 py-5 text-[13px] text-fg-3">
      {children}
    </div>
  );
}

export function CompactPayloadInspector({
  depth = 0,
  isLast = true,
  name,
  value,
}: {
  depth?: number;
  isLast?: boolean;
  name?: string | number;
  value: unknown;
}) {
  const [open, setOpen] = useState(depth < 2);
  const isObject = value !== null && typeof value === 'object';

  if (!isObject) {
    // The value is an inline block: a long value moves onto the next line as a
    // whole and only breaks inside when it is wider than the panel.
    return (
      <div className="break-words font-mono text-xs leading-6">
        {name !== undefined ? (
          <>
            <span className="text-fg-2">"{String(name)}"</span>
            <span className="text-fg-3">: </span>
          </>
        ) : null}
        <span className="inline-block max-w-full align-top">
          <PayloadPrimitive value={value} />
          {!isLast ? <span className="text-fg-3">,</span> : null}
        </span>
      </div>
    );
  }

  const isArray = Array.isArray(value);
  const entries = isArray
    ? (value as unknown[]).map((entry, index) => [index, entry] as const)
    : Object.entries(value as Record<string, unknown>);
  const openToken = isArray ? '[' : '{';
  const closeToken = isArray ? ']' : '}';

  return (
    <div className="font-mono text-xs leading-6">
      <div className="flex items-center gap-1">
        <button
          type="button"
          aria-label={`${open ? 'Collapse' : 'Expand'} ${name ?? 'payload'}`}
          className="flex h-4 w-4 items-center justify-center text-[var(--c-text-muted)] hover:text-[var(--c-text-primary)]"
          onClick={() => setOpen((current) => !current)}
        >
          {open ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
        </button>
        {name !== undefined ? (
          <>
            <span className="text-[var(--c-text-secondary)]">"{String(name)}"</span>
            <span className="text-[var(--c-text-muted)]">: </span>
          </>
        ) : null}
        <span className="text-[var(--c-text-secondary)]">{openToken}</span>
        {!open ? (
          <>
            <span className="mx-1 text-[var(--c-text-muted)]">
              {entries.length} item{entries.length === 1 ? '' : 's'}
            </span>
            <span className="text-[var(--c-text-secondary)]">{closeToken}</span>
            {!isLast ? <span className="text-[var(--c-text-muted)]">,</span> : null}
          </>
        ) : null}
      </div>
      {open ? (
        <>
          <div className="ml-[5px] border-l border-[var(--c-border-subtle)] pl-4">
            {entries.map(([entryName, entryValue], index) => (
              <CompactPayloadInspector
                key={String(entryName)}
                depth={depth + 1}
                isLast={index === entries.length - 1}
                name={isArray ? undefined : entryName}
                value={entryValue}
              />
            ))}
          </div>
          <div className="pl-1 text-[var(--c-text-secondary)]">
            {closeToken}
            {!isLast ? <span className="text-[var(--c-text-muted)]">,</span> : null}
          </div>
        </>
      ) : null}
    </div>
  );
}

function PayloadPrimitive({ value }: { value: unknown }) {
  if (value === null) {
    return <span className="text-[var(--c-text-muted)]">null</span>;
  }
  if (value === undefined) {
    return <span className="text-[var(--c-text-muted)]">undefined</span>;
  }
  if (typeof value === 'string') {
    return <span className="text-warn">"{value}"</span>;
  }
  if (typeof value === 'number' || typeof value === 'boolean') {
    return <span className="text-[var(--c-blue-text)]">{String(value)}</span>;
  }
  return <span className="text-[var(--c-text-primary)]">{String(value)}</span>;
}
