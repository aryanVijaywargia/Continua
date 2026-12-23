import { ChevronDown, ChevronUp, X } from 'lucide-react';
import { type ReactNode, useEffect } from 'react';
import { Link } from 'react-router-dom';
import type { CodingSession, CodingStep, CodingText } from '../../../api/coding';
import { CopyIconButton } from '../../../components/trace/CopyIconButton';
import { DateTime } from '../../../components/ui/DateTime';
import { formatBytes, formatDuration, formatTokens } from '../../../utils/format';
import { TEXT_LINK } from '../kit';
import { CheckResult } from '../parts';
import { fullName } from '../projectLook';
import { useCodingFindings, useCodingSteps, useCodingStepText } from '../queries';
import {
  allTokens,
  costText,
  findingPath,
  markText,
  NOT_KNOWN,
  plural,
  sessionPath,
  toolName,
} from '../words';
import { findInInput, findPlace } from './findPlace';
import { FoundText } from './FoundText';
import type { StepSelection } from './selection';

export interface ProblemPosition {
  /** From 1; undefined when the open step is no problem. */
  current?: number;
  /** All of them, also those that the page did not get. */
  total: number;
  onMove: (by: 1 | -1) => void;
}

/** Everything about the open step: what the log says, what the output shows, and both texts. */
export function StepInspector({
  found,
  onClose,
  problems,
  requestId,
  selection,
  session,
}: {
  /** The text that the person searches for, or ''. */
  found: string;
  onClose: () => void;
  problems: ProblemPosition;
  requestId?: string;
  selection: StepSelection;
  session: CodingSession;
}) {
  const stepsQuery = useCodingSteps(
    session.id,
    selection.subagentId ? { subagent_id: selection.subagentId } : { request_id: requestId ?? '' }
  );
  const steps = stepsQuery.data?.pages.flatMap((page) => page.steps) ?? [];
  const step = steps.find((candidate) => candidate.seq === selection.seq);
  const { fetchNextPage, hasNextPage, isFetching } = stepsQuery;
  // The list of the step can be closed, and then only this gets the page that has it.
  const isLater =
    hasNextPage && !stepsQuery.isFetchNextPageError && (steps.at(-1)?.seq ?? 0) < selection.seq;
  useEffect(() => {
    if (isLater && !isFetching) void fetchNextPage({ cancelRefetch: false });
  }, [fetchNextPage, isFetching, isLater]);

  return (
    <section aria-label="Open step">
      <div className="sticky top-0 z-10 flex h-11 items-center gap-1 rounded-tr-[10px] bg-panel pl-4 pr-2">
        <h2 className="m-0 truncate text-[13px] font-semibold text-fg">
          {step?.kind === 'LLM' ? 'Answer' : step ? toolName(step.name) : 'Step'}
        </h2>
        <span className="flex-1" />
        {problems.total > 0 ? (
          <>
            <span className="mr-1 text-xs text-fg-3">
              {problems.current ? `${problems.current} of ` : ''}
              {problems.total} to look at
            </span>
            <IconButton label="Previous one to look at (P)" onClick={() => problems.onMove(-1)}>
              <ChevronUp aria-hidden="true" className="h-4 w-4" />
            </IconButton>
            <IconButton label="Next one to look at (N)" onClick={() => problems.onMove(1)}>
              <ChevronDown aria-hidden="true" className="h-4 w-4" />
            </IconButton>
          </>
        ) : null}
        <IconButton label="Close the step (Esc)" onClick={onClose}>
          <X aria-hidden="true" className="h-4 w-4" />
        </IconButton>
      </div>
      {step ? (
        <StepBody key={step.id} found={found} session={session} step={step} />
      ) : (
        <p className="m-0 px-4 py-3 text-fg-2">
          {stepsQuery.isPending || isLater
            ? 'Loading the step.'
            : stepsQuery.isError
              ? `Could not load the step: ${stepsQuery.error.message}`
              : 'This session has no such step.'}
        </p>
      )}
    </section>
  );
}

function IconButton({
  children,
  label,
  onClick,
}: {
  children: ReactNode;
  label: string;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      onClick={onClick}
      className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[6px] text-fg-3 hover:bg-hover hover:text-fg max-md:h-10 max-md:w-10"
    >
      {children}
    </button>
  );
}

function StepBody({
  found,
  session,
  step,
}: {
  found: string;
  session: CodingSession;
  step: CodingStep;
}) {
  const textQuery = useCodingStepText(step);
  const input = textQuery.data && shownInput(textQuery.data.input, found);
  const tokens = step.tokens;
  const facts: Array<readonly [string, ReactNode]> = [
    ['Started', <DateTime key="started" value={step.started_at} />],
    // The history has no start of an answer that came in one piece.
    ...(step.latency_ms === 0 ? [] : [['Took', formatDuration(step.latency_ms)] as const]),
    ...(step.kind === 'TOOL' ? [['The log says', markText(step)] as const] : []),
    ...(step.model ? [['Model', step.model] as const] : []),
    ...(!tokens || step.counted_in
      ? []
      : allTokens(tokens) === 0
        ? [['Tokens', NOT_KNOWN] as const]
        : [
          ['New input', formatTokens(tokens.input + tokens.cache_write)] as const,
          ['Cache read', formatTokens(tokens.cache_read)] as const,
          ['Output', formatTokens(tokens.output)] as const,
        ]),
    ...(step.estimated_cost ? [['Est. cost', costText(step.estimated_cost)] as const] : []),
  ];

  return (
    <div className="px-4 pb-5 pt-1">
      {step.check ? <CheckExplained check={step.check} session={session} /> : null}
      {step.counted_in ? (
        <p className="m-0 mb-3 text-fg-2">
          A copy from{' '}
          <Link to={sessionPath(step.counted_in)} className={TEXT_LINK}>
            the session before this one
          </Link>
          . Its tokens count there.
        </p>
      ) : null}
      <dl className="m-0 grid grid-cols-[92px_minmax(0,1fr)] gap-y-1.5 text-xs">
        {facts.map(([label, value]) => (
          <div key={label} className="contents">
            <dt className="text-fg-3">{label}</dt>
            <dd className="m-0 break-words text-fg">{value}</dd>
          </div>
        ))}
      </dl>
      {textQuery.isError ? (
        <p role="alert" className="m-0 mt-4 text-err">
          Could not load the text: {textQuery.error.message}
        </p>
      ) : textQuery.data ? (
        <>
          {step.has_input && input ? (
            <TextBlock
              found={found}
              isRawInput={!input.isCommand}
              label={step.title && input.isCommand ? 'Command' : 'Input'}
              text={input.text}
            />
          ) : null}
          {step.kind === 'COMPACTION' ? null : (
            <TextBlock
              evidence={step.check?.evidence}
              found={found}
              label={step.kind === 'LLM' ? 'Text' : 'Output'}
              text={textQuery.data.output}
            />
          )}
        </>
      ) : null}
    </div>
  );
}

function CheckExplained({
  check,
  session,
}: {
  check: NonNullable<CodingStep['check']>;
  session: CodingSession;
}) {
  const findingsQuery = useCodingFindings();
  if (!check.unmarked) {
    return (
      <p className="m-0 mb-3">
        <span className="font-mono text-xs text-fg-2">{check.tool}</span>{' '}
        <CheckResult check={check} />
      </p>
    );
  }
  const finding = findingsQuery.data?.findings.find(
    (candidate) =>
      candidate.agent === session.agent &&
      candidate.repository.id === session.repository.id &&
      candidate.unmarked_failures?.check === check.tool
  );
  return (
    <div className="mb-4 rounded-[8px] bg-err-bg px-3 py-2.5 text-fg">
      <p className="m-0 font-medium">The output shows a failure. The log has no error mark.</p>
      {check.feeds_pipe ? (
        <p className="m-0 mt-1 text-fg-2">
          The check writes into a pipe, so the shell returned the result of the command after it.
        </p>
      ) : null}
      {finding ? (
        <Link to={findingPath(finding.id)} className={`mt-1.5 inline-block text-xs ${TEXT_LINK}`}>
          {plural(finding.unmarked_failures?.unmarked ?? 0, 'time')} in{' '}
          {fullName(finding.repository)}: see what to change
        </Link>
      ) : null}
    </div>
  );
}

function readCommand(text: CodingText): string | null {
  try {
    const input: unknown = JSON.parse(text.text ?? '');
    const command = (input as { command?: unknown } | null)?.command;
    return typeof command === 'string' ? command : null;
  } catch {
    return null;
  }
}

/**
 * The input of a shell call without the JSON around the command, unless the text that the person
 * searches for is only in the rest of it.
 */
function shownInput(input: CodingText, found: string): { isCommand: boolean; text: CodingText } {
  const command = readCommand(input);
  if (command === null || (!findPlace(command, found) && findInInput(input.text ?? '', found))) {
    return { isCommand: false, text: input };
  }
  return { isCommand: true, text: { ...input, text: command } };
}

const NO_TEXT: Record<Exclude<CodingText['state'], 'stored'>, string> = {
  none: 'The history has no text here.',
  hidden: 'Hidden, because Continua stores no text.',
  expired: 'Deleted, because the text was older than you wanted to keep it.',
};

function TextBlock({
  evidence,
  found,
  isRawInput = false,
  label,
  text,
}: {
  evidence?: string;
  found: string;
  /** True for an input as the history has it, which is mostly JSON. */
  isRawInput?: boolean;
  label: string;
  text: CodingText;
}) {
  const content = text.text ?? '';
  const place = isRawInput ? findInInput(content, found) : findPlace(content, found);
  return (
    <div className="mt-4">
      <div className="mb-1 flex items-center gap-2 text-xs text-fg-3">
        <h3 className="m-0 text-xs font-medium">{label}</h3>
        {text.state === 'stored' ? (
          <CopyIconButton aria-label={`Copy the ${label.toLowerCase()}`} getValue={() => content} />
        ) : null}
        {text.masked ? <span>{plural(text.masked, 'secret')} replaced</span> : null}
        {text.cut ? <span>cut from {formatBytes(text.original_bytes)}</span> : null}
      </div>
      {text.state === 'stored' ? (
        <pre className="relative m-0 max-h-[420px] overflow-auto whitespace-pre-wrap break-words rounded-[6px] bg-code px-3 py-2.5 font-mono text-xs leading-[18px] text-fg">
          {place ? (
            <FoundText place={place} scrollTo={scrollBlockTo} text={content} />
          ) : (
            <Highlighted part={evidence} text={content} />
          )}
        </pre>
      ) : (
        <p className="m-0 text-fg-2">{NO_TEXT[text.state]}</p>
      )}
    </div>
  );
}

/** Scrolls only the block of the text, not the page. */
function scrollBlockTo(mark: HTMLElement) {
  const block = mark.offsetParent;
  if (block) block.scrollTop = mark.offsetTop - block.clientHeight / 3;
}

/** Marks the line that shows the failure. */
function Highlighted({ part, text }: { part?: string; text: string }) {
  const at = part ? text.indexOf(part) : -1;
  if (!part || at === -1) return <>{text}</>;
  return (
    <>
      {text.slice(0, at)}
      <mark className="bg-err-bg text-err">{part}</mark>
      {text.slice(at + part.length)}
    </>
  );
}
