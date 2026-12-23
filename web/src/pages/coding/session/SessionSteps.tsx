import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { useSearchParams } from 'react-router-dom';
import type {
  CodingRequest,
  CodingSessionDetail,
  CodingStep,
  CodingStepRef,
} from '../../../api/coding';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { formatDuration, formatTokens } from '../../../utils/format';
import { isTypingTarget } from '../../traces/keyboard';
import { Card, QUIET_ACTION, TEXT_LINK } from '../kit';
import { useCodingRequestText } from '../queries';
import { SearchBox } from '../SearchBox';
import { allTokens, plural } from '../words';
import { findPlace } from './findPlace';
import { FoundText } from './FoundText';
import { MatchList } from './MatchList';
import { ProblemList } from './ProblemList';
import { RequestList } from './RequestList';
import { isSameStep, readSessionView, type SessionView } from './selection';
import { SessionStrip } from './SessionStrip';
import { StepInspector } from './StepInspector';
import { StepLane, SubagentSteps } from './StepLane';

/** From here, the three columns fit beside the side menu. */
const WIDE = '(min-width: 1600px)';
// How many subagents without a start the page shows at first. A session can have hundreds.
const firstOrphans = 20;

/**
 * Every request of a session with its steps. The open request, step and search are in the URL.
 * J and K go through the steps, N and P through what is worth a look.
 */
export function SessionSteps({
  about,
  detail,
}: {
  /** Stands beside the steps while no step is open. */
  about?: ReactNode;
  detail: CodingSessionDetail;
}) {
  const { problems, requests, session } = detail;
  const isWide = useMediaQuery(WIDE);
  const [search, setSearch] = useSearchParams();
  const [showAll, setShowAll] = useState(false);
  const [showInherited, setShowInherited] = useState(false);
  const [allOrphans, setAllOrphans] = useState(false);
  const view = readSessionView(detail, search);
  const q = search.get('q')?.trim() ?? '';
  const { request, step } = view;

  /** Opens a place of the session and keeps the search. */
  const openPlace = useCallback(
    (place: Record<string, string>, replace = false) =>
      setSearch({ ...place, ...(q ? { q } : {}) }, { replace }),
    [q, setSearch]
  );
  const openRequest = (number: number) => openPlace({ request: String(number) });
  const openStep = useCallback(
    (ref: Pick<CodingStepRef, 'seq' | 'subagent_id'>, replace = false) =>
      openPlace(
        {
          step: String(ref.seq),
          ...(ref.subagent_id ? { subagent: ref.subagent_id } : {}),
        },
        replace
      ),
    [openPlace]
  );
  const requestNumber = request?.number;
  const closeStep = useCallback(
    () => openPlace(requestNumber ? { request: String(requestNumber) } : {}, true),
    [openPlace, requestNumber]
  );
  const problemIndex = problems.findIndex((problem) => isSameStep(problem.step, step));
  const moveProblem = useCallback(
    (by: 1 | -1) => {
      if (problems.length === 0) return;
      const start = problemIndex === -1 && by === -1 ? 0 : problemIndex;
      openStep(problems[(start + by + problems.length) % problems.length].step, true);
    },
    [openStep, problemIndex, problems]
  );

  const stepsRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const moveStep = (by: 1 | -1) => {
      // A folded line stands for its first step on the way down, and its last on the way up.
      const rows = Array.from(
        stepsRef.current?.querySelectorAll<HTMLElement>('[data-step-row]') ?? []
      );
      const current = rows.findIndex((row) => row.getAttribute('aria-current') === 'true');
      const next = current === -1 && by === 1 ? 0 : current + by;
      const row = next < 0 ? undefined : rows[next];
      if (!row) return;
      const { first, last, subagent } = row.dataset;
      openStep({ seq: Number(by === 1 ? first : last), subagent_id: subagent }, true);
    };
    const actions: Record<string, () => void> = {
      j: () => moveStep(1),
      k: () => moveStep(-1),
      n: () => moveProblem(1),
      p: () => moveProblem(-1),
      Escape: closeStep,
    };
    const handleKey = (event: KeyboardEvent) => {
      const action = actions[event.key];
      const inDialog = document.querySelector('[role="dialog"]') !== null;
      if (
        !action ||
        inDialog ||
        event.metaKey ||
        event.ctrlKey ||
        event.altKey ||
        isTypingTarget(event.target)
      ) {
        return;
      }
      event.preventDefault();
      action();
    };
    window.addEventListener('keydown', handleKey);
    return () => window.removeEventListener('keydown', handleKey);
  }, [closeStep, moveProblem, openStep]);

  const inspector = step ? (
    <StepInspector
      onClose={closeStep}
      found={q}
      problems={{
        current: problemIndex === -1 ? undefined : problemIndex + 1,
        total: detail.problem_total,
        onMove: moveProblem,
      }}
      requestId={request?.id}
      selection={step}
      session={session}
    />
  ) : null;
  const find = useCallback(
    (text: string) =>
      setSearch(
        (current) => {
          const next = new URLSearchParams(current);
          if (text) next.set('q', text);
          else next.delete('q');
          return next;
        },
        { replace: true }
      ),
    [setSearch]
  );
  const searchBox = (
    <SearchBox
      label="Search in this session"
      placeholder="Search in this session"
      value={q}
      onChange={find}
    />
  );
  const matchList = q ? (
    <MatchList
      q={q}
      session={session}
      view={view}
      onSelect={(match) =>
        match.step ? openStep(match.step) : openRequest(match.request_number ?? 1)
      }
    />
  ) : null;
  const selectStep = (selected: CodingStep) => openStep(selected);
  const orphans = detail.subagents.filter((subagent) => !subagent.parent_step);
  const shownOrphans = allOrphans
    ? orphans
    : orphans.filter((subagent, i) => i < firstOrphans || view.path.has(subagent.id));
  const problemList = (
    <ProblemList detail={detail} onSelect={(problem) => openStep(problem.step)} />
  );

  return (
    <Card label="Step by step" className="!pb-0 !pt-3">
      <SessionStrip
        detail={detail}
        onRequest={openRequest}
        onProblem={(problem) => openStep(problem.step)}
        selectedRequestId={request?.id}
        step={step}
      />
      <div className="-mx-3 mt-3.5 grid border-t border-line md:-mx-4 min-[1600px]:grid-cols-[260px_minmax(0,1fr)_minmax(320px,30%)] min-[2160px]:grid-cols-[340px_minmax(0,1fr)_minmax(320px,33%)]">
        {isWide ? (
          <div className="border-r border-line">
            <div className="sticky top-[var(--top)] max-h-[calc(100*var(--vh)-var(--top))] overflow-y-auto">
              <div className="p-1.5 pb-0">{searchBox}</div>
              {matchList ?? (
                <RequestList
                  continuedFrom={session.continued_from}
                  requests={requests}
                  selectedId={request?.id}
                  showInherited={showInherited || Boolean(request?.inherited)}
                  onSelect={openRequest}
                  onToggleInherited={() => setShowInherited((shown) => !shown)}
                />
              )}
            </div>
          </div>
        ) : (
          <div className="border-b border-line">
            <div className="p-1.5 pb-0">{searchBox}</div>
            {matchList ? (
              <div className="relative mt-1.5 max-h-[calc(40*var(--vh))] overflow-y-auto border-t border-line">
                {matchList}
              </div>
            ) : null}
            <div className="p-1.5">
              <RequestSelect requests={requests} selected={request} onSelect={openRequest} />
            </div>
            {problems.length > 0 ? (
              <details>
                <summary className="cursor-pointer px-4 py-2.5 font-medium text-fg">
                  {detail.problem_total} to look at in this session
                </summary>
                {problemList}
              </details>
            ) : null}
          </div>
        )}
        <div ref={stepsRef} className="min-w-0 pb-4">
          {request ? (
            <RequestSteps
              detail={detail}
              found={q}
              request={request}
              showAll={showAll}
              view={view}
              onSelect={selectStep}
              onToggleAll={() => setShowAll((all) => !all)}
            />
          ) : (
            <p className="m-0 px-4 py-4 text-fg-2">This session has no requests.</p>
          )}
          {orphans.length > 0 ? (
            <section aria-label="Subagents without a start" className="border-t border-line pt-4">
              <p className="m-0 px-4 pb-2 text-fg-2">
                {orphanText(orphans.length, detail.subagents.length)}
              </p>
              {shownOrphans.map((subagent) => (
                <SubagentSteps
                  key={subagent.id}
                  sessionId={session.id}
                  folder={(session.folder ?? session.repository).path}
                  showAll={showAll}
                  subagent={subagent}
                  subagents={detail.subagents}
                  view={view}
                  onSelect={selectStep}
                />
              ))}
              {shownOrphans.length < orphans.length ? (
                <button
                  type="button"
                  onClick={() => setAllOrphans(true)}
                  className={`ml-4 mt-1 max-md:min-h-[40px] ${TEXT_LINK}`}
                >
                  Show all {orphans.length}
                </button>
              ) : null}
            </section>
          ) : null}
        </div>
        {isWide ? (
          <div className="border-l border-line">
            <div className="sticky top-[var(--top)] max-h-[calc(100*var(--vh)-var(--top))] overflow-y-auto">
              {inspector ?? (
                <>
                  {about}
                  {problems.length > 0 ? (
                    <details className="border-t border-line">
                      <summary className="cursor-pointer px-4 py-3 text-xs font-medium text-fg-2 hover:text-fg">
                        {detail.problem_total} to look at in this session
                      </summary>
                      {problemList}
                    </details>
                  ) : null}
                </>
              )}
            </div>
          </div>
        ) : inspector ? (
          <Sheet>{inspector}</Sheet>
        ) : null}
      </div>
    </Card>
  );
}

/** The open step on a phone, over the lower part of the page. */
function Sheet({ children }: { children: ReactNode }) {
  const sheetRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const opener = document.activeElement;
    sheetRef.current?.focus({ preventScroll: true });
    return () => {
      if (opener instanceof HTMLElement) opener.focus({ preventScroll: true });
    };
  }, []);
  return (
    <div
      ref={sheetRef}
      tabIndex={-1}
      className="app-sheet-enter fixed inset-x-0 bottom-0 z-50 max-h-[calc(68*var(--vh))] overflow-y-auto rounded-t-[10px] border-t border-line-strong bg-panel min-[1104px]:left-[248px] shadow-[0_-12px_32px_-18px_rgba(0,0,0,0.4)] focus-visible:!outline-none"
    >
      {children}
    </div>
  );
}

function RequestSelect({
  onSelect,
  requests,
  selected,
}: {
  onSelect: (number: number) => void;
  requests: readonly CodingRequest[];
  selected?: CodingRequest;
}) {
  return (
    <select
      aria-label="Request"
      value={selected?.number}
      onChange={(event) => onSelect(Number(event.target.value))}
      className="block h-8 w-full truncate rounded-[8px] border border-line-strong bg-raised px-2 text-fg max-md:h-10"
    >
      {requests.map((request) => (
        <option key={request.id} value={request.number}>
          {request.number}
          {request.inherited ? ' (copied)' : ''}. {request.prompt ?? 'Request'}
        </option>
      ))}
    </select>
  );
}

function RequestSteps({
  detail,
  onSelect,
  onToggleAll,
  request,
  showAll,
  found,
  view,
}: {
  detail: CodingSessionDetail;
  /** The text that the person searches for, or ''. */
  found: string;
  onSelect: (step: CodingStep) => void;
  onToggleAll: () => void;
  request: CodingRequest;
  showAll: boolean;
  view: SessionView;
}) {
  const fullPrompt = useCodingRequestText(request.id, Boolean(request.prompt_cut));
  const prompt = fullPrompt.data?.text ?? request.prompt;
  const place = prompt ? findPlace(prompt, found) : null;
  // An open step has its own place in view.
  const scrollTo = (mark: HTMLElement) => {
    if (!view.step) mark.scrollIntoView({ block: 'center' });
  };
  const isCut = Boolean(
    request.prompt_cut && !fullPrompt.isPending && (!fullPrompt.data?.text || fullPrompt.data.cut)
  );
  return (
    <section aria-label={`Request ${request.number}`}>
      <div className="px-4 pb-2.5 pt-3.5">
        {prompt ? (
          <p className="m-0 max-w-[76ch] whitespace-pre-wrap text-fg [overflow-wrap:anywhere]">
            {place ? <FoundText place={place} scrollTo={scrollTo} text={prompt} /> : prompt}
          </p>
        ) : null}
        {isCut ? (
          <p className="m-0 mt-1 text-xs text-fg-3">Only this part of the prompt is here.</p>
        ) : null}
        <div className="mt-1 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs tabular-nums text-fg-3">
          {request.automatic ? <span>Not typed, a program asked for it</span> : null}
          <span>{formatDuration(request.length_ms)}</span>
          <span>{plural(request.step_count, 'step')}</span>
          {allTokens(request.tokens) > 0 ? (
            <span>{formatTokens(request.tokens.output)} output</span>
          ) : null}
          <button
            type="button"
            aria-pressed={showAll}
            onClick={onToggleAll}
            className={`-mr-2 ml-auto ${QUIET_ACTION}`}
          >
            {showAll ? 'Fold quiet steps' : 'Show every step'}
          </button>
        </div>
      </div>
      <div className="px-1.5">
        <StepLane
          key={request.id}
          sessionId={detail.session.id}
          folder={(detail.session.folder ?? detail.session.repository).path}
          lane={{ request_id: request.id }}
          startedAt={request.started_at}
          lengthMs={request.length_ms}
          stepCount={request.step_count}
          showAll={showAll}
          subagents={detail.subagents}
          view={view}
          onSelect={onSelect}
        />
      </div>
    </section>
  );
}

function orphanText(orphans: number, subagents: number): string {
  if (subagents === 1) return 'The history does not say which step started this subagent.';
  if (orphans === subagents) return 'The history does not say which step started these subagents.';
  return `The history does not say which step started ${orphans} of the ${subagents} subagents.`;
}
