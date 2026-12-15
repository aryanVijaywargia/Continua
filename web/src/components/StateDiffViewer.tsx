import { JsonViewer } from './JsonViewer';
import { DateTime } from './ui/DateTime';
import { StepName } from './ui/TraceName';
import {
  formatInlineSemanticValue,
  isStructuredSemanticValue,
} from '../utils/eventSemantics';
import type { ExtractedStateChange } from '../utils/stateChanges';

interface StateDiffViewerProps {
  changes: ExtractedStateChange[];
}

const FALLBACK_NAMESPACE_LABEL = 'General';

export function StateDiffViewer({ changes }: StateDiffViewerProps) {
  const groups = groupStateChanges(changes);

  return (
    <section className="flex flex-col gap-3">
      <div>
        <h2 className="text-[11px] uppercase tracking-[0.04em] text-fg-3">State</h2>
        <p className="mt-0.5 text-xs text-fg-2">Structured state transitions grouped by namespace.</p>
      </div>

      {changes.length === 0 ? (
        <div className="rounded-[3px] border border-dashed border-line-strong px-4 py-5 text-[13px] text-fg-3">
          No structured state changes recorded for this trace.
        </div>
      ) : (
        <div className="flex flex-col gap-4">
          {groups.map(([namespace, namespaceChanges]) => (
            <div key={namespace}>
              <h3 className="font-mono text-[11px] uppercase tracking-[0.04em] text-fg-3">
                {namespace}
              </h3>
              <div className="mt-1.5 flex flex-col gap-2">
                {namespaceChanges.map((change) => (
                  <StateChangeCard key={change.event.id} change={change} />
                ))}
              </div>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

function StateChangeCard({ change }: { change: ExtractedStateChange }) {
  const usesStructuredView =
    isStructuredSemanticValue(change.oldValue) ||
    isStructuredSemanticValue(change.newValue);

  return (
    <div className="rounded-[3px] border border-line bg-ground px-3 py-2.5">
      <div className="font-mono text-[13px] font-medium text-fg">{change.key}</div>
      <div className="mt-0.5 text-xs text-fg-3">
        <StepName name={change.event.span_name ?? change.event.span_id ?? 'Trace'} />
        {' · '}
        <DateTime value={change.event.timestamp} />
      </div>

      {usesStructuredView ? (
        <div className="mt-2.5 grid gap-3 lg:grid-cols-2">
          <StructuredValuePanel label="Old value" value={change.oldValue} />
          <StructuredValuePanel label="New value" value={change.newValue} />
        </div>
      ) : (
        <div className="mt-2.5 flex flex-wrap items-center gap-2">
          <InlineValuePill>{formatInlineSemanticValue(change.oldValue)}</InlineValuePill>
          <span className="text-fg-3">→</span>
          <InlineValuePill tone="accent">
            {formatInlineSemanticValue(change.newValue)}
          </InlineValuePill>
        </div>
      )}
    </div>
  );
}

function StructuredValuePanel({
  label,
  value,
}: {
  label: string;
  value: unknown;
}) {
  return (
    <div>
      <div className="mb-1.5 text-[11px] uppercase tracking-[0.04em] text-fg-3">
        {label}
      </div>
      {isStructuredSemanticValue(value) ? (
        <JsonViewer data={value} className="max-h-64 overflow-y-auto" />
      ) : (
        <div className="rounded-[3px] border border-line bg-code px-2.5 py-1.5 font-mono text-xs text-fg-2">
          {formatInlineSemanticValue(value)}
        </div>
      )}
    </div>
  );
}

function InlineValuePill({
  children,
  tone = 'neutral',
}: {
  children: string;
  tone?: 'neutral' | 'accent';
}) {
  return (
    <span
      className={`rounded-[3px] border px-1.5 py-0.5 font-mono text-xs ${
        tone === 'accent'
          ? 'border-[var(--c-accent-border)] bg-accent-bg text-accent'
          : 'border-line-strong bg-code text-fg-2'
      }`}
    >
      {children}
    </span>
  );
}

function groupStateChanges(changes: ExtractedStateChange[]) {
  const grouped = new Map<string, ExtractedStateChange[]>();

  for (const change of changes) {
    const namespace = change.namespace ?? FALLBACK_NAMESPACE_LABEL;
    const current = grouped.get(namespace) ?? [];
    current.push(change);
    grouped.set(namespace, current);
  }

  return Array.from(grouped.entries());
}
