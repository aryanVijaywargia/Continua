import type { ReactNode } from 'react';
import type { TraceDetail } from '../../api/client';
import { Tabs, type TabItem } from '../../components/ui/Tabs';
import { describeEngineWaitState } from '../engineWaitState';

export type TraceDetailSectionId = 'execution' | 'events' | 'metrics' | 'engine' | 'replay';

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

export function TraceDetailErrorState({ children }: { children: ReactNode }) {
  return (
    <div className="app-page">
      <div className="app-alert-error">{children}</div>
    </div>
  );
}

export function TraceDetailTabs({
  activeSection,
  eventCount,
  hasEngine,
  isNarrow,
  onChange,
  replayPreviewEnabled,
}: {
  activeSection: TraceDetailSectionId;
  eventCount: number;
  hasEngine: boolean;
  /** Narrow layouts call the execution tab "Steps". */
  isNarrow: boolean;
  onChange: (section: TraceDetailSectionId) => void;
  replayPreviewEnabled: boolean;
}) {
  const tabs: Array<TabItem<TraceDetailSectionId>> = [
    { id: 'execution', label: isNarrow ? 'Steps' : 'Execution' },
    { id: 'events', label: 'Events', count: eventCount },
    { id: 'metrics', label: 'Metrics' },
    ...(hasEngine ? [{ id: 'engine' as const, label: 'Engine' }] : []),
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

export function EngineWaitStateSummary({
  engine,
}: {
  engine: NonNullable<TraceDetail['engine']>;
}) {
  const summary = describeEngineWaitState(engine.wait_state);
  if (!summary) {
    return null;
  }

  return (
    <section className="rounded-[3px] border border-[var(--c-accent-border)] bg-accent-bg px-3 py-2">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-[13px] font-medium text-accent">{summary.heading}</h2>
        <span className="font-mono text-[11px] text-fg-3">
          {engine.pending_work.pending_activity_tasks} tasks · {engine.pending_work.pending_inbox_items} inbox
        </span>
      </div>
      <p className="mt-1 text-xs leading-5 text-fg-2">{summary.detail}</p>
    </section>
  );
}

export function DefinitionVersionMismatchBanner() {
  return (
    <section className="border-b border-warn-line bg-warn-bg px-5 py-2.5 text-xs text-fg">
      <p className="text-[13px] font-medium text-warn">Definition version mismatch</p>
      <p className="mt-0.5 text-fg-2">
        This run failed because the engine definition version could not be
        matched during activation.
      </p>
    </section>
  );
}
