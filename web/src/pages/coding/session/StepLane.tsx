import { Fragment, useEffect, useRef, useState } from 'react';
import { ChevronRight } from 'lucide-react';
import type { CodingStep, CodingSubagent } from '../../../api/coding';
import { Btn } from '../../../components/DebuggerKit';
import { LoadErrorState } from '../../../components/ui/PageState';
import { formatDuration, formatTokens } from '../../../utils/format';
import { CheckResult } from '../parts';
import { useCodingSteps } from '../queries';
import { markText, plural } from '../words';
import { foldSteps, isSilent } from './foldSteps';
import { MAIN_AGENT, type SessionView } from './selection';

interface LaneProps {
  sessionId: string;
  /** The folder of the repository, which the paths in it leave out. */
  folder?: string;
  lane: { request_id: string } | { subagent_id: string };
  /** The time that the lane covers, for the bars at the right. */
  startedAt: string;
  lengthMs: number;
  stepCount: number;
  showAll: boolean;
  subagents: readonly CodingSubagent[];
  view: SessionView;
  onSelect: (step: CodingStep) => void;
}

const clock = (ms: number) => {
  const seconds = Math.max(0, Math.round(ms / 1000));
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`;
};

/** The steps of one request, or of one subagent under the step that started it. */
export function StepLane(props: LaneProps) {
  const { lane, lengthMs, sessionId, showAll, stepCount, view } = props;
  const stepsQuery = useCodingSteps(sessionId, lane, `${stepCount} ${lengthMs}`);
  const steps = stepsQuery.data?.pages.flatMap((page) => page.steps) ?? [];
  const [openFolds, setOpenFolds] = useState<ReadonlySet<string>>(new Set());
  // A line with the selected step in it is open, until the user closes it over that step.
  const [closedOver, setClosedOver] = useState<string>();
  const laneId = 'subagent_id' in lane ? lane.subagent_id : undefined;
  const isSelected = (step: CodingStep) =>
    view.step?.seq === step.seq && view.step.subagentId === laneId;

  // A link can open a step that is not on the first page.
  const { fetchNextPage, hasNextPage, isFetching, isFetchingNextPage, isFetchNextPageError } =
    stepsQuery;
  const target = view.path.get(laneId ?? MAIN_AGENT) ?? 0;
  const lastSeq = steps.at(-1)?.seq ?? 0;
  useEffect(() => {
    if (target > lastSeq && hasNextPage && !isFetching && !isFetchNextPageError) {
      void fetchNextPage({ cancelRefetch: false });
    }
  }, [fetchNextPage, hasNextPage, isFetchNextPageError, isFetching, lastSeq, target]);

  if (stepsQuery.isError && steps.length === 0) {
    return (
      <LoadErrorState onRetry={() => void stepsQuery.refetch()}>
        Could not load the steps: {stepsQuery.error.message}
      </LoadErrorState>
    );
  }
  const toggleFold = (id: string, open: boolean, selected?: CodingStep) => {
    const next = new Set(openFolds);
    if (open) next.delete(id);
    else next.add(id);
    setOpenFolds(next);
    setClosedOver(open ? selected?.id : undefined);
  };
  const row = (step: CodingStep) =>
    showAll || isSelected(step) || !isSilent(step) ? (
      <StepRow key={step.id} {...props} step={step} isSelected={isSelected(step)} />
    ) : null;
  return (
    <>
      <ol className="m-0 list-none p-0 [container-type:inline-size]">
        {foldSteps(steps).map((group) => {
          if (group.kind === 'step') return row(group.step);
          if (showAll) return group.steps.map(row);
          const [first] = group.tools;
          const id = first.id;
          const selected = group.steps.find(isSelected);
          const open = openFolds.has(id) || (selected != null && selected.id !== closedOver);
          return (
            <Fragment key={id}>
              <li>
                <button
                  type="button"
                  // J and K go through a closed line to the step behind it, and past an open one.
                  {...(open ? {} : stepPlace(first, group.tools.at(-1)))}
                  aria-current={selected && !open ? 'true' : undefined}
                  aria-expanded={open}
                  aria-label={`${group.tools.length} steps: ${group.summary}`}
                  onClick={() => toggleFold(id, open, selected)}
                  className={`${ROW} ${SELECTED_ROW} text-fg-3 hover:text-fg`}
                >
                  <StartedAt laneStart={props.startedAt} time={first.started_at} />
                  <span className="flex min-w-0 items-center gap-1.5 font-mono text-xs">
                    <ChevronRight
                      aria-hidden="true"
                      className={`-ml-1 h-3.5 w-3.5 shrink-0 ${open ? 'rotate-90' : ''}`}
                    />
                    <span className="truncate">{group.summary}</span>
                  </span>
                </button>
              </li>
              {open ? group.steps.map(row) : null}
            </Fragment>
          );
        })}
      </ol>
      {hasNextPage ? (
        <div className="flex items-center gap-3 px-5 py-3 text-[13px]">
          <Btn
            busy={isFetchingNextPage}
            kind="secondary"
            size="sm"
            onClick={() => void fetchNextPage()}
          >
            Show more steps
          </Btn>
          {isFetchNextPageError ? (
            <span role="alert" className="text-err">
              {stepsQuery.error?.message}
            </span>
          ) : null}
        </div>
      ) : null}
    </>
  );
}

// The result of a step has its own line in a narrow lane, which a wide window can have too.
const ROW =
  'grid w-full grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 px-4 py-[5px] text-left hover:bg-hover sm:grid-cols-[38px_minmax(0,1fr)_auto] sm:px-5 [@container(min-width:640px)]:grid-cols-[38px_minmax(0,1fr)_auto_auto]';

const SELECTED_ROW = 'aria-[current]:bg-sel aria-[current]:shadow-[inset_3px_0_0_var(--mark)]';

/** The browser lays out and paints such a row only near the screen, so a long lane stays fast. */
const OFFSCREEN_ROW = '[content-visibility:auto] [contain-intrinsic-block-size:auto_28px]';

/** Where a row is, for the J and K keys of the page. A folded line has two ends. */
const stepPlace = (first: CodingStep, last = first) => ({
  'data-step-row': true,
  'data-first': first.seq,
  'data-last': last.seq,
  'data-subagent': first.subagent_id,
});

function StartedAt({ laneStart, time }: { laneStart: string; time: string }) {
  return (
    <span className="hidden text-right font-mono text-[11px] tabular-nums text-fg-3 sm:block">
      {clock(Date.parse(time) - Date.parse(laneStart))}
    </span>
  );
}

function StepRow({
  isSelected,
  step,
  ...lane
}: LaneProps & { isSelected: boolean; step: CodingStep }) {
  const rowRef = useRef<HTMLButtonElement>(null);
  const subagent = lane.subagents.find((candidate) => candidate.id === step.started_subagent_id);
  useEffect(() => {
    if (isSelected) rowRef.current?.scrollIntoView?.({ block: 'nearest' });
  }, [isSelected]);

  return (
    <li className={subagent ? undefined : OFFSCREEN_ROW}>
      <button
        ref={rowRef}
        type="button"
        {...stepPlace(step)}
        aria-current={isSelected ? 'true' : undefined}
        onClick={() => lane.onSelect(step)}
        className={`${ROW} group scroll-mb-[70vh] scroll-mt-24 ${SELECTED_ROW} lg:scroll-mb-24`}
      >
        <StartedAt laneStart={lane.startedAt} time={step.started_at} />
        <StepText folder={lane.folder} step={step} subagent={subagent} />
        <span className="col-start-1 row-start-2 min-w-0 justify-self-start sm:col-start-2 [@container(min-width:640px)]:col-start-3 [@container(min-width:640px)]:row-start-1">
          <StepResult step={step} />
        </span>
        <span className="col-start-2 row-start-1 flex items-center gap-3 sm:col-start-3 [@container(min-width:640px)]:col-start-4">
          <StepTime laneMs={lane.lengthMs} laneStart={lane.startedAt} step={step} />
        </span>
        {step.check?.verdict === 'failed' && step.check.evidence ? (
          <span className="col-span-full row-start-3 mt-0.5 truncate font-mono text-[11.5px] text-err group-aria-[current]:text-fg sm:col-start-2">
            {step.check.evidence}
          </span>
        ) : null}
      </button>
      {subagent ? (
        <div className="ml-4 border-l border-line-strong sm:ml-[62px]">
          <SubagentSteps {...lane} subagent={subagent} />
        </div>
      ) : null}
    </li>
  );
}

/** One line for a subagent, with its steps behind it. */
export function SubagentSteps({
  subagent,
  ...lane
}: Omit<LaneProps, 'lane' | 'lengthMs' | 'startedAt' | 'stepCount'> & {
  subagent: CodingSubagent;
}) {
  // The user can close the line over the open step. The next step in it opens the line again.
  const { path, step } = lane.view;
  const openStep = path.has(subagent.id) && step ? `${step.subagentId} ${step.seq}` : undefined;
  const [open, setOpen] = useState(openStep !== undefined);
  useEffect(() => {
    if (openStep !== undefined) setOpen(true);
  }, [openStep]);

  return (
    <>
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((value) => !value)}
        className="flex w-full items-center gap-1.5 py-1 pl-2 pr-5 text-left text-xs text-fg-2 hover:bg-hover hover:text-fg"
      >
        <ChevronRight
          aria-hidden="true"
          className={`h-3.5 w-3.5 transition-transform ${open ? 'rotate-90' : ''}`}
        />
        {subagent.name ?? 'Subagent'}, {plural(subagent.step_count, 'step')},{' '}
        {formatTokens(subagent.tokens.output)} output
      </button>
      {open ? (
        <StepLane
          {...lane}
          lane={{ subagent_id: subagent.id }}
          startedAt={subagent.started_at}
          lengthMs={subagent.length_ms}
          stepCount={subagent.step_count}
        />
      ) : null}
    </>
  );
}

function StepText({
  folder,
  step,
  subagent,
}: {
  folder?: string;
  step: CodingStep;
  subagent?: CodingSubagent;
}) {
  if (step.kind === 'LLM') {
    return <span className="truncate text-[13.5px] text-fg">{step.title ?? 'Answer'}</span>;
  }
  if (step.kind === 'COMPACTION') {
    return (
      <span className="truncate text-[13px] text-fg-2">
        <span className="font-medium text-fg">Compacted.</span> {step.title}
      </span>
    );
  }
  const inFolder = folder && step.title?.startsWith(`${folder}/`);
  return (
    <span className="flex min-w-0 items-baseline gap-2 font-mono text-xs">
      <span className={`truncate text-fg-3 ${step.title ? 'max-w-[60%] shrink-0' : ''}`}>
        {step.name}
      </span>
      <span className={`truncate ${subagent ? 'font-sans text-[13px]' : ''} text-fg`}>
        {inFolder ? step.title?.slice(folder.length + 1) : step.title}
      </span>
    </span>
  );
}

function StepResult({ step }: { step: CodingStep }) {
  if (step.check) return <CheckResult check={step.check} />;
  const { problem } = step;
  if (step.kind !== 'TOOL' || (step.mark === 'ok' && !problem)) return null;
  if (problem === 'long_wait')
    return <span className="text-[11px] font-medium text-warn">long wait</span>;
  const tone = { error: 'text-err', blocked: 'text-warn' }[problem as string] ?? 'text-fg-3';
  return (
    <span className={`text-[11px] font-medium ${step.mark ? tone : 'text-accent'}`}>
      {markText(step)}
    </span>
  );
}

/** How long the step took, and in a wide lane where it lies in the time of its lane. */
function StepTime({
  laneMs,
  laneStart,
  step,
}: {
  laneMs: number;
  laneStart: string;
  step: CodingStep;
}) {
  const total = Math.max(1, laneMs);
  const left = (100 * (Date.parse(step.started_at) - Date.parse(laneStart))) / total;
  const width = (100 * (step.latency_ms ?? 0)) / total;
  const { problem } = step;
  const tone =
    problem === 'unmarked_failure' || problem === 'error'
      ? 'bg-err'
      : problem
        ? 'bg-warn'
        : 'bg-bar';
  return (
    <>
      <span className="w-[58px] text-right font-mono text-[11px] tabular-nums text-fg-2">
        {step.latency_ms ? formatDuration(step.latency_ms) : ''}
      </span>
      <span
        aria-hidden="true"
        className="relative hidden h-[7px] w-[120px] overflow-hidden bg-code [@container(min-width:780px)]:block"
      >
        <span
          className={`absolute inset-y-0 min-w-[2px] ${tone}`}
          style={{ left: `min(${left}%, calc(100% - 2px))`, width: `${width}%` }}
        />
      </span>
    </>
  );
}
