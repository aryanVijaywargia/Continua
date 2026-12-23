import type { ReactNode } from 'react';
import { Tabs, type TabItem } from '../../components/ui/Tabs';
import type { TraceDetailSectionId } from '../../utils/traceDetailSearchParams';

/** Shared by the section tabs and their panel. */
export const TRACE_SECTION_TABS_ID = 'trace-section';

export function TraceDetailEmptyState({ children }: { children: ReactNode }) {
  return (
    <div className="app-page">
      <div className="app-empty-state mt-0 flex min-h-[24rem] items-center justify-center px-6">
        {children}
      </div>
    </div>
  );
}

export function TraceDetailTabs({
  activeSection,
  eventCount,
  isNarrow,
  onChange,
  replayPreviewEnabled,
}: {
  activeSection: TraceDetailSectionId;
  /** Leave it out while the count is not known; the tab then shows no count. */
  eventCount?: number;
  /** Narrow layouts call the execution tab "Steps". */
  isNarrow: boolean;
  onChange: (section: TraceDetailSectionId) => void;
  replayPreviewEnabled: boolean;
}) {
  const tabs: Array<TabItem<TraceDetailSectionId>> = [
    { id: 'execution', label: isNarrow ? 'Steps' : 'Execution' },
    { id: 'events', label: 'Events', count: eventCount },
    { id: 'metrics', label: 'Metrics' },
    ...(replayPreviewEnabled ? [{ id: 'replay' as const, label: 'Replay' }] : []),
  ];

  return (
    <Tabs
      className="shrink-0 border-b border-line px-2 md:px-3.5"
      idPrefix={TRACE_SECTION_TABS_ID}
      label="Trace detail sections"
      tabs={tabs}
      value={activeSection}
      onChange={onChange}
    />
  );
}

export function TraceSectionSurface({
  children,
  description,
  flush = false,
  title,
}: {
  children: ReactNode;
  description: string;
  flush?: boolean;
  title: string;
}) {
  return (
    <section className="flex h-full min-h-0 flex-col overflow-hidden">
      <div className="border-b border-line px-5 py-2.5">
        <h2 className="text-[11px] uppercase tracking-[0.04em] text-fg-3">{title}</h2>
        <p className="mt-0.5 text-xs text-fg-2">{description}</p>
      </div>
      <div className={flush ? 'flex min-h-0 flex-1 flex-col overflow-hidden' : 'min-h-0 flex-1 overflow-auto p-4'}>
        {children}
      </div>
    </section>
  );
}
