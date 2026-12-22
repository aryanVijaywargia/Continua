import { Fragment, useEffect, useMemo, useState, type ReactNode } from 'react';
import { ChevronDown, ChevronRight } from 'lucide-react';
import { Link, useLocation, useNavigate, type To } from 'react-router-dom';
import {
  isRecordNotFoundError,
  type RunDetail,
  type RunStep,
} from '../../api/client';
import { JsonViewer } from '../../components/JsonViewer';
import { PaginationControls } from '../../components/PaginationControls';
import { PageHeaderStats } from '../../components/ui/PageHeader';
import { StatusPill } from '../../components/ui/StatusPill';
import { formatCost, formatRelativeTime } from '../../utils/format';
import { PAGE_SIZE_OPTIONS, normalizeUiPageSize } from '../../utils/pagination';
import { appendProjectToPath } from '../../utils/projectSearchParams';
import { plural } from '../engineRuns/engineRunsView';
import { queryErrorMessage } from '../traceDetail/queryError';
import { ArgumentDiffTable } from './ArgumentDiffTable';
import {
  compareRuns,
  isAgentCall,
  replayedCost,
  type CompareRow,
  type Divergence,
} from './compareRuns';
import { runStepName } from './journalRunsView';
import { RunStepSummary } from './RunStepParts';
import { useStepValue } from './usePayloadValue';
import { useStepCosts, type StepCosts } from './useStepCosts';

const FIRST_DIVERGENCE_ID = 'first-divergence';
const COMPARE_PAGE_SIZE = 100;

const DIVERGENCE_REASONS: Record<Divergence, string> = {
  gate: 'The replay set has no recorded result for this write, so a divergence gate held it.',
  missed: 'The replay set has no recorded result for this call, so it ran live.',
  arguments: 'The fork made this call with other arguments.',
  only_fork: 'The source run did not make this call.',
  only_source: 'The fork ended without this call. The original also did this.',
};

function divergenceReason(divergence: Divergence, source: RunDetail): string {
  return divergence === 'only_fork' && !source.ended_at
    ? 'The source run has not made this call.'
    : DIVERGENCE_REASONS[divergence];
}

/** The steps of a row, by names that stay the same when the row gets or loses a pair. */
function stepIds({ fork, source }: CompareRow): string[] {
  return [...(fork ? [`fork:${fork.seq}`] : []), ...(source ? [`source:${source.seq}`] : [])];
}

const tagClass = 'rounded-[3px] border border-line-strong px-1.5 py-px text-[11px] text-fg-2';

/**
 * The comparison of a run and its fork. It aligns all the steps of both runs, and shows one
 * page of the rows; the URL keeps the page.
 */
export function RunComparison({
  fork,
  nowMs,
  projectId,
  runPath,
  source,
}: {
  fork: RunDetail;
  /** The time that a running step is measured up to. */
  nowMs: number;
  projectId?: string;
  runPath: (runId: string) => string;
  source: RunDetail;
}) {
  const location = useLocation();
  const navigate = useNavigate();
  const searchParams = new URLSearchParams(location.search);
  const limit = normalizeUiPageSize(searchParams.get('limit') ?? undefined, COMPARE_PAGE_SIZE);
  const offset = Math.max(0, Number.parseInt(searchParams.get('offset') ?? '', 10) || 0);
  const rows = useMemo(() => compareRuns(source, fork), [source, fork]);
  const sourceCosts = useStepCosts(source, projectId);
  const forkCosts = useStepCosts(fork, projectId);
  const firstDivergence = rows.findIndex((row) => row.divergence);
  const visible = rows.slice(offset, offset + limit);
  const replayed = fork.steps.filter((step) => step.source);
  // The steps whose rows are open. A row stays open when a poll changes the pair of its step.
  const [openSteps, setOpenSteps] = useState<ReadonlySet<string>>(new Set());
  const toggle = (ids: string[], open: boolean) =>
    setOpenSteps((current) => {
      const next = new Set(current);
      ids.forEach((id) => (open ? next.add(id) : next.delete(id)));
      return next;
    });

  // A link to the first divergence moves the view and the focus there once, never on a poll.
  useEffect(() => {
    if (location.hash === `#${FIRST_DIVERGENCE_ID}`) {
      const row = document.getElementById(FIRST_DIVERGENCE_ID);
      row?.focus({ preventScroll: true });
      row?.scrollIntoView({ block: 'center' });
    }
  }, [location.hash, location.key]);

  const pageAt = (nextOffset: number, nextLimit = limit, hash = ''): To => {
    const next = new URLSearchParams(location.search);
    next.set('offset', String(nextOffset));
    next.set('limit', String(nextLimit));
    return { pathname: location.pathname, search: next.toString(), hash };
  };

  return (
    <div className="flex flex-col gap-4 px-5 py-4 text-[13px]">
      <PageHeaderStats
        items={[
          { label: 'In both runs', value: rows.filter((row) => row.source && row.fork).length },
          { label: 'Only in the fork', value: rows.filter((row) => !row.source).length },
          {
            label: fork.ended_at ? 'Only in the source' : 'Not called so far by the fork',
            value: rows.filter((row) => !row.fork).length,
          },
          { label: 'Replayed steps', value: replayed.length },
          {
            label: 'New cost of replayed steps',
            value: newCostText(replayedCost(fork, forkCosts.bySpan), forkCosts.loading),
          },
        ]}
      />
      <DivergenceSummary
        firstTo={pageAt(
          Math.floor(firstDivergence / limit) * limit,
          limit,
          `#${FIRST_DIVERGENCE_ID}`
        )}
        fork={fork}
        nowMs={nowMs}
        row={rows[firstDivergence]}
        source={source}
        waiting={!fork.ended_at && rows.some((row) => !row.fork && row.source && isAgentCall(row.source))}
      />
      {rows.length === 0 ? (
        <p className="m-0 text-fg-2">Neither run has made a call yet.</p>
      ) : (
        <table
          aria-label="Steps of both runs"
          className="w-full table-fixed border-separate border-spacing-0 border-t border-line text-xs"
        >
          <thead>
            <tr className="text-left align-top">
              <RunHead label="Source run" path={runPath(source.id)} run={source} />
              <RunHead label="Fork" path={runPath(fork.id)} run={fork} />
            </tr>
          </thead>
          <tbody>
            {visible.map((row, index) => (
              <ComparedStep
                key={stepIds(row)[0]}
                first={offset + index === firstDivergence}
                fork={fork}
                forkCosts={forkCosts}
                nowMs={nowMs}
                open={stepIds(row).some((id) => openSteps.has(id))}
                projectId={projectId}
                row={row}
                source={source}
                sourceCosts={sourceCosts}
                onToggle={(open) => toggle(stepIds(row), open)}
              />
            ))}
          </tbody>
        </table>
      )}
      {rows.length > PAGE_SIZE_OPTIONS[0] ? (
        <PaginationControls
          currentItemCount={visible.length}
          offset={offset}
          pageSize={limit}
          total={rows.length}
          onOffsetChange={(next) => navigate(pageAt(next))}
          onPageSizeChange={(next) => navigate(pageAt(0, next))}
          onRepairOffset={(next) => navigate(pageAt(next), { replace: true })}
        />
      ) : null}
    </div>
  );
}

/** The recorded cost of replayed steps: it is not zero because they are replayed. */
function newCostText(cost: number | undefined, loading: boolean): string {
  if (cost === undefined) {
    return loading ? '…' : 'not known';
  }
  return cost === 0 ? '$0' : formatCost(cost);
}

function RunHead({ label, path, run }: { label: string; path: string; run: RunDetail }) {
  return (
    <th scope="col" className="border-b border-line-strong px-2.5 py-2 font-normal">
      <span className="flex flex-wrap items-center gap-x-2">
        <span className="font-medium text-fg">{label}</span>
        <StatusPill className="text-xs" status={run.status} />
      </span>
      <Link className="font-mono text-accent hover:underline [overflow-wrap:anywhere]" to={path}>
        {run.id}
      </Link>
      <span className="block text-fg-2">{plural(run.steps.length, 'step', 'steps')}</span>
    </th>
  );
}

/** What the page knows of the first divergence: where it is, or that there is none so far. */
function DivergenceSummary({
  firstTo,
  fork,
  nowMs,
  row,
  source,
  waiting,
}: {
  firstTo: To;
  fork: RunDetail;
  nowMs: number;
  row: CompareRow | undefined;
  source: RunDetail;
  /** The fork is open, and has not made a call of the source run. */
  waiting: boolean;
}) {
  const through = fork.replay_through_seq;
  const edited = fork.overrides?.length ?? 0;
  const step = row?.fork ?? row?.source;
  return (
    <section aria-label="First divergence" className="rounded-[3px] border border-line bg-panel px-3 py-2">
      <p className="m-0">
        {row?.divergence && step ? (
          <>
            First divergence at {row.fork ? 'fork' : 'source'} step {step.seq}{' '}
            <span className="font-mono">{runStepName(step)}</span>.{' '}
            {divergenceReason(row.divergence, source)}{' '}
            <Link className="text-accent hover:underline" to={firstTo}>
              Go to the first divergence
            </Link>
          </>
        ) : fork.status === 'armed' ? (
          'No agent has joined this fork yet, so it has no step to compare.'
        ) : fork.ended_at && source.ended_at ? (
          'No divergence: the fork made the same calls as its source run.'
        ) : (
          `No divergence so far. The ${fork.ended_at ? 'source run' : 'fork'} is still open.`
        )}
      </p>
      {waiting && fork.status !== 'armed' ? (
        <p className="m-0 mt-1 text-fg-2">
          The fork has not made every call of the source run. While it is open, that is not marked
          as a divergence, because the calls can still come.
          {fork.last_call_at
            ? ` Its last call was ${formatRelativeTime(fork.last_call_at, new Date(nowMs))}.`
            : ''}{' '}
          Only <code>continua run</code> finishes its run when the agent exits. Any other run stays
          open, also when its agent is gone, until a client finishes it.
        </p>
      ) : null}
      <p className="m-0 mt-1 text-fg-2">
        {through === undefined
          ? 'The fork replays all the steps of its source run'
          : through === 0
            ? 'The fork replays no step of its source run'
            : `The fork replays steps 1 to ${through} of its source run`}
        {edited > 0 ? `, with ${plural(edited, 'edited output', 'edited outputs')}` : ''}.
        {fork.replay_released ? ' It was released: the rest of its replay set was dropped.' : ''}
      </p>
    </section>
  );
}

function ComparedStep({
  first,
  fork,
  forkCosts,
  nowMs,
  open,
  projectId,
  row,
  source,
  sourceCosts,
  onToggle,
}: {
  first: boolean;
  fork: RunDetail;
  forkCosts: StepCosts;
  nowMs: number;
  open: boolean;
  projectId?: string;
  row: CompareRow;
  source: RunDetail;
  sourceCosts: StepCosts;
  onToggle: (open: boolean) => void;
}) {
  const seqs = [
    row.source ? `source step ${row.source.seq}` : '',
    row.fork ? `fork step ${row.fork.seq}` : '',
  ].filter(Boolean);
  const edited = fork.overrides?.some((override) => override.seq === row.fork?.source?.seq);
  const Chevron = open ? ChevronDown : ChevronRight;
  const cell = 'border-b border-line align-top';

  return (
    <Fragment>
      {first && row.divergence ? (
        <tr id={FIRST_DIVERGENCE_ID} tabIndex={-1}>
          <td
            colSpan={2}
            className="border-b border-warn-line bg-warn-bg px-2.5 py-1.5 font-medium text-warn"
          >
            First divergence: {divergenceReason(row.divergence, source)}
          </td>
        </tr>
      ) : null}
      <tr className={row.divergence ? 'bg-warn-bg' : ''}>
        <td className={cell}>
          {row.source ? (
            <StepCell costs={sourceCosts} nowMs={nowMs} projectId={projectId} run={source} step={row.source}>
              {row.source.seq === fork.replay_through_seq ? (
                <span className={tagClass} title="The fork replays the source run up to this step.">
                  Fork point
                </span>
              ) : null}
            </StepCell>
          ) : (
            <AbsentStep run={source} />
          )}
        </td>
        <td className={`${cell} border-l`}>
          {row.fork ? (
            <StepCell costs={forkCosts} nowMs={nowMs} projectId={projectId} run={fork} step={row.fork}>
              {edited ? (
                <span className={tagClass} title="The fork served an output that a user wrote.">
                  Edited output
                </span>
              ) : null}
              {row.moved ? (
                <span className={tagClass} title="The two runs made this call in another order.">
                  Order changed
                </span>
              ) : null}
              {row.divergence && !first ? (
                <span className="text-warn">{divergenceReason(row.divergence, source)}</span>
              ) : null}
            </StepCell>
          ) : (
            <AbsentStep run={fork} />
          )}
          <button
            type="button"
            aria-expanded={open}
            aria-label={`Arguments and results of ${seqs.join(' and ')}`}
            className="mb-1.5 ml-2 inline-flex items-center gap-1 text-fg-2 hover:text-fg"
            onClick={() => onToggle(!open)}
          >
            <Chevron aria-hidden="true" className="h-3.5 w-3.5" />
            Arguments and results
          </button>
        </td>
      </tr>
      {open ? (
        <tr>
          <td colSpan={2} className="border-b border-line bg-panel px-2.5 py-2">
            <StepPayloads row={row} />
          </td>
        </tr>
      ) : null}
    </Fragment>
  );
}

/** A run without the step. While it is open, it can still make the call. */
function AbsentStep({ run }: { run: RunDetail }) {
  return (
    <span className="block px-2.5 py-2 text-fg-3">
      {run.ended_at ? 'Not in this run' : 'Not called so far'}
    </span>
  );
}

/** One step of one run, linked to its span, with its recorded cost and its marks. */
function StepCell({
  children,
  costs,
  nowMs,
  projectId,
  run,
  step,
}: {
  children: ReactNode;
  costs: StepCosts;
  nowMs: number;
  projectId?: string;
  run: RunDetail;
  step: RunStep;
}) {
  const { pathname, search } = useLocation();
  const cost = costs.bySpan.get(step.span_id);
  return (
    <>
      <Link
        className="grid min-w-0 grid-cols-[1.75rem_minmax(0,1fr)] items-start gap-x-2 px-2.5 py-2 hover:bg-hover sm:grid-cols-[1.75rem_minmax(0,1fr)_auto]"
        state={{ returnTo: `${pathname}${search}`, openStep: true }}
        to={appendProjectToPath(
          `/traces/${run.trace_id}?span=${encodeURIComponent(step.span_id)}`,
          projectId
        )}
      >
        <RunStepSummary nowMs={nowMs} step={step} />
      </Link>
      <span className="flex flex-wrap items-center gap-x-2 gap-y-1 px-2.5 pb-1.5 text-fg-2">
        {step.source ? (
          <span>
            replays step {step.source.seq} · new cost {newCostText(cost, costs.loading)}
          </span>
        ) : cost ? (
          // The engine records 0 for a live call too, because it does not know its cost.
          <span>cost {formatCost(cost)}</span>
        ) : null}
        {children}
      </span>
    </>
  );
}

function StepPayloads({ row }: { row: CompareRow }) {
  const forkInput = useStepValue(row.fork, 'input');
  const changed = row.source && row.fork && row.source.args_hash !== row.fork.args_hash;
  return (
    <div className="grid gap-3">
      {changed && row.source && forkInput.value !== undefined ? (
        <ArgumentDiffTable callArgs={forkInput.value} step={row.source} />
      ) : null}
      <div className="grid grid-cols-2 gap-3">
        {[row.source, row.fork].map((step, index) => (
          <div key={index} className="grid min-w-0 content-start gap-2">
            {step ? (
              <>
                <RecordedValue field="input" label="Arguments" step={step} />
                <RecordedValue field="output" label="Result" step={step} />
                {step.error ? (
                  <p className="m-0 text-err [overflow-wrap:anywhere]">{step.error}</p>
                ) : null}
              </>
            ) : null}
          </div>
        ))}
      </div>
    </div>
  );
}

function RecordedValue({
  field,
  label,
  step,
}: {
  field: 'input' | 'output';
  label: string;
  step: RunStep;
}) {
  const payload = step[field];
  const { error, loading, value } = useStepValue(step, field);
  return (
    <div className="grid gap-1">
      <h3 className="m-0 text-[11px] uppercase tracking-[0.04em] text-fg-3">{label}</h3>
      {!payload ? (
        <p className="m-0 text-fg-2">Not recorded.</p>
      ) : loading ? (
        <p className="m-0 text-fg-2">Loading…</p>
      ) : error ? (
        <p className="m-0 text-fg-2">
          {isRecordNotFoundError(error)
            ? 'No longer stored: retention removed this value from the journal.'
            : `Could not load: ${queryErrorMessage(error)}`}
        </p>
      ) : (
        <JsonViewer className="max-h-56 overflow-y-auto" data={value} />
      )}
      {payload?.truncated ? (
        <p className="m-0 text-fg-2">The journal has only the start of this value.</p>
      ) : null}
    </div>
  );
}
