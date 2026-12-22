import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { useNavigate, useParams, useSearchParams } from 'react-router-dom';
import type {
  CodingRequest,
  CodingSessionDetail,
  CodingStep,
  CodingStepRef,
} from '../../../api/coding';
import { ApiError } from '../../../api/client';
import { Btn } from '../../../components/DebuggerKit';
import { PageHeader, PageHeaderStats } from '../../../components/ui/PageHeader';
import { LoadErrorState, NotFoundState } from '../../../components/ui/PageState';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { formatDuration, formatTokens } from '../../../utils/format';
import { isTypingTarget } from '../../traces/keyboard';
import { ConfirmDialog } from '../ConfirmDialog';
import { useCodingRequestText, useCodingSession, useDeleteCodingSession } from '../queries';
import { LiveMark } from '../SessionsTable';
import { AGENT_NAMES, plural, sessionCost, uncheckedText, UNTITLED_SESSION } from '../words';
import { SearchBox } from '../SearchBox';
import { findPlace } from './findPlace';
import { FoundText } from './FoundText';
import { MatchList } from './MatchList';
import { ProblemList } from './ProblemList';
import { RequestList } from './RequestList';
import { isSameStep, readSessionView, type SessionView } from './selection';
import { SessionStrip } from './SessionStrip';
import { StepInspector } from './StepInspector';
import { StepLane, SubagentSteps } from './StepLane';

const WIDE = '(min-width: 1024px)';
const PRICE_DAY = new Intl.DateTimeFormat('en-US', { dateStyle: 'long', timeZone: 'UTC' });
// How many subagents without a start the page shows at first. A session can have hundreds.
const firstOrphans = 20;

export function CodingSessionPage() {
  const { id = '' } = useParams();
  const sessionQuery = useCodingSession(id);
  const detail = sessionQuery.data;
  useDocumentTitle(detail?.session.title ?? 'Session');

  // Before the detail, because the browser can still hold a session that is deleted.
  if (sessionQuery.error instanceof ApiError && sessionQuery.error.status === 404) {
    return (
      <NotFoundState
        title="Session not found"
        description="Continua has no session with this id. It may have been deleted."
        linkLabel="All sessions"
        linkTo="/agents"
      />
    );
  }
  if (detail) return <SessionContent key={id} detail={detail} />;
  return sessionQuery.isError ? (
    <LoadErrorState onRetry={() => void sessionQuery.refetch()}>
      Could not load the session: {sessionQuery.error.message}
    </LoadErrorState>
  ) : null;
}

function SessionContent({ detail }: { detail: CodingSessionDetail }) {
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
        { step: String(ref.seq), ...(ref.subagent_id ? { subagent: ref.subagent_id } : {}) },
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
      widthClass="w-full"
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
    <>
      <SessionHeader detail={detail} />
      <div className="border-b border-line px-5 pb-3">
        <SessionStrip
          detail={detail}
          onRequest={openRequest}
          onProblem={(problem) => openStep(problem.step)}
          selectedRequestId={request?.id}
          step={step}
        />
      </div>
      <div className="grid flex-1 lg:grid-cols-[232px_minmax(0,1fr)_minmax(320px,30%)]">
        {isWide ? (
          <div className="border-r border-line">
            <div className="sticky top-0 max-h-screen overflow-y-auto">
              <div className="border-b border-line p-2">{searchBox}</div>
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
            <div className="border-b border-line p-2">{searchBox}</div>
            {matchList ? (
              <div className="relative max-h-[40vh] overflow-y-auto border-b border-line">
                {matchList}
              </div>
            ) : null}
            <RequestSelect requests={requests} selected={request} onSelect={openRequest} />
            {problems.length > 0 ? (
              <details>
                <summary className="cursor-pointer px-4 py-2.5 text-[13px] font-medium text-fg">
                  {detail.problem_total} to look at in this session
                </summary>
                {problemList}
              </details>
            ) : null}
          </div>
        )}
        <div ref={stepsRef} className="min-w-0 pb-16">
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
            <p className="px-5 py-6 text-[13px] text-fg-2">This session has no requests.</p>
          )}
          {orphans.length > 0 ? (
            <section aria-label="Subagents without a start" className="border-t border-line pt-4">
              <p className="m-0 px-5 pb-2 text-[13px] text-fg-2">
                {orphanText(orphans.length, detail.subagents.length)}
              </p>
              {shownOrphans.map((subagent) => (
                <SubagentSteps
                  key={subagent.id}
                  sessionId={session.id}
                  folder={session.repository.path}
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
                  className="ml-5 mt-1 text-[13px] text-fg-2 underline hover:text-fg"
                >
                  Show all {orphans.length}
                </button>
              ) : null}
            </section>
          ) : null}
        </div>
        {isWide ? (
          <div className="border-l border-line bg-panel">
            <div className="sticky top-0 max-h-screen overflow-y-auto">
              {inspector ?? problemList}
            </div>
          </div>
        ) : inspector ? (
          <Sheet>{inspector}</Sheet>
        ) : null}
      </div>
    </>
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
      className="app-sheet-enter fixed inset-x-0 bottom-0 z-50 max-h-[68vh] overflow-y-auto border-t border-line-strong bg-panel shadow-[0_-12px_32px_-18px_rgba(0,0,0,0.4)] focus-visible:!outline-none"
    >
      {children}
    </div>
  );
}

function SessionHeader({ detail: { session } }: { detail: CodingSessionDetail }) {
  const cost = session.estimated_cost;
  const costOfAll = sessionCost(session);
  const navigate = useNavigate();
  const [deleting, setDeleting] = useState(false);
  const deletion = useDeleteCodingSession();
  const title = session.title ?? UNTITLED_SESSION;
  return (
    <PageHeader
      bordered={false}
      breadcrumbs={[{ label: 'Coding agents', to: '/agents' }, { label: session.repository.name }]}
      title={title}
      status={session.live ? <LiveMark /> : undefined}
      description={
        <>
          {AGENT_NAMES[session.agent]} {session.agent_version}
          {session.branch ? <span className="ml-2 font-mono">{session.branch}</span> : null}
        </>
      }
      actions={
        <Btn kind="ghost" size="sm" onClick={() => setDeleting(true)}>
          Delete from Continua
        </Btn>
      }
    >
      {session.numbers_checked ? null : (
        <p className="m-0 max-w-prose text-[13px] text-warn">{uncheckedText(session)}</p>
      )}
      {session.source_missing ? (
        <p className="m-0 max-w-prose text-[13px] text-fg-2">
          The file of this session is no longer in the folder of {AGENT_NAMES[session.agent]}. This
          is Continua’s copy.
        </p>
      ) : null}
      <PageHeaderStats
        items={[
          { label: 'Length', value: formatDuration(session.length_ms) },
          { label: 'Longest wait', value: formatDuration(session.longest_wait_ms) },
          {
            label: 'New input',
            value: formatTokens(session.tokens.input + session.tokens.cache_write),
          },
          { label: 'Cache read', value: formatTokens(session.tokens.cache_read) },
          { label: 'Output', value: formatTokens(session.tokens.output) },
          ...(costOfAll ? [{ label: 'Estimated cost', value: costOfAll }] : []),
          { label: 'Steps', value: session.step_count },
          ...(session.subagent_count > 0
            ? [{ label: 'Subagents', value: session.subagent_count }]
            : []),
          { label: 'Models', value: session.models.join(', ') },
        ]}
      />
      <p className="m-0 max-w-prose text-xs text-fg-3">
        The tokens are those of the answers in the files of this session. The total that{' '}
        {AGENT_NAMES[session.agent]} shows can be higher.{' '}
        {cost
          ? `The cost is an estimate at the list prices of the API on ${PRICE_DAY.format(new Date(cost.prices_from))}. A subscription does not charge per token.`
          : null}
        {cost?.partial ? ' It leaves out the answers of models without a known price.' : null}
      </p>
      {deleting ? (
        <ConfirmDialog
          title="Delete this session from Continua?"
          action="Delete session"
          busy={deletion.isPending}
          error={deletion.error}
          onClose={() => setDeleting(false)}
          onConfirm={() =>
            deletion.mutate(session.id, { onSuccess: () => navigate('/agents', { replace: true }) })
          }
        >
          Continua deletes its copy of “{title}” and does not read it again. The file of{' '}
          {AGENT_NAMES[session.agent]} stays as it is. This cannot be undone.
        </ConfirmDialog>
      ) : null}
    </PageHeader>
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
      className="block h-10 w-full truncate border-0 border-b border-line bg-panel px-4 text-[13px] text-fg outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-accent"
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
      <div className="border-b border-line px-5 py-4">
        {prompt ? (
          <p className="m-0 max-w-[72ch] whitespace-pre-wrap text-[15px] leading-[23px] text-fg">
            {place ? <FoundText place={place} scrollTo={scrollTo} text={prompt} /> : prompt}
          </p>
        ) : null}
        {isCut ? (
          <p className="m-0 mt-1 text-xs text-fg-3">Only this part of the prompt is here.</p>
        ) : null}
        <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 font-mono text-xs text-fg-3">
          <span>{formatDuration(request.length_ms)}</span>
          <span>{plural(request.step_count, 'step')}</span>
          <span>{formatTokens(request.tokens.output)} output</span>
          <button
            type="button"
            aria-pressed={showAll}
            onClick={onToggleAll}
            className="ml-auto font-sans text-xs text-accent hover:underline"
          >
            {showAll ? 'Fold quiet steps' : 'Show every step'}
          </button>
        </div>
      </div>
      <div className="py-2">
        <StepLane
          key={request.id}
          sessionId={detail.session.id}
          folder={detail.session.repository.path}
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
