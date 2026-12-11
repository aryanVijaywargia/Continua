import { Link } from 'react-router-dom';
import type { Trace, TraceDetail } from '../../api/client';
import { ArrowRight } from 'lucide-react';
import { StatusPill } from '../../components/ui/StatusPill';
import { appendProjectToPath } from '../../utils/projectSearchParams';

const LABEL_CLASS = 'm-0 text-[11px] uppercase tracking-[0.04em] text-fg-3';
const NOTE_CLASS = 'm-0 text-xs text-fg-2';
const CHIP_CURRENT_CLASS =
  'rounded-[3px] border border-line-strong bg-sel px-2 py-0.5 font-medium text-fg';
const CHIP_LINK_CLASS =
  'rounded-[3px] border border-line px-2 py-0.5 text-fg-2 hover:bg-hover hover:text-fg';

/**
 * Lineage chrome for engine-backed traces. These stay presentational
 * (props-based): they are rendered with different data combinations — the
 * header, the mobile summary, and the trace-context drawer each feed them a
 * different chain/children slice.
 */
export function TraceLineageBreadcrumb({
  chain,
  isLoading,
  projectId,
  returnTo,
  trace,
}: {
  chain: Trace[];
  isLoading: boolean;
  projectId?: string;
  returnTo: string;
  trace: TraceDetail;
}) {
  if (!trace.engine?.parent_run_id) {
    return null;
  }

  if (!isLoading && chain.length <= 1) {
    return null;
  }

  return (
    <section>
      <p className={LABEL_CLASS}>Lineage</p>
      <nav
        aria-label="Trace lineage"
        className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs"
      >
        {chain.length > 1 ? (
          chain.map((lineageTrace, index) => {
            const isCurrent = lineageTrace.id === trace.id;
            return (
              <div
                key={lineageTrace.engine?.run_id ?? lineageTrace.id}
                className="contents"
              >
                {index > 0 ? (
                  <span className="text-fg-3">/</span>
                ) : null}
                {isCurrent ? (
                  <span aria-current="page" className={CHIP_CURRENT_CLASS}>
                    {lineageTrace.name}
                  </span>
                ) : (
                  <Link
                    to={appendProjectToPath(`/traces/${lineageTrace.id}`, projectId)}
                    state={{ returnTo }}
                    className={CHIP_LINK_CLASS}
                  >
                    {lineageTrace.name}
                  </Link>
                )}
              </div>
            );
          })
        ) : (
          <span className="text-fg-3">
            Loading lineage...
          </span>
        )}
      </nav>
    </section>
  );
}

export function TraceLineageCard({
  childTraces,
  childTracesLoading,
  framed = true,
  hasChildTracesError,
  lineageChain,
  lineageLoading,
  projectId,
  returnTo,
  showEmptyChildren = false,
  showLineageSummary = false,
  trace,
}: {
  childTraces: Trace[];
  childTracesLoading: boolean;
  framed?: boolean;
  hasChildTracesError: boolean;
  lineageChain: Trace[];
  lineageLoading: boolean;
  projectId?: string;
  returnTo: string;
  showEmptyChildren?: boolean;
  showLineageSummary?: boolean;
  trace: TraceDetail;
}) {
  const hasParent = Boolean(trace.engine?.parent_run_id);
  const hasRenderableLineage =
    showLineageSummary && hasParent && (lineageLoading || lineageChain.length > 1);
  const shouldRender =
    hasRenderableLineage ||
    childTracesLoading ||
    hasChildTracesError ||
    childTraces.length > 0 ||
    showEmptyChildren;

  if (!trace.engine || !shouldRender) {
    return null;
  }

  return (
    <section
      className={
        framed
          ? 'overflow-hidden rounded-[3px] border border-line bg-panel'
          : 'space-y-3'
      }
    >
      <h2
        className={`m-0 text-sm font-semibold text-fg ${framed ? 'border-b border-line px-4 py-2.5' : ''}`}
      >
        Child Workflows
      </h2>
      <div className={framed ? 'space-y-4 p-4' : 'space-y-4'}>
        {showLineageSummary ? (
          <TraceLineageSummaryBreadcrumb
            chain={lineageChain}
            isLoading={lineageLoading}
            projectId={projectId}
            returnTo={returnTo}
            trace={trace}
          />
        ) : null}
        <ChildWorkflowSection
          childTraces={childTraces}
          isError={hasChildTracesError}
          isLoading={childTracesLoading}
          projectId={projectId}
          returnTo={returnTo}
          showEmptyState={showEmptyChildren}
        />
      </div>
    </section>
  );
}

function TraceLineageSummaryBreadcrumb({
  chain,
  isLoading,
  projectId,
  returnTo,
  trace,
}: {
  chain: Trace[];
  isLoading: boolean;
  projectId?: string;
  returnTo: string;
  trace: TraceDetail;
}) {
  if (!trace.engine?.parent_run_id) {
    return null;
  }

  if (!isLoading && chain.length <= 1) {
    return null;
  }

  return (
    <div className="space-y-1.5">
      <p className={LABEL_CLASS}>Lineage</p>
      {chain.length > 1 ? (
        <nav
          aria-label="Trace lineage summary"
          className="flex flex-wrap items-center gap-1.5 text-xs"
        >
          {chain.map((lineageTrace, index) => {
            const isCurrent = lineageTrace.id === trace.id;
            return (
              <div
                key={lineageTrace.engine?.run_id ?? lineageTrace.id}
                className="contents"
              >
                {index > 0 ? (
                  <span className="text-fg-3">/</span>
                ) : null}
                {isCurrent ? (
                  <span className={CHIP_CURRENT_CLASS}>
                    {lineageTrace.name}
                  </span>
                ) : (
                  <Link
                    to={appendProjectToPath(`/traces/${lineageTrace.id}`, projectId)}
                    state={{ returnTo }}
                    className={`inline-flex max-w-full items-center ${CHIP_LINK_CLASS}`}
                  >
                    <span className="truncate">{lineageTrace.name}</span>
                  </Link>
                )}
              </div>
            );
          })}
        </nav>
      ) : isLoading ? (
        <p className={NOTE_CLASS}>Loading lineage...</p>
      ) : null}
    </div>
  );
}

function ChildWorkflowSection({
  childTraces,
  isError,
  isLoading,
  projectId,
  returnTo,
  showEmptyState,
}: {
  childTraces: Trace[];
  isError: boolean;
  isLoading: boolean;
  projectId?: string;
  returnTo: string;
  showEmptyState: boolean;
}) {
  return (
    <div>
      <div className="flex items-baseline justify-between gap-3">
        <p className={LABEL_CLASS}>Direct Children</p>
        {!isLoading && !isError ? (
          <span className="font-mono text-xs text-fg-3">{childTraces.length}</span>
        ) : null}
      </div>

      {isLoading ? <p className={`mt-1.5 ${NOTE_CLASS}`}>Loading child workflows...</p> : null}

      {isError ? (
        <p className={`mt-1.5 ${NOTE_CLASS}`}>
          Child workflow lineage is temporarily unavailable.
        </p>
      ) : null}

      {!isLoading && !isError && childTraces.length === 0 && showEmptyState ? (
        <p className={`mt-1.5 ${NOTE_CLASS}`}>No direct child workflows yet.</p>
      ) : null}

      {!isLoading && !isError && childTraces.length > 0 ? (
        <ul className="m-0 mt-1.5 list-none divide-y divide-line border-y border-line p-0">
          {childTraces.map((childTrace) => (
            <li key={childTrace.id}>
              <Link
                to={appendProjectToPath(`/traces/${childTrace.id}`, projectId)}
                state={{ returnTo }}
                className="group flex items-center gap-3 px-1 py-2.5 hover:bg-hover focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-accent"
              >
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2.5">
                    <span className="truncate text-sm font-medium text-fg">{childTrace.name}</span>
                    <StatusPill className="text-xs" status={childTrace.status} />
                  </div>
                  <p className="m-0 mt-0.5 truncate font-mono text-xs text-fg-3">
                    {describeChild(childTrace)}
                  </p>
                </div>
                <span className="inline-flex shrink-0 items-center gap-1 text-xs text-fg-3 group-hover:text-accent">
                  Open trace
                  <ArrowRight aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.5} />
                </span>
              </Link>
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}

function describeChild(childTrace: Trace) {
  const engine = childTrace.engine;
  const definition = engine ? `${engine.definition_name}@${engine.definition_version}` : null;
  return [engine?.child_key ?? 'child', definition].filter(Boolean).join(' · ');
}
