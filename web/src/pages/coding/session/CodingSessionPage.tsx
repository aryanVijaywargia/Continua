import { useState, type ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import type { CodingFact, CodingSession, CodingSessionDetail } from '../../../api/coding';
import { ApiError } from '../../../api/client';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { formatTokens } from '../../../utils/format';
import { ConfirmDialog } from '../ConfirmDialog';
import {
  Action,
  BackLink,
  Bar,
  Card,
  CardHead,
  Dot,
  DUO,
  HERO,
  InBar,
  LoadError,
  MAIN_ACTION,
  PAGE,
  Planned,
  QUIET_ACTION,
  SECOND_ACTION,
  STACK,
  TEXT_LINK,
  Waiting,
} from '../kit';
import { NotHere } from '../NotHere';
import { findingFor } from '../problemFinding';
import { ProjectIcon } from '../ProjectIcon';
import { fullName, useProjectLook } from '../projectLook';
import { useCodingFindings, useCodingSession, useDeleteCodingSession } from '../queries';
import { LiveMark } from '../SessionsTable';
import { useCameFrom, useCodingView } from '../view';
import {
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
      <InBar>
        <WayBack />
      </InBar>
      {sessionQuery.isError ? (
        <LoadError
          title="Could not load the session."
          error={sessionQuery.error}
          onRetry={() => void sessionQuery.refetch()}
          retrying={sessionQuery.isFetching}
        />
      ) : (
        <div className={DUO}>
          <Waiting className="h-[280px]" />
          <Waiting className="h-[320px]" />
        </div>
      )}
    </div>
  );
}

function WayBack() {
  const { advanced } = useCodingView();
  const from = useCameFrom();
  return advanced ? (
    <BackLink
      // The list with its filters, when the person came from there.
      to={from?.pathname === PATHS.sessions ? from : PATHS.sessions}
      state={from?.state}
    >
      All sessions
    </BackLink>
  ) : (
    <BackLink to={from ?? PATHS.home} state={from?.state}>
      {from && from.pathname !== PATHS.home ? 'Back' : 'Home'}
    </BackLink>
  );
}

function SessionContent({ detail }: { detail: CodingSessionDetail }) {
  const { session } = detail;
  const { advanced, setAdvanced } = useCodingView();
  const [search] = useSearchParams();
  const showSteps = advanced || PLACES.some((place) => search.has(place));

  return (
    <div className={`${PAGE} ${STACK}`}>
      <InBar>
        <WayBack />
      </InBar>
      <div className={DUO}>
        <div className={STACK}>
          <Asked detail={detail} />
          <InShort detail={detail} />
          {showSteps ? null : (
            <Card
              label="Advanced view"
              className="flex flex-wrap items-center gap-x-5 gap-y-2 !py-2.5"
            >
              <p className="m-0 min-w-0 flex-[1_1_260px] text-xs text-fg-3">
                The advanced view also shows each step, command and output.
              </p>
              <Action onClick={() => setAdvanced(true)}>Turn on the advanced view</Action>
            </Card>
          )}
        </div>
        <div className={STACK}>
          <Details session={session} />
          <Tokens session={session} />
        </div>
      </div>
      {showSteps ? <SessionSteps detail={detail} /> : null}
    </div>
  );
}

/** What the person asked for, and what went wrong with it. */
function Asked({ detail }: { detail: CodingSessionDetail }) {
  const { problems, session } = detail;
  const { live, models, repository } = session;
  const { tint } = useProjectLook()(repository.id);
  // A step can go wrong and be the proof of a suggestion, also in a session that ended well.
  const wrong = problems.filter(({ kind }) => kind !== 'long_wait').length;
  return (
    <Card labelledBy="asked" className="!pb-5 !pt-[18px] md:!px-5">
      <h1 id="asked" className={HERO}>
        {session.title ?? UNTITLED_SESSION}
      </h1>
      <p className="m-0 mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-3">
        <ProjectIcon name={repository.name} tint={tint} />
        <span>
          {[
            fullName(repository),
            ...(models.length > 0 ? models.map(modelName) : ['model not recorded']),
            whenText(session.last_activity_at),
          ].join(', ')}
        </span>
        {live ? <LiveMark /> : null}
      </p>
      {problemOf(session) ? (
        session.facts.map((fact) =>
          isProblemFact(fact.kind) ? (
            <WhatWentWrong key={fact.kind} detail={detail} fact={fact} kind={fact.kind} />
          ) : null
        )
      ) : (
        <p className="m-0 mt-4 flex items-center gap-2">
          <Dot color={wrong > 0 ? 'var(--fg-3)' : 'var(--ok)'} />
          {wrong > 0
            ? `The agent went on after ${plural(wrong, 'step')} that did not work.`
            : 'Continua saw no problem in this session.'}
        </p>
      )}
    </Card>
  );
}

/** What the log says for sure, in sentences. */
function InShort({ detail: { requests, session } }: { detail: CodingSessionDetail }) {
  const { continued_from } = session;
  const own = requests.filter((request) => !request.inherited);
  const others = session.facts.filter(({ kind }) => !isProblemFact(kind));
  return (
    <Card labelledBy="in-short">
      <CardHead id="in-short" title="In short" note="Counted from the log" />
      <ul className="m-0 list-none p-0 text-fg-2 [&>li]:border-b [&>li]:border-line [&>li]:py-1.5">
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
            {factText(fact)}.{' '}
            {fact.step ? (
              <Link to={stepPath(fact.step)} className={TEXT_LINK}>
                proof
              </Link>
            ) : null}
          </li>
        ))}
        {continued_from ? (
          <li>
            It continues{' '}
            <Link to={sessionPath(continued_from.session_id)} className={TEXT_LINK}>
              {continued_from.title ?? 'an earlier session'}
            </Link>
            .
          </li>
        ) : null}
      </ul>
      <p className="m-0 mt-2.5 text-xs text-fg-3">
        What the agent did, told by AI <Planned />
      </p>
    </Card>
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
    <section aria-label={PROBLEM_WORDS[kind].title} className="mt-[18px] border-t border-line pt-4">
      <h2 className="m-0 flex items-center gap-2 text-[13px] font-semibold">
        <Dot /> {factText(fact)}
      </h2>
      <p className="m-0 mt-1 max-w-[80ch] text-fg-2">{PROBLEM_WORDS[kind].why}</p>
      {proofs.length > 0 ? (
        <ol
          aria-label="The proof, from the session log"
          className="m-0 mt-3 list-none space-y-1 p-0"
        >
          {proofs.map(({ at, step, title }) => (
            <li key={step.step_id}>
              <Link
                to={stepPath(step)}
                aria-label={`Open the step: ${title ?? step.seq}`}
                className="group flex items-start gap-3.5 rounded-[6px] bg-code px-2.5 py-[7px] font-mono text-xs leading-[18px] hover:bg-hover max-md:py-[11px]"
              >
                <span className="shrink-0 text-fg-3">{clock.format(new Date(at))}</span>
                <span className="line-clamp-3 min-w-0 flex-1 break-words text-fg">
                  {title ? `${prompt}${title}` : `Step ${step.seq}`}
                </span>
                <ChevronRight
                  aria-hidden="true"
                  className="mt-[3px] h-3 w-3 shrink-0 text-fg-3 group-hover:text-fg"
                />
              </Link>
            </li>
          ))}
        </ol>
      ) : fact.step ? (
        <Link to={stepPath(fact.step)} className={`mt-3 ${SECOND_ACTION}`}>
          Open the step
        </Link>
      ) : null}
      {finding ? (
        <div className="mt-3 flex flex-wrap items-center gap-2">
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

function Details({ session }: { session: CodingSession }) {
  const { agent, branch, longest_wait_ms, repository, subagent_count } = session;
  const rows: Array<readonly [string, ReactNode]> = [
    ...(repository.path ? [['Folder', <Path key="folder">{repository.path}</Path>] as const] : []),
    ...(branch ? [['Branch', <Path key="branch">{branch}</Path>] as const] : []),
    ['Agent', AGENT_NAMES[agent]],
    ['Started', whenText(session.started_at)],
    ['Worked for', longDuration(session.length_ms)],
    ...(longest_wait_ms === undefined
      ? []
      : [['Longest wait', longDuration(longest_wait_ms)] as const]),
    ['Steps', session.step_count.toLocaleString('en-US')],
    ...(subagent_count > 0 ? [['Subagents', subagent_count] as const] : []),
  ];
  return (
    <Card labelledBy="details">
      <CardHead id="details" title="Details" />
      <dl className="m-0">
        {rows.map(([label, value]) => (
          <div key={label} className="flex gap-3 border-b border-line py-1.5">
            <dt className="w-24 shrink-0 text-fg-3">{label}</dt>
            <dd className="m-0 min-w-0 flex-1 text-right [overflow-wrap:anywhere]">{value}</dd>
          </div>
        ))}
      </dl>
      {session.numbers_checked ? null : (
        <p className="m-0 mt-2.5 text-xs text-warn">{uncheckedText(session)}</p>
      )}
      {session.source_missing ? (
        <p className="m-0 mt-2.5 text-xs text-fg-2">
          The file of this session is no longer in the folder of {AGENT_NAMES[agent]}. This is
          Continua’s copy.
        </p>
      ) : null}
      <DeleteSession session={session} />
    </Card>
  );
}

function Path({ children }: { children: string }) {
  return <span className="font-mono text-xs">{children}</span>;
}

/** What the agent read and wrote, and what that is worth by list prices. */
function Tokens({ session: { agent, estimated_cost, tokens } }: { session: CodingSession }) {
  const parts = [
    { name: 'New input', count: tokens.input + tokens.cache_write },
    { name: 'Read from cache', count: tokens.cache_read },
    { name: 'Output', count: tokens.output },
  ];
  const most = Math.max(1, ...parts.map(({ count }) => count));
  return (
    <Card labelledBy="tokens">
      <CardHead id="tokens" title="Tokens and cost" />
      <dl className="m-0">
        {parts.map(({ count, name }) => (
          <div key={name} className="flex flex-wrap items-baseline gap-x-3 pb-2.5">
            <dt className="flex-1">{name}</dt>
            <dd className="m-0 font-medium">{formatTokens(count)}</dd>
            <dd aria-hidden="true" className="m-0 mt-1.5 w-full">
              <Bar share={count / most} />
            </dd>
          </div>
        ))}
        <div className="flex items-baseline gap-3 border-t border-line pt-2.5">
          <dt className="flex-1">Estimated cost</dt>
          <dd className="m-0 font-semibold">{costText(estimated_cost)}</dd>
        </div>
      </dl>
      <p className="m-0 mt-2.5 text-xs text-fg-3">
        Only the tokens in the files of this session. {AGENT_NAMES[agent]} can show more.
        {estimated_cost
          ? ` Cost at the list prices of ${estimated_cost.prices_from}. A plan does not charge by token.`
          : ''}
        {estimated_cost?.partial ? ' Models without a known price are left out.' : ''}
      </p>
    </Card>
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
        className={`-ml-2 mt-2 hover:!text-err ${QUIET_ACTION}`}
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
