import { useQuery } from '@tanstack/react-query';
import { ChevronRight, Download } from 'lucide-react';
import { memo, useMemo, useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { fetchAIStepResult } from '../../api/client';
import { ToolCallIcon } from '../../components/ai/AIRun';
import { describeAIError, describeRun, KIND_LABELS, type AIToolCall } from '../../components/ai/aiRunView';
import { splitScope } from '../../components/ai/aiScope';
import type { AIChatRun } from '../../components/ai/useAIChat';
import { Btn } from '../../components/DebuggerKit';
import { JsonViewer } from '../../components/JsonViewer';
import { SegmentedToggle } from '../../components/trace/SegmentedToggle';
import { ErrorBoundary } from '../../components/ui/ErrorBoundary';
import { LoadErrorState } from '../../components/ui/PageState';
import { TabPanel, Tabs } from '../../components/ui/Tabs';
import { downloadTextFile } from '../../utils/downloadText';
import { formatDuration } from '../../utils/format';
import {
  collectEvidence,
  describeSteps,
  evidenceCsv,
  toolCalls,
  type EvidenceRow,
} from './evidence';

const TABS_ID = 'investigate-work';
const EVIDENCE_OPTIONS = [
  ['all', 'All'],
  ['cited', 'Cited'],
] as const;

/** The work behind one answer: its tool calls, and the records that they read. */
export const RunCanvas = memo(function RunCanvas({ runs }: { runs: AIChatRun[] }) {
  const [tab, setTab] = useState<'steps' | 'evidence'>('steps');
  // A new question takes the place of the picked one.
  const [picked, setPicked] = useState({ index: 0, of: 0 });
  const index = picked.of === runs.length ? picked.index : runs.length - 1;
  const run = runs.at(index);
  const view = useMemo(() => run && describeRun(run.events), [run]);
  const questions = useMemo(
    () => runs.map(({ events }) => splitScope(events[0]?.text ?? '').question),
    [runs]
  );

  if (!run || !view) {
    return (
      <p className="m-0 px-4 py-4 text-xs text-fg-3">
        The steps of an answer, and the records that it read, come here.
      </p>
    );
  }
  const calls = toolCalls(view);
  const rows = collectEvidence(view);
  return (
    <>
      <div className="flex flex-col gap-1.5 border-b border-line px-4 pt-2.5">
        {runs.length > 1 ? (
          <select
            aria-label="Question"
            className="h-7 w-full min-w-0 truncate rounded-[3px] border border-line-strong bg-panel px-1.5 text-xs text-fg"
            value={index}
            onChange={(event) => setPicked({ index: Number(event.target.value), of: runs.length })}
          >
            {questions.map((question, position) => (
              <option key={runs[position].id} value={position}>
                {position + 1}. {question}
              </option>
            ))}
          </select>
        ) : null}
        <Tabs
          idPrefix={TABS_ID}
          label="Work of the answer"
          size="sm"
          tabs={[
            { id: 'steps', label: 'Steps', count: calls.length },
            { id: 'evidence', label: 'Evidence', count: rows.length },
          ]}
          value={tab}
          onChange={setTab}
        />
      </div>
      <TabPanel key={run.id} idPrefix={TABS_ID} id={tab} className="min-h-0 flex-1 overflow-y-auto">
        {tab === 'steps' ? (
          <>
            {calls.length > 0 && Object.keys(view.filters).length > 0 ? (
              <p className="m-0 border-b border-line px-4 py-2 text-xs text-fg-3">
                Searches and counts were limited to the scope of the question.
              </p>
            ) : null}
            <StepList calls={calls} runId={run.id} running={view.running} />
          </>
        ) : (
          <Evidence rows={rows} runId={run.id} />
        )}
      </TabPanel>
    </>
  );
});

function StepList({
  calls,
  runId,
  running,
}: {
  calls: AIToolCall[];
  runId: string;
  running: boolean;
}) {
  if (calls.length === 0) {
    return (
      <p className="m-0 px-4 py-4 text-xs text-fg-3">
        {running ? 'No step yet.' : 'This answer used no tool.'}
      </p>
    );
  }
  return (
    <ol aria-label="Steps" className="m-0 flex list-none flex-col p-0">
      {calls.map((call, index) => (
        <Step key={call.seq} call={call} number={index + 1} runId={runId} stopped={!running} />
      ))}
    </ol>
  );
}

function Step({
  call,
  number,
  runId,
  stopped,
}: {
  call: AIToolCall;
  number: number;
  runId: string;
  stopped: boolean;
}) {
  const [open, setOpen] = useState(false);
  return (
    <li className="border-b border-line">
      <button
        type="button"
        aria-expanded={open}
        className="flex w-full min-w-0 items-center gap-2 px-4 py-2 text-left text-xs text-fg-2 hover:bg-hover"
        onClick={() => setOpen(!open)}
      >
        <ChevronRight
          aria-hidden="true"
          className={`h-3 w-3 shrink-0 text-fg-3 ${open ? 'rotate-90' : ''}`}
        />
        <span className="w-4 shrink-0 text-right font-mono text-[11px] text-fg-3">{number}</span>
        <ToolCallIcon call={call} stopped={stopped} />
        <span className="shrink-0 font-mono text-[11px] text-fg">{call.tool}</span>
        <bdi className={`min-w-0 flex-1 truncate ${call.failed ? 'text-err' : ''}`}>
          {call.summary}
        </bdi>
        {call.durationMs === undefined ? null : (
          <span className="shrink-0 font-mono text-[11px] text-fg-3">
            {formatDuration(call.durationMs)}
          </span>
        )}
      </button>
      {open ? (
        <div className="flex min-w-0 flex-col gap-3 px-4 pb-4 pt-1">
          <StepPart title="Arguments">
            <Arguments args={call.args} />
          </StepPart>
          {call.resultSeq === undefined ? null : (
            <StepPart title="Result, as the model got it">
              <StepResult runId={runId} seq={call.resultSeq} />
            </StepPart>
          )}
        </div>
      ) : null}
    </li>
  );
}

/** A part of a step. Its data is recorded or made by a model, so it can be too deep to show. */
function StepPart({ children, title }: { children: ReactNode; title: string }) {
  return (
    <section className="flex min-w-0 flex-col gap-1.5">
      <h3 className="m-0 text-[11px] text-fg-3">{title}</h3>
      <ErrorBoundary
        fallback={<p className="m-0 text-xs text-fg-2">The console cannot show this data.</p>}
      >
        {children}
      </ErrorBoundary>
    </section>
  );
}

function Arguments({ args }: { args: AIToolCall['args'] }) {
  return (
    <pre className="m-0 whitespace-pre-wrap rounded-[3px] border border-line bg-code p-2.5 text-[11px] text-fg [overflow-wrap:anywhere]">
      {JSON.stringify(args ?? {}, null, 2)}
    </pre>
  );
}

function StepResult({ runId, seq }: { runId: string; seq: number }) {
  const resultQuery = useQuery({
    queryKey: ['ai-step-result', runId, seq],
    queryFn: ({ signal }) => fetchAIStepResult(runId, seq, signal),
    staleTime: Infinity,
  });
  if (resultQuery.isPending) {
    return <p className="m-0 text-xs text-fg-3">Loading the result…</p>;
  }
  if (resultQuery.isError) {
    return (
      <LoadErrorState
        className=""
        retrying={resultQuery.isFetching}
        onRetry={() => void resultQuery.refetch()}
      >
        The result did not load. {describeAIError(resultQuery.error)}
      </LoadErrorState>
    );
  }
  return <JsonViewer data={resultQuery.data} />;
}

function Evidence({ rows, runId }: { rows: EvidenceRow[]; runId: string }) {
  const [shown, setShown] = useState<'all' | 'cited'>('all');
  const shownRows = shown === 'cited' ? rows.filter(({ cited }) => cited) : rows;
  return (
    <>
      <div className="flex flex-wrap items-center gap-2 px-4 py-2.5">
        <SegmentedToggle
          label="Records"
          options={EVIDENCE_OPTIONS}
          value={shown}
          onChange={setShown}
        />
        <span className="flex-1" />
        <Btn
          disabled={shownRows.length === 0}
          kind="secondary"
          leadingIcon={Download}
          size="sm"
          type="button"
          onClick={() =>
            downloadTextFile(`continua-evidence-${runId}.csv`, evidenceCsv(shownRows))
          }
        >
          Export CSV
        </Btn>
      </div>
      {shownRows.length === 0 ? (
        <p className="m-0 px-4 py-2 text-xs text-fg-3">
          {shown === 'cited' ? 'The answer cites no record.' : 'The answer read no record.'}
        </p>
      ) : (
        <EvidenceTable rows={shownRows} />
      )}
    </>
  );
}

const HEAD_CLASS =
  'sticky top-0 border-y border-line bg-code px-2 py-1.5 text-left text-[11px] font-medium text-fg-3 first:pl-4 last:pr-4';
const CELL_CLASS = 'border-b border-line px-2 py-2 align-top text-xs text-fg-2 first:pl-4 last:pr-4';

function EvidenceTable({ rows }: { rows: EvidenceRow[] }) {
  return (
    <table className="w-full border-separate border-spacing-0">
      <thead>
        <tr>
          <th className={HEAD_CLASS}>Record</th>
          <th className={HEAD_CLASS}>Status</th>
          <th className={HEAD_CLASS}>Cited</th>
          <th className={HEAD_CLASS}>Read in step</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((row) => {
          const { entity } = row;
          return (
            <tr key={row.key}>
              <td className={`${CELL_CLASS} [overflow-wrap:anywhere]`}>
                <span className="text-[11px] text-fg-3">{KIND_LABELS[entity.kind]}</span>{' '}
                <Link className="font-medium text-accent hover:underline" to={entity.url}>
                  <bdi>{entity.name || 'No name'}</bdi>
                </Link>
                <div className="font-mono text-[11px] text-fg-3">
                  <bdi>{entity.id}</bdi>
                </div>
                {entity.trace_id ? (
                  <div className="font-mono text-[11px] text-fg-3">in trace {entity.trace_id}</div>
                ) : null}
              </td>
              <td className={CELL_CLASS}>
                <bdi className={entity.status?.toLowerCase() === 'failed' ? 'text-err' : ''}>
                  {entity.status}
                </bdi>
              </td>
              <td className={CELL_CLASS}>{row.cited ? 'Yes' : 'No'}</td>
              <td className={CELL_CLASS}>{describeSteps(row)}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
