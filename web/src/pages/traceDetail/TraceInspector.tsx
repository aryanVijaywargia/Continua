import { useMemo, useState, type ReactNode, type RefObject } from 'react';
import { Link } from 'react-router-dom';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { AlertTriangle, ArrowLeft, Braces, ChevronDown, ChevronRight, X } from 'lucide-react';
import {
  fetchSpanPayload,
  type PayloadRef,
  type Span,
  type SpanWithPayload,
} from '../../api/client';
import { DerivedTag } from '../../components/DataState';
import { Btn, Chip } from '../../components/DebuggerKit';
import { PayloadInspector } from '../../components/PayloadInspector';
import { RetrySafetyDetail } from '../../components/RetrySafetyBadge';
import { SpanDetail } from '../../components/SpanDetail';
import { StateDiffViewer } from '../../components/StateDiffViewer';
import { TruncationBanner } from '../../components/TruncationBanner';
import { ChatMessagesView } from '../../components/trace/ChatMessagesView';
import { ClampedContent } from '../../components/trace/ClampedContent';
import { CopyIconButton } from '../../components/trace/CopyIconButton';
import { toChatMessages } from '../../components/trace/chatMessages';
import { ReadablePayloadView } from '../../components/trace/ReadablePayloadView';
import {
  isNotClosedStep,
  NOT_CLOSED_TITLE,
  UNKNOWN_DURATION,
  type StepDuration,
} from '../../components/trace/traceSteps';
import { countAttempts, formatStartOffset } from '../../components/trace/traceSummary';
import type { StepDurations } from '../../components/trace/useStepDurations';
import { DateTime } from '../../components/ui/DateTime';
import { SpanKindTag } from '../../components/ui/SpanKindTag';
import { StatusPill } from '../../components/ui/StatusPill';
import { TabPanel, Tabs, type TabItem } from '../../components/ui/Tabs';
import { SessionName, StepName } from '../../components/ui/TraceName';
import {
  formatBytes,
  formatCost,
  formatDerivedDuration,
  formatTokens,
  getTraceTiming,
} from '../../utils/format';
import { appendProjectToPath } from '../../utils/projectSearchParams';
import type { RetrySafetyAssessment } from '../../utils/retrySafety';
import { indentedJson } from '../../utils/safeJson';
import { extractStateChanges } from '../../utils/stateChanges';
import { StepEdits } from '../journalRuns/EditedArguments';
import { RunStepStatus, RunStepTraits } from '../journalRuns/RunStepParts';
import { useFullPayload } from '../journalRuns/useFullPayload';
import { useJournalRun } from '../journalRuns/useJournalRun';
import { CompactPayloadInspector, InspectorEmptyState } from './CompactPayloadInspector';
import { queryErrorMessage } from './queryError';
import { TimelineNotLoaded } from './TimelineNotLoaded';
import { TraceStatePanels } from './TraceStatePanels';
import { useTraceDetailWorkspace } from './traceDetailWorkspaceContext';

export const SELECT_STEP_HINT =
  'Select a step to see its payload, attributes, events, and state changes.';

/**
 * The right-hand inspector. With no step selected it summarises the trace;
 * with a step selected it shows that step's payload, attributes, events,
 * state diff, and error.
 */
export function TraceInspector({
  durations,
  headingRef,
  onBack,
}: {
  durations: StepDurations;
  /** Gets the heading of the selected step, which can take the focus. */
  headingRef?: RefObject<HTMLHeadingElement>;
  /** Narrow layouts pass this to return to the step list. */
  onBack?: () => void;
}) {
  const { selectedSpan } = useTraceDetailWorkspace();

  return (
    <aside aria-label="Inspector" className="flex h-full min-h-0 flex-col overflow-hidden bg-panel">
      {selectedSpan ? (
        <StepInspector
          key={selectedSpan.span_id}
          duration={durations.byId.get(selectedSpan.span_id) ?? UNKNOWN_DURATION}
          headingRef={headingRef}
          onBack={onBack}
          span={selectedSpan}
        />
      ) : (
        <TraceSummaryInspector />
      )}
    </aside>
  );
}

function SectionLabel({ action, children }: { action?: ReactNode; children: ReactNode }) {
  return (
    <div className="mb-1.5 flex items-center gap-2">
      <h3 className="flex-1 text-[11px] uppercase tracking-[0.04em] text-fg-3">{children}</h3>
      {action}
    </div>
  );
}

function KeyValueRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[6.5rem_minmax(0,1fr)] items-center gap-3 py-1 text-xs">
      <dt className="text-fg-3">{label}</dt>
      <dd className="m-0 min-w-0 break-words text-fg">{children}</dd>
    </div>
  );
}

function TraceSummaryInspector() {
  const { projectId, returnTo, trace } = useTraceDetailWorkspace();
  const [detailsOpen, setDetailsOpen] = useState(true);
  const hasInput = trace.input !== undefined && trace.input !== null;
  const hasOutput = trace.output !== undefined && trace.output !== null;
  const externalTraceId = trace.trace_id ?? trace.id;

  return (
    // relative: absolutely positioned content (such as sr-only text) stays inside this scroller.
    <div className="relative min-h-0 flex-1 space-y-5 overflow-y-auto px-4 py-3.5">
      <p className="text-xs text-fg-2">{SELECT_STEP_HINT}</p>

      <TraceStatePanels />

      <section>
        <SectionLabel>Trace request</SectionLabel>
        <TruncationBanner
          title="Trace request"
          truncated={trace.input_truncated}
          originalSizeBytes={trace.input_original_size_bytes}
          reason={trace.input_truncation_reason}
        />
        {hasInput ? (
          <PayloadValue label="trace request" value={trace.input} showRaw={false} />
        ) : (
          <InspectorEmptyState>No request payload was recorded for this trace.</InspectorEmptyState>
        )}
      </section>

      <section>
        <SectionLabel>Result</SectionLabel>
        <TruncationBanner
          title="Result"
          truncated={trace.output_truncated}
          originalSizeBytes={trace.output_original_size_bytes}
          reason={trace.output_truncation_reason}
        />
        {hasOutput ? (
          <PayloadValue label="result" value={trace.output} showRaw={false} />
        ) : (
          <InspectorEmptyState>No result payload was recorded for this trace.</InspectorEmptyState>
        )}
      </section>

      <section className="border-t border-line pt-3">
        <button
          type="button"
          aria-expanded={detailsOpen}
          onClick={() => setDetailsOpen((open) => !open)}
          className="flex w-full items-center gap-1.5 text-[11px] uppercase tracking-[0.04em] text-fg-3 hover:text-fg"
        >
          {detailsOpen ? (
            <ChevronDown aria-hidden="true" className="h-3.5 w-3.5" />
          ) : (
            <ChevronRight aria-hidden="true" className="h-3.5 w-3.5" />
          )}
          Details
        </button>
        {detailsOpen ? (
          <dl className="mt-2">
            <KeyValueRow label="Trace ID">
              <span className="inline-flex max-w-full items-center gap-1">
                <span className="truncate font-mono">{externalTraceId}</span>
                <CopyIconButton aria-label="Copy trace ID" getValue={() => externalTraceId} />
              </span>
            </KeyValueRow>
            <KeyValueRow label="Session">
              {trace.session_id ? (
                <Link
                  to={appendProjectToPath(`/sessions/${trace.session_id}`, projectId)}
                  state={{ returnTo }}
                  className="font-mono text-accent hover:underline"
                >
                  <SessionName externalId={trace.session_external_id ?? trace.session_id} />
                </Link>
              ) : (
                <span className="text-fg-3">No session</span>
              )}
            </KeyValueRow>
            <KeyValueRow label="Started">
              <DateTime className="font-mono" value={trace.started_at} />
            </KeyValueRow>
            <KeyValueRow label="Ended">
              {getTraceTiming(trace).running ? (
                <span className="font-mono">
                  {trace.run_status === 'inactive' ? 'Not ended' : 'Still running'}
                </span>
              ) : (
                <DateTime className="font-mono" value={trace.ended_at} />
              )}
            </KeyValueRow>
            {trace.user_id ? (
              <KeyValueRow label="User">
                <span className="font-mono">{trace.user_id}</span>
              </KeyValueRow>
            ) : null}
            {trace.environment ? (
              <KeyValueRow label="Environment">{trace.environment}</KeyValueRow>
            ) : null}
            {trace.release ? <KeyValueRow label="Release">{trace.release}</KeyValueRow> : null}
            {trace.tags && trace.tags.length > 0 ? (
              <KeyValueRow label="Tags">
                <span className="flex flex-wrap gap-1">
                  {trace.tags.map((tag) => (
                    <Chip key={tag}>{tag}</Chip>
                  ))}
                </span>
              </KeyValueRow>
            ) : null}
          </dl>
        ) : null}
      </section>
    </div>
  );
}

type StepTab = 'payload' | 'attributes' | 'events' | 'state' | 'error';
const STEP_TABS_ID = 'step-inspector';
type PayloadLoadState = 'loading' | 'error' | 'ready';

function StepInspector({
  duration,
  headingRef,
  onBack,
  span,
}: {
  duration: StepDuration;
  headingRef?: RefObject<HTMLHeadingElement>;
  onBack?: () => void;
  span: Span;
}) {
  const {
    clearSelection,
    events,
    retrySafetyAnalysis,
    selectSpanAndShowDetails,
    selectedBreadcrumbPath,
    spanIndex,
    spans,
    projectId,
    timelineLoad,
    timelineStatus,
    trace,
    traceId,
  } = useTraceDetailWorkspace();
  const payloadQuery = useQuery({
    // The span list omits payloads, so load them for the selected span only.
    // Status and presence flags in the key refetch them when a live span changes.
    queryKey: [
      'span-payload',
      traceId,
      span.id,
      projectId ?? null,
      span.status,
      span.has_input,
      span.has_output,
    ],
    queryFn: () => fetchSpanPayload(traceId, span.id, projectId),
    placeholderData: keepPreviousData,
    refetchOnWindowFocus: false,
  });
  const detail: SpanWithPayload = { ...span, ...payloadQuery.data };
  // The step of the run that this span shows, if the trace is a run's.
  const runStep = useJournalRun(trace.run_id).data?.steps.find(
    (step) => step.span_id === span.span_id
  );
  const payloadLoadState: PayloadLoadState = payloadQuery.data
    ? 'ready'
    : payloadQuery.isError
      ? 'error'
      : 'loading';
  const isFailed = span.status === 'FAILED';
  const notClosed = isNotClosedStep(span, getTraceTiming(trace).running);
  // Null until the user picks a tab. This component is keyed by span, so
  // each newly selected step starts on its own default tab.
  const [pickedTab, setPickedTab] = useState<StepTab | null>(null);
  const [showRaw, setShowRaw] = useState(false);
  const spanEvents = useMemo(
    () => events.filter((event) => event.span_id === span.span_id && event.source === 'explicit'),
    [events, span.span_id]
  );
  const stateChanges = useMemo(() => extractStateChanges(spanEvents), [spanEvents]);
  const totalTokens = (span.tokens_in ?? 0) + (span.tokens_out ?? 0);
  const hasCost = (span.cost_usd ?? 0) > 0;
  const startOffset = formatStartOffset(span, trace.started_at);
  const tabs: Array<TabItem<StepTab>> = [
    { id: 'payload', label: 'Payload' },
    { id: 'attributes', label: 'Attributes' },
    { id: 'events', label: 'Events', count: timelineLoad.hasSnapshot ? spanEvents.length : undefined },
    { id: 'state', label: 'State diff', count: stateChanges.length || undefined },
    ...(isFailed ? [{ id: 'error' as const, label: 'Error' }] : []),
  ];
  // A failed step opens on its events, where the error sits in context, or on
  // its Error tab when it has no events. Events can load after the first
  // render, so the default follows the data until the user picks a tab.
  const defaultTab: StepTab = isFailed ? (spanEvents.length > 0 ? 'events' : 'error') : 'payload';
  const activeTab =
    pickedTab !== null && tabs.some((tab) => tab.id === pickedTab) ? pickedTab : defaultTab;
  const hasPayload = detail.input !== undefined || detail.output !== undefined;

  return (
    <>
      <div className="flex flex-col gap-2 border-b border-line px-4 py-3">
        {onBack ? (
          <button
            type="button"
            onClick={onBack}
            className="inline-flex items-center gap-1 self-start text-xs text-fg-2 hover:text-accent"
          >
            <ArrowLeft aria-hidden="true" className="h-3.5 w-3.5" />
            Back to steps
          </button>
        ) : null}
        <div className="flex items-center gap-2">
          <SpanKindTag boxed kind={span.kind} />
          <h2
            ref={headingRef}
            tabIndex={-1}
            className="m-0 min-w-0 flex-1 truncate font-mono text-sm font-medium text-fg"
          >
            <StepName name={span.name} />
          </h2>
          {runStep?.status === 'in_doubt' ? (
            // The span stays open: nobody knows if the call ended.
            <RunStepStatus step={runStep} />
          ) : (
            <StatusPill
              status={notClosed ? 'NOT_CLOSED' : span.status}
              label={span.status === 'COMPLETED' ? 'OK' : undefined}
              className="text-xs"
            />
          )}
          {onBack ? null : (
            <button
              type="button"
              aria-label="Close step"
              title="Show the trace summary"
              onClick={clearSelection}
              className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg"
            >
              <X aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-x-3.5 gap-y-1 font-mono text-xs text-fg-2">
          <span className="inline-flex items-center gap-1.5">
            {formatDerivedDuration(duration.ms)}
            {duration.derived ? (
              <DerivedTag
                label="duration derived"
                title={notClosed ? NOT_CLOSED_TITLE : undefined}
              />
            ) : null}
          </span>
          {startOffset ? <span>start {startOffset}</span> : null}
          {runStep ? (
            <>
              <span>run step {runStep.seq}</span>
              <RunStepTraits step={runStep} />
            </>
          ) : null}
          {span.model ? <span>{span.model}</span> : null}
          {totalTokens > 0 || hasCost ? (
            <span>
              {[
                totalTokens > 0 ? `${formatTokens(totalTokens)} tok` : null,
                hasCost ? formatCost(span.cost_usd) : null,
              ]
                .filter(Boolean)
                .join(' · ')}
            </span>
          ) : null}
        </div>
        {span.error_message ? (
          <p
            className={`truncate font-mono text-xs ${isFailed ? 'text-err' : 'text-fg-2'}`}
            title={span.error_message}
          >
            {span.error_message.split('\n')[0]}
          </p>
        ) : null}
      </div>

      <div className="flex items-center border-b border-line px-3">
        <Tabs
          idPrefix={STEP_TABS_ID}
          label="Step inspector"
          size="sm"
          tabs={tabs}
          value={activeTab}
          onChange={setPickedTab}
        />
        {activeTab === 'payload' && hasPayload ? (
          <button
            type="button"
            aria-pressed={showRaw}
            onClick={() => setShowRaw((value) => !value)}
            className={`ml-auto inline-flex h-6 shrink-0 items-center gap-1 rounded-[3px] border px-2 text-[11px] ${
              showRaw ? 'border-line-strong bg-sel text-fg' : 'border-line-strong text-fg-2 hover:text-fg'
            }`}
          >
            <Braces aria-hidden="true" className="h-3 w-3" />
            Raw JSON
          </button>
        ) : null}
      </div>

      <TabPanel
        className="relative min-h-0 flex-1 overflow-y-auto px-4 py-3.5"
        id={activeTab}
        idPrefix={STEP_TABS_ID}
      >
        {activeTab === 'payload' ? (
          <div className="flex flex-col gap-4">
            <PayloadSection
              emptyLabel="No input payload was recorded for this step."
              hasPayload={span.has_input}
              loadState={payloadLoadState}
              showRaw={showRaw}
              title="Input"
              journalRef={span.input_truncated ? runStep?.input : undefined}
              truncation={
                <TruncationBanner
                  title="Input payload"
                  truncated={span.input_truncated}
                  originalSizeBytes={span.input_original_size_bytes}
                  reason={span.input_truncation_reason}
                />
              }
              value={detail.input}
            />
            {runStep?.effective_input ? (
              <section aria-label="Edited arguments" className="grid gap-1.5">
                <h3 className="m-0 text-xs font-medium">A person edited the arguments</h3>
                <StepEdits step={runStep} />
              </section>
            ) : null}
            <PayloadSection
              emptyLabel={
                isFailed
                  ? 'No output was recorded. The step failed: see the Error tab.'
                  : 'No output payload was recorded for this step.'
              }
              hasPayload={span.has_output}
              loadState={payloadLoadState}
              showRaw={showRaw}
              title="Output"
              journalRef={span.output_truncated ? runStep?.output : undefined}
              truncation={
                <TruncationBanner
                  title="Output payload"
                  truncated={span.output_truncated}
                  originalSizeBytes={span.output_original_size_bytes}
                  reason={span.output_truncation_reason}
                />
              }
              value={detail.output}
            />
          </div>
        ) : null}

        {activeTab === 'attributes' ? (
          <SpanDetail
            variant="details"
            span={detail}
            breadcrumbPath={selectedBreadcrumbPath}
            onSelectSpan={selectSpanAndShowDetails}
            spanIndex={spanIndex}
            events={events}
          />
        ) : null}

        {activeTab === 'events' ? (
          spanEvents.length > 0 ? (
            <ol aria-label="Step events" className="flex flex-col gap-2">
              {spanEvents.map((event) => (
                <li key={event.id} className="rounded-[3px] border border-line bg-ground px-3 py-2 text-xs">
                  <div className="flex items-center justify-between gap-3">
                    <span
                      className={`font-mono ${event.level === 'error' ? 'text-err' : event.level === 'warning' ? 'text-warn' : 'text-fg'}`}
                    >
                      {event.event_type}
                    </span>
                    <DateTime className="font-mono text-fg-3" value={event.timestamp} />
                  </div>
                  {event.message ? <p className="mt-1 whitespace-pre-wrap break-words text-fg-2">{event.message}</p> : null}
                  {event.payload !== undefined ? (
                    <div className="mt-1.5">
                      <CompactPayloadInspector value={event.payload} />
                    </div>
                  ) : null}
                </li>
              ))}
            </ol>
          ) : timelineLoad.hasSnapshot ? (
            <InspectorEmptyState>
              No events were recorded for this step.
              {isFailed ? ' The error message is on the Error tab.' : null}
            </InspectorEmptyState>
          ) : (
            <TimelineNotLoaded />
          )
        ) : null}

        {activeTab === 'state' ? (
          stateChanges.length > 0 ? (
            <StateDiffViewer changes={stateChanges} />
          ) : timelineLoad.hasSnapshot ? (
            <InspectorEmptyState>No state changes were recorded for this step.</InspectorEmptyState>
          ) : (
            <TimelineNotLoaded />
          )
        ) : null}

        {activeTab === 'error' ? (
          <StepErrorPane
            attempts={countAttempts(spans, span)}
            retrySafety={retrySafetyAnalysis?.spanAssessments.get(span.span_id) ?? null}
            retrySafetyNotLoaded={timelineStatus === 'FAILED' && !timelineLoad.hasSnapshot}
            span={span}
          />
        ) : null}
      </TabPanel>
    </>
  );
}

function StepErrorPane({
  attempts,
  retrySafety,
  retrySafetyNotLoaded,
  span,
}: {
  attempts: number;
  retrySafety: RetrySafetyAssessment | null;
  /** The trace failed, but the events that retry safety reads are not loaded. */
  retrySafetyNotLoaded: boolean;
  span: Span;
}) {
  return (
    <div className="flex flex-col gap-3.5">
      <div className="flex flex-col gap-1.5 rounded-[3px] border border-err-line bg-err-bg px-3 py-2.5">
        <div className="flex items-center gap-1.5 font-medium text-err">
          <AlertTriangle aria-hidden="true" className="h-4 w-4" strokeWidth={1.5} />
          Error
        </div>
        <pre className="m-0 whitespace-pre-wrap break-words font-mono text-xs leading-5 text-fg">
          {span.error_message ?? 'The step failed without an error message.'}
        </pre>
      </div>
      {attempts > 1 ? (
        <p className="text-xs text-fg-2">
          This step ran {attempts} times: back-to-back steps with the same name under the same
          parent count as attempts when the earlier ones failed.
        </p>
      ) : null}
      {retrySafety ? (
        <RetrySafetyDetail assessment={retrySafety} title="Retry safety" />
      ) : retrySafetyNotLoaded ? (
        <p className="text-xs text-fg-3">Retry safety is not known until the events load.</p>
      ) : (
        <p className="text-xs text-fg-3">Retry safety is assessed only when the whole trace failed.</p>
      )}
    </div>
  );
}

function PayloadValue({ label, showRaw, value }: { label: string; showRaw: boolean; value: unknown }) {
  const messages = useMemo(() => toChatMessages(value), [value]);
  if (showRaw) {
    return <PayloadInspector data={value} />;
  }
  return (
    <ClampedContent label={label}>
      {messages ? <ChatMessagesView messages={messages} /> : <ReadablePayloadView value={value} />}
    </ClampedContent>
  );
}

function PayloadSection({
  emptyLabel,
  hasPayload,
  journalRef,
  loadState,
  showRaw,
  title,
  truncation,
  value: spanValue,
}: {
  emptyLabel: string;
  hasPayload: boolean;
  /** Where the journal keeps the full value that the span has only a part of. */
  journalRef?: PayloadRef;
  loadState: PayloadLoadState;
  showRaw: boolean;
  title: string;
  truncation: ReactNode;
  value: unknown;
}) {
  const full = useFullPayload(journalRef);
  const value = full.value ?? spanValue;
  let body: ReactNode;
  if (value !== undefined) {
    body = (
      <>
        {full.value === undefined ? truncation : null}
        {journalRef?.sha256 ? (
          <FullPayloadControl full={full} payloadRef={journalRef} title={title.toLowerCase()} />
        ) : null}
        <PayloadValue label={title.toLowerCase()} showRaw={showRaw} value={value} />
      </>
    );
  } else if (hasPayload && loadState === 'loading') {
    body = <InspectorEmptyState>Loading payload...</InspectorEmptyState>;
  } else if (hasPayload && loadState === 'error') {
    body = <InspectorEmptyState>Could not load this payload.</InspectorEmptyState>;
  } else {
    body = <InspectorEmptyState>{emptyLabel}</InspectorEmptyState>;
  }

  return (
    <section>
      <SectionLabel
        action={
          value !== undefined ? (
            <CopyIconButton
              aria-label={`Copy ${title.toLowerCase()}`}
              getValue={() => (typeof value === 'string' ? value : indentedJson(value))}
            />
          ) : null
        }
      >
        {title}
      </SectionLabel>
      {body}
    </section>
  );
}

/** Loads the full value of a truncated payload from the journal, and then says what it is. */
function FullPayloadControl({
  full,
  payloadRef,
  title,
}: {
  full: ReturnType<typeof useFullPayload>;
  payloadRef: PayloadRef;
  title: string;
}) {
  if (full.value !== undefined) {
    return (
      <p role="status" className="mb-2 text-xs text-fg-2">
        {payloadRef.truncated
          ? `The original ${title} was over 8 MiB. The journal keeps only its start, as "preview".`
          : `Full ${title} from the run journal, ${formatBytes(payloadRef.size_bytes)}.`}
      </p>
    );
  }
  return (
    <div className="mb-2 flex flex-wrap items-center gap-2">
      <Btn disabled={full.loading} kind="secondary" size="sm" onClick={full.load}>
        {full.loading ? `Loading full ${title}...` : `Load full ${title}`}
      </Btn>
      {full.error && !full.loading ? (
        <span role="alert" className="text-xs text-err">
          Could not load it: {queryErrorMessage(full.error)}
        </span>
      ) : null}
    </div>
  );
}
