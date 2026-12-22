import { useState, type ReactNode } from 'react';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import type { CodingFact, CodingSession, CodingSessionDetail } from '../../../api/coding';
import { ApiError } from '../../../api/client';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { formatTokens } from '../../../utils/format';
import { ConfirmDialog } from '../ConfirmDialog';
import {
  BackLink,
  Label,
  LoadError,
  MAIN_ACTION,
  PAGE,
  PageTitle,
  Planned,
  QUIET_ACTION,
  SECOND_ACTION,
  SectionTitle,
  Waiting,
} from '../kit';
import { NotHere } from '../NotHere';
import { findingFor } from '../problemFinding';
import { useCodingFindings, useCodingSession, useDeleteCodingSession } from '../queries';
import { LiveMark } from '../SessionsTable';
import { useCameFrom, useCodingView } from '../view';
import {
  AGENT_MARKS,
  AGENT_NAMES,
  costText,
  draftPath,
  factText,
  findingPath,
  isProblemFact,
  longDuration,
  modelName,
  PATHS,
  plural,
  problemOf,
  PROBLEM_WORDS,
  sessionPath,
  stepPath,
  uncheckedText,
  UNTITLED_SESSION,
  whenText,
  type ProblemFact,
} from '../words';
import { SessionSteps } from './SessionSteps';

/** What opens the steps also in the simple view: a link to one place of the session. */
const PLACES = ['step', 'request', 'q'];

/** What happened in one session: in short, and with every step behind it. */
export function CodingSessionPage() {
  const { id = '' } = useParams();
  const sessionQuery = useCodingSession(id);
  const detail = sessionQuery.data;
  useDocumentTitle(detail?.session.title ?? 'Session');

  // Before the detail, because the browser can still hold a session that is deleted.
  if (sessionQuery.error instanceof ApiError && sessionQuery.error.status === 404) {
    return (
      <NotHere title="Session not found" linkLabel="All sessions" linkTo={PATHS.sessions}>
        Continua has no session with this id. It may have been deleted.
      </NotHere>
    );
  }
  if (detail) return <SessionContent key={id} detail={detail} />;
  return (
    <div className={PAGE}>
      {sessionQuery.isError ? (
        <LoadError
          title="Could not load the session."
          error={sessionQuery.error}
          onRetry={() => void sessionQuery.refetch()}
          retrying={sessionQuery.isFetching}
        />
      ) : (
        <Waiting className="h-[320px]" />
      )}
    </div>
  );
}

function SessionContent({ detail }: { detail: CodingSessionDetail }) {
  const { session } = detail;
  const { advanced, setAdvanced } = useCodingView();
  const [search] = useSearchParams();
  const from = useCameFrom();
  const showSteps = advanced || PLACES.some((place) => search.has(place));
  const problem = problemOf(session);
  // A step can go wrong and be the proof of a suggestion, also in a session that ended well.
  const wrong = detail.problems.filter(({ kind }) => kind !== 'long_wait').length;
  const tone = problem ? 'bg-err-bg text-err' : wrong > 0 ? 'bg-soft text-fg' : 'bg-good text-ok';

  return (
    <>
      <div className={`${PAGE} ${showSteps ? '!pb-8' : ''}`}>
        {advanced ? (
          <BackLink to={PATHS.sessions}>All sessions</BackLink>
        ) : (
          <BackLink to={from ?? PATHS.home} state={from?.state}>
            {from && from.pathname !== PATHS.home ? 'Back' : 'Home'}
          </BackLink>
        )}
        <p className="m-0 mt-5 flex flex-wrap gap-x-2 text-[13px] text-fg-3">
          <span>{session.repository.name}</span>
          <span aria-hidden="true">·</span>
          <span>
            <span aria-hidden="true">{AGENT_MARKS[session.agent]}</span>{' '}
            {AGENT_NAMES[session.agent]}
          </span>
          <span aria-hidden="true">·</span>
          <span>{session.models.map(modelName).join(', ') || 'model not recorded'}</span>
          <span aria-hidden="true">·</span>
          <span>{whenText(session.last_activity_at)}</span>
          {session.live ? <LiveMark /> : null}
        </p>
        <PageTitle>
          <span className="font-normal text-fg-3">You asked:</span>{' '}
          {session.title ?? UNTITLED_SESSION}
        </PageTitle>
        <div className="mt-5 grid gap-x-12 gap-y-8 lg:grid-cols-[minmax(0,1fr)_318px]">
          <div className="min-w-0">
            <p className={`m-0 rounded-[7px] px-4 py-3 font-bold ${tone}`}>
              {problem
                ? `${PROBLEM_WORDS[problem.kind as ProblemFact].title}.`
                : wrong > 0
                  ? `The agent went on after ${plural(wrong, 'step')} that did not work.`
                  : 'Continua saw no problem in this session.'}
            </p>
            <InShort detail={detail} />
            {session.facts.map((fact) =>
              isProblemFact(fact.kind) ? (
                <WhatWentWrong key={fact.kind} detail={detail} fact={fact} kind={fact.kind} />
              ) : null
            )}
            {showSteps ? null : (
              <div className="mt-7 flex flex-wrap items-center gap-x-5 gap-y-3 rounded-[10px] bg-soft px-5 py-4">
                <p className="m-0 min-w-0 flex-[1_1_300px] leading-[1.5] text-fg-2">
                  <strong className="block text-fg">This is the short version.</strong>
                  The advanced view also shows each step, command and output of the session.
                </p>
                <button type="button" className={SECOND_ACTION} onClick={() => setAdvanced(true)}>
                  Turn on the advanced view
                </button>
              </div>
            )}
          </div>
          <Facts session={session} />
        </div>
      </div>
      {showSteps ? <SessionSteps detail={detail} /> : null}
    </>
  );
}

/** What the log says for sure, in sentences. */
function InShort({ detail: { requests, session } }: { detail: CodingSessionDetail }) {
  const { continued_from } = session;
  const own = requests.filter((request) => !request.inherited);
  const others = session.facts.filter(({ kind }) => !isProblemFact(kind));
  return (
    <section aria-labelledby="in-short" className="mt-6">
      <SectionTitle id="in-short">In short</SectionTitle>
      <ul className="m-0 mt-2 list-disc space-y-1.5 pl-5 leading-[1.5] text-fg-2">
        <li>
          You wrote {plural(session.request_count, 'request')}, and the agent worked{' '}
          {longDuration(session.length_ms)} on {session.request_count === 1 ? 'it' : 'them'}.
        </li>
        {own.length > 1 && own.at(-1)?.prompt ? (
          <li>
            <span className="line-clamp-2">The last request: “{own.at(-1)!.prompt}”</span>
          </li>
        ) : null}
        {others.map((fact) => (
          <li key={fact.kind}>
            {factText(fact)}. {fact.step ? <Proof to={stepPath(fact.step)}>proof</Proof> : null}
          </li>
        ))}
        {continued_from ? (
          <li>
            It continues{' '}
            <Link
              to={sessionPath(continued_from.session_id)}
              className="font-semibold text-accent hover:underline"
            >
              {continued_from.title ?? 'an earlier session'}
            </Link>
            .
          </li>
        ) : null}
      </ul>
      <p className="m-0 mt-2.5 text-[12.5px] text-fg-3">
        Counted from the log. What the agent did, told by AI: <Planned />
      </p>
    </section>
  );
}

const PROOFS_SHOWN = 3;
const clock = new Intl.DateTimeFormat('en-US', {
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
});

function WhatWentWrong({
  detail: { problems, session },
  fact,
  kind,
}: {
  detail: CodingSessionDetail;
  fact: CodingFact;
  kind: ProblemFact;
}) {
  const findings = useCodingFindings().data?.findings;
  const finding = findings && findingFor(fact, session, findings, problems);
  const drafts = finding && !finding.drafts_off ? finding.drafts : [];
  const proofs = proofsOf(fact, problems);
  // What was blocked can be any tool. The other problems are of shell commands.
  const prompt = kind === 'blocked_calls' ? '' : '$ ';
  return (
    <section
      aria-label={PROBLEM_WORDS[kind].title}
      className="mt-6 rounded-[10px] border border-line-strong px-5 py-4 shadow-[inset_4px_0_0_var(--alarm)]"
    >
      <h2 className="m-0 text-base font-bold">{factText(fact)}</h2>
      <p className="m-0 mt-1.5 max-w-[68ch] leading-[1.5] text-fg-2">{PROBLEM_WORDS[kind].why}</p>
      {proofs.length > 0 ? (
        <>
          <Label as="h3" className="mt-4">
            The proof, from the session log
          </Label>
          <ol className="m-0 mt-2 list-none space-y-1.5 p-0">
            {proofs.map(({ at, step, title }) => (
              <li key={step.step_id}>
                <Link
                  to={stepPath(step)}
                  aria-label={`Open the step: ${title ?? step.seq}`}
                  className="flex items-start gap-3 hover:underline"
                >
                  <span className="shrink-0 pt-[9px] font-mono text-[12.5px] text-fg-3">
                    {clock.format(new Date(at))}
                  </span>
                  <span className="min-w-0 flex-1 rounded-[7px] border border-line bg-soft px-3 py-2 font-mono text-[12.5px] leading-[1.5] text-fg">
                    <span className="line-clamp-3 break-words">
                      {title ? `${prompt}${title}` : `Step ${step.seq}`}
                    </span>
                  </span>
                </Link>
              </li>
            ))}
          </ol>
        </>
      ) : fact.step ? (
        <Link to={stepPath(fact.step)} className={`mt-3 ${SECOND_ACTION}`}>
          Open the step
        </Link>
      ) : null}
      {finding ? (
        <div className="mt-4 flex flex-wrap items-center gap-2">
          {drafts.map((draft, index) => (
            <Link
              key={draft}
              to={draftPath(finding.id, draft)}
              className={index === 0 ? MAIN_ACTION : SECOND_ACTION}
            >
              {draft === 'skill' ? 'Create a skill' : 'Create an eval'}
            </Link>
          ))}
          <Link to={findingPath(finding.id)} className={QUIET_ACTION}>
            It came back in {plural(finding.session_count, 'session')}: what to change
          </Link>
        </div>
      ) : null}
    </section>
  );
}

/** The steps that show a problem, the first ones of them. */
function proofsOf({ kind, label, step }: CodingFact, all: CodingSessionDetail['problems']) {
  const steps = all.filter((problem) => {
    if (kind === 'unmarked_failures') return problem.kind === 'unmarked_failure';
    if (kind === 'blocked_calls') return problem.kind === 'blocked';
    if (kind === 'failed_again' && label && step) {
      // The fact names the first failure of the row. An earlier one is not a part of it.
      return (
        problem.kind === 'error' &&
        problem.title === label &&
        problem.step.subagent_id === step.subagent_id &&
        problem.step.seq >= step.seq
      );
    }
    return problem.step.step_id === step?.step_id;
  });
  return steps.slice(0, PROOFS_SHOWN);
}

function Proof({ children, to }: { children: ReactNode; to: string }) {
  return (
    <Link to={to} className="font-semibold text-accent hover:underline">
      {children}
    </Link>
  );
}

function Facts({ session }: { session: CodingSession }) {
  const { tokens } = session;
  const rows: Array<readonly [string, ReactNode]> = [
    ['Worked for', longDuration(session.length_ms)],
    ...(session.longest_wait_ms === undefined
      ? []
      : [['Longest wait', longDuration(session.longest_wait_ms)] as const]),
    ['Steps', session.step_count],
    ...(session.subagent_count > 0 ? [['Subagents', session.subagent_count] as const] : []),
    ['New input', formatTokens(tokens.input + tokens.cache_write)],
    ['Read from cache', formatTokens(tokens.cache_read)],
    ['Output', formatTokens(tokens.output)],
    ['Estimated cost', costText(session.estimated_cost)],
  ];
  return (
    <aside aria-label="Facts">
      <dl className="m-0 border-t border-line">
        {rows.map(([label, value]) => (
          <div key={label} className="flex justify-between gap-4 border-b border-line py-2">
            <dt className="text-fg-2">{label}</dt>
            <dd className="m-0 text-right font-bold tabular-nums">{value}</dd>
          </div>
        ))}
      </dl>
      <p className="m-0 mt-2 text-[12.5px] leading-[1.45] text-fg-3">
        Tokens are those in the files of this session. {AGENT_NAMES[session.agent]} can show more.
        {session.estimated_cost
          ? ` The cost is what they would be at the list prices of ${session.estimated_cost.prices_from}. A plan does not charge by token.`
          : ''}
        {session.estimated_cost?.partial ? ' Models without a known price are left out.' : ''}
      </p>
      <Label as="h3" className="mt-6">
        Folder
      </Label>
      <p className="m-0 mt-1.5 break-all font-mono text-[12.5px]">
        {session.repository.path ?? session.repository.name}
      </p>
      {session.branch ? (
        <p className="m-0 mt-1 text-[12.5px] text-fg-3">
          Branch <span className="break-all font-mono">{session.branch}</span>
        </p>
      ) : null}
      {session.numbers_checked ? null : (
        <p className="m-0 mt-4 text-[13px] leading-[1.45] text-warn">{uncheckedText(session)}</p>
      )}
      {session.source_missing ? (
        <p className="m-0 mt-4 text-[13px] leading-[1.45] text-fg-2">
          The file of this session is no longer in the folder of {AGENT_NAMES[session.agent]}. This
          is Continua’s copy.
        </p>
      ) : null}
      <DeleteSession session={session} />
    </aside>
  );
}

function DeleteSession({ session }: { session: CodingSession }) {
  const navigate = useNavigate();
  const { advanced } = useCodingView();
  const [asking, setAsking] = useState(false);
  const deletion = useDeleteCodingSession();
  return (
    <>
      <button
        type="button"
        className="mt-5 text-[13px] font-semibold text-fg-3 hover:text-err hover:underline max-md:min-h-[40px]"
        onClick={() => setAsking(true)}
      >
        Delete from Continua
      </button>
      {asking ? (
        <ConfirmDialog
          title="Delete this session from Continua?"
          action="Delete session"
          busy={deletion.isPending}
          error={deletion.error}
          onClose={() => setAsking(false)}
          onConfirm={() =>
            deletion.mutate(session.id, {
              onSuccess: () =>
                navigate(advanced ? PATHS.sessions : PATHS.home, {
                  replace: true,
                }),
            })
          }
        >
          Continua deletes its copy of “{session.title ?? UNTITLED_SESSION}” and does not read it
          again. The file of {AGENT_NAMES[session.agent]} stays as it is. This cannot be undone.
        </ConfirmDialog>
      ) : null}
    </>
  );
}
