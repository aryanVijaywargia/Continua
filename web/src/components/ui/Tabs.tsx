import { useRef, type KeyboardEvent, type ReactNode } from 'react';

export interface TabItem<T extends string> {
  id: T;
  label: ReactNode;
  /** A number, or text such as "50+" for a partial count. */
  count?: number | string;
  /** Text colour for the count; defaults to the muted `text-fg-3`. */
  countClassName?: string;
}

const tabDomId = (idPrefix: string, id: string) => `${idPrefix}-tab-${id}`;
const panelDomId = (idPrefix: string, id: string) => `${idPrefix}-panel-${id}`;

const NEXT_INDEX: Record<string, (index: number, length: number) => number> = {
  ArrowRight: (index, length) => (index + 1) % length,
  ArrowLeft: (index, length) => (index - 1 + length) % length,
  Home: () => 0,
  End: (_index, length) => length - 1,
};

/**
 * An accessible tab strip: role="tablist" with role="tab" buttons,
 * aria-selected, roving focus, and Left/Right/Home/End keys. Pair each
 * panel with <TabPanel> using the same idPrefix.
 */
export function Tabs<T extends string>({
  className = '',
  idPrefix,
  label,
  onChange,
  size = 'md',
  tabs,
  value,
}: {
  className?: string;
  idPrefix: string;
  /** The tablist's accessible name. */
  label: string;
  onChange: (id: T) => void;
  size?: 'sm' | 'md';
  tabs: ReadonlyArray<TabItem<T>>;
  value: T;
}) {
  const tabRefs = useRef(new Map<T, HTMLButtonElement>());
  // When `value` matches no tab, the first tab keeps the strip reachable by Tab.
  const focusIndex = Math.max(
    0,
    tabs.findIndex((tab) => tab.id === value)
  );

  const handleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const nextIndex = NEXT_INDEX[event.key];
    if (!nextIndex || tabs.length === 0) {
      return;
    }
    event.preventDefault();
    const next = tabs[nextIndex(focusIndex, tabs.length)];
    onChange(next.id);
    tabRefs.current.get(next.id)?.focus();
  };

  return (
    <div
      role="tablist"
      aria-label={label}
      onKeyDown={handleKeyDown}
      className={`flex gap-0.5 overflow-x-auto ${className}`}
    >
      {tabs.map((tab, index) => {
        const selected = tab.id === value;
        return (
          <button
            key={tab.id}
            ref={(node) => {
              if (node) {
                tabRefs.current.set(tab.id, node);
              } else {
                tabRefs.current.delete(tab.id);
              }
            }}
            type="button"
            role="tab"
            id={tabDomId(idPrefix, tab.id)}
            aria-selected={selected}
            aria-controls={panelDomId(idPrefix, tab.id)}
            tabIndex={index === focusIndex ? 0 : -1}
            onClick={() => onChange(tab.id)}
            className={`shrink-0 whitespace-nowrap border-b-2 ${
              size === 'sm' ? 'px-2 py-2 text-xs' : 'px-2 pb-2 pt-2.5 text-[13px]'
            } ${
              selected
                ? 'border-fg font-medium text-fg'
                : 'border-transparent text-fg-2 hover:text-fg'
            }`}
          >
            {tab.label}
            {/* A real space, so the tab's accessible name is "Events 2", not "Events2". */}
            {tab.count != null ? (
              <>
                {' '}
                <span className={`ml-0.5 font-mono text-[11px] ${tab.countClassName ?? 'text-fg-3'}`}>
                  {tab.count}
                </span>
              </>
            ) : null}
          </button>
        );
      })}
    </div>
  );
}

/** The panel for the selected tab of a <Tabs> strip with the same idPrefix. */
export function TabPanel({
  children,
  className,
  id,
  idPrefix,
}: {
  children: ReactNode;
  className?: string;
  id: string;
  idPrefix: string;
}) {
  return (
    <div
      role="tabpanel"
      id={panelDomId(idPrefix, id)}
      aria-labelledby={tabDomId(idPrefix, id)}
      className={className}
    >
      {children}
    </div>
  );
}
