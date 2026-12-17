import { useRef, useState, type ButtonHTMLAttributes, type Ref } from 'react';
import { Link } from 'react-router-dom';
import { Download, PanelRight, RotateCcw, Sparkles, Zap } from 'lucide-react';
import type { Trace } from '../../api/client';
import { UnverifiedPill } from '../../components/DataState';
import { Chip } from '../../components/DebuggerKit';
import { CopyIconButton } from '../../components/trace/CopyIconButton';
import { formatModelUsage, summarizeModels } from '../../components/trace/traceSummary';
import { hasRecordedUsage } from '../../components/trace/traceSteps';
import { DateTime } from '../../components/ui/DateTime';
import { PageHeader, PageHeaderStats } from '../../components/ui/PageHeader';
import { StatusPill } from '../../components/ui/StatusPill';
import { UnavailableDuration } from '../../components/ui/UnavailableDuration';
import { SessionName, TraceName } from '../../components/ui/TraceName';
import {
  formatCost,
  formatDerivedDuration,
  getTraceTiming,
  sessionLabel,
} from '../../utils/format';
import { shortcutLabel } from '../../utils/platform';
import { appendProjectToPath } from '../../utils/projectSearchParams';
import { EngineWaitStateSummary } from './TraceDetailChrome';
import { TraceLineageBreadcrumb } from './TraceLineagePanels';
import { useTraceDetailWorkspace } from './traceDetailWorkspaceContext';

function returnLabel(returnTo: string): string {
  if (returnTo.startsWith('/sessions/')) return 'Session';
  if (returnTo.startsWith('/engine/runs')) return 'Engine Runs';
  return 'Traces';
}

function HeaderButton({
  buttonRef,
  children,
  className = '',
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { buttonRef?: Ref<HTMLButtonElement> }) {
  return (
    <button
      ref={buttonRef}
      type="button"
      {...props}
      className={`inline-flex h-7 items-center gap-1.5 rounded-[3px] border border-line-strong px-2.5 text-xs text-fg-2 hover:bg-hover hover:text-fg aria-disabled:cursor-not-allowed aria-disabled:opacity-50 ${className}`}
    >
      {children}
    </button>
  );
}

const RUN_LINK_CLASSES =
  'inline-flex items-center rounded-[3px] border border-line-strong px-2.5 py-1 text-xs text-fg-2 hover:bg-hover hover:text-fg';

/** Trace identity, status, start time, the stats strip, lineage, and page actions. */
export function TraceDetailHeader({
  copilot,
  isDesktop,
  isNarrow,
  isTraceContextOpen,
  lineageChain,
  lineageLoading,
  onShowReplay,
  onToggleTraceContext,
  replayPreviewEnabled,
}: {
  /** The copilot button. Unset when the server has no AI features. */
  copilot?: { buttonRef: Ref<HTMLButtonElement>; isOpen: boolean; onToggle: () => void };
  isDesktop: boolean;
  isNarrow: boolean;
  isTraceContextOpen: boolean;
  lineageChain: Trace[];
  lineageLoading: boolean;
  onShowReplay: () => void;
  onToggleTraceContext: () => void;
  replayPreviewEnabled: boolean;
}) {
  const { buildCopyTraceUrl, exportTrace, nowMs, projectId, returnTo, spans, timelineStatus, trace } =
    useTraceDetailWorkspace();
  const [isExporting, setIsExporting] = useState(false);
  const [exportError, setExportError] = useState<string | null>(null);
  // Set at once on a click, so a second click before the next render does nothing.
  const exportingRef = useRef(false);

  // The export waits while the events load, so the button shows that it is busy.
  // It stays enabled (aria-disabled), so keyboard focus stays on it.
  const handleExport = async () => {
    if (exportingRef.current) {
      return;
    }
    exportingRef.current = true;
    setExportError(null);
    setIsExporting(true);
    const error = await exportTrace();
    exportingRef.current = false;
    setIsExporting(false);
    setExportError(error);
  };

  const label = returnLabel(returnTo);
  const status = timelineStatus ?? trace.status;
  const durationMs = getTraceTiming({ ...trace, status }, nowMs).durationMs;
  const failedSteps = spans.filter((span) => span.status === 'FAILED').length;
  const models = summarizeModels(spans);
  const totalTokens = (trace.total_tokens_in ?? 0) + (trace.total_tokens_out ?? 0);
  const externalTraceId = trace.trace_id ?? trace.id;

  const stats = [
    {
      label: 'Duration',
      value:
        durationMs == null ? (
          <UnavailableDuration />
        ) : (
          <span title="Computed from the trace start and end timestamps.">
            {formatDerivedDuration(durationMs)}
          </span>
        ),
    },
    {
      label: 'Steps',
      value: (
        <>
          {spans.length}
          {failedSteps > 0 ? <span className="text-err"> · {failedSteps} failed</span> : null}
        </>
      ),
    },
    ...(hasRecordedUsage(trace)
      ? [
          { label: 'Tokens', value: totalTokens.toLocaleString('en-US') },
          { label: 'Cost', value: formatCost(trace.total_cost_usd) },
        ]
      : [
          {
            label: 'Usage',
            value: (
              <UnverifiedPill title="Token and cost totals are absent or zero, so this trace cannot prove its usage.">
                Usage not verified
              </UnverifiedPill>
            ),
          },
        ]),
    ...(models.length > 0 ? [{ label: 'Models', value: formatModelUsage(models) }] : []),
    ...(trace.session_id
      ? [
          {
            label: 'Session',
            value: (
              <Link
                to={appendProjectToPath(`/sessions/${trace.session_id}`, projectId)}
                aria-label={`Open session ${sessionLabel(undefined, trace.session_external_id ?? trace.session_id)}`}
                className="text-accent hover:underline"
              >
                <SessionName externalId={trace.session_external_id ?? trace.session_id} />
              </Link>
            ),
          },
        ]
      : []),
    ...(trace.user_id ? [{ label: 'User', value: trace.user_id }] : []),
  ];

  const continuedFrom = trace.engine?.continued_from_trace_id;
  const continuedTo = trace.engine?.continued_to_trace_id;

  return (
    <PageHeader
      breadcrumbs={[
        { label, to: returnTo, ariaLabel: `← ${label}` },
        {
          mono: true,
          label: (
            <span className="inline-flex max-w-full items-center gap-1">
              <span className="truncate">{externalTraceId}</span>
              <CopyIconButton aria-label="Copy Trace URL" getValue={buildCopyTraceUrl} />
            </span>
          ),
        },
      ]}
      actions={
        <>
          {copilot ? (
            <HeaderButton
              aria-expanded={copilot.isOpen}
              aria-keyshortcuts="Meta+I Control+I"
              buttonRef={copilot.buttonRef}
              title={`Ask about this trace (${shortcutLabel('I')})`}
              onClick={copilot.onToggle}
            >
              <Sparkles aria-hidden="true" className="h-3.5 w-3.5" />
              Copilot
            </HeaderButton>
          ) : null}
          {replayPreviewEnabled ? (
            <HeaderButton onClick={onShowReplay}>
              <RotateCcw aria-hidden="true" className="h-3.5 w-3.5" />
              Replay
            </HeaderButton>
          ) : null}
          {exportError ? (
            <span
              role="alert"
              className="rounded-[3px] border border-err-line bg-err-bg px-2.5 py-1 text-xs text-err"
            >
              Not exported. Error loading events: {exportError}
            </span>
          ) : null}
          <HeaderButton aria-disabled={isExporting || undefined} onClick={handleExport}>
            <Download aria-hidden="true" className="h-3.5 w-3.5" />
            {isExporting ? 'Exporting…' : 'Export JSON'}
          </HeaderButton>
          <HeaderButton
            aria-expanded={isTraceContextOpen}
            aria-label="Trace Context"
            onClick={onToggleTraceContext}
          >
            <PanelRight aria-hidden="true" className="h-3.5 w-3.5" />
            {isNarrow ? null : isTraceContextOpen ? 'Hide context' : 'Trace context'}
          </HeaderButton>
        </>
      }
      status={<StatusPill boxed status={status} />}
      title={<TraceName name={trace.name} />}
      description={
        <span className="inline-flex flex-wrap items-center gap-x-1.5 gap-y-1 text-[13px]">
          <DateTime value={trace.started_at} />
          <span aria-hidden="true">·</span>
          <DateTime relative value={trace.started_at} />
          {trace.engine ? (
            <Chip icon={Zap} className="ml-1">
              {trace.engine.definition_name}
            </Chip>
          ) : null}
          {trace.run_id ? (
            <Link
              to={appendProjectToPath(`/engine/runs?run=${trace.run_id}`, projectId)}
              className="ml-1 text-accent hover:underline"
            >
              Open run
            </Link>
          ) : null}
        </span>
      }
    >
      <PageHeaderStats items={stats} />
      {isDesktop ? (
        <TraceLineageBreadcrumb
          chain={lineageChain}
          isLoading={lineageLoading}
          projectId={projectId}
          returnTo={returnTo}
          trace={trace}
        />
      ) : null}
      {continuedFrom || continuedTo ? (
        <div className="flex flex-wrap gap-2">
          {continuedFrom ? (
            <Link
              to={appendProjectToPath(`/traces/${continuedFrom}`, projectId)}
              state={{ returnTo }}
              className={RUN_LINK_CLASSES}
            >
              ← Previous run
            </Link>
          ) : null}
          {continuedTo ? (
            <Link
              to={appendProjectToPath(`/traces/${continuedTo}`, projectId)}
              state={{ returnTo }}
              className={RUN_LINK_CLASSES}
            >
              Next run →
            </Link>
          ) : null}
        </div>
      ) : null}
      {trace.engine?.status === 'WAITING' ? <EngineWaitStateSummary engine={trace.engine} /> : null}
    </PageHeader>
  );
}
