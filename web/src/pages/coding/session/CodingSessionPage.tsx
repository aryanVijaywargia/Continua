import { useState, type ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import type { CodingFact, CodingSession, CodingSessionDetail } from '../../../api/coding';
import { ApiError } from '../../../api/client';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { formatTokens } from '../../../utils/format';
import { NumberCard, NumberCards, PartsBar } from '../charts/NumberCard';
import { ConfirmDialog } from '../ConfirmDialog';
import {
  BackLink,
  Bar,
  Card,
  CardHead,
  Dot,
  DUO,
  InBar,
  Label,
  LoadError,
  MAIN_ACTION,
  PAGE,
  QUIET_ACTION,
  SECOND_ACTION,
  STACK,
  TEXT_LINK,
  Waiting,
} from '../kit';
import { useModelColor } from '../home/useHomeChart';
import { NotHere } from '../NotHere';
import { FactLine } from '../parts';
import { findingFor } from '../problemFinding';
import { ProjectIcon } from '../ProjectIcon';
import { fullName, useProjectLook } from '../projectLook';
import {
  useCodingFindings,
  useCodingSession,
  useDeleteCodingSession,
  useTitleOf,
} from '../queries';
import { TokenBar } from '../sessions/SessionPeek';
import { LiveMark } from '../SessionsTable';
import { useCameFrom, useCodingView } from '../view';
import {
  AGENT_NAMES,
  allTokens,
  costText,
  draftPath,
  factText,
  findingPath,
  isProblemFact,
  longDuration,
  modelName,
  NO_RESULTS,
  noProblemText,
  NOT_KNOWN,
  NOT_TYPED,
  PATHS,
  plural,
  problemOf,
  PROBLEM_WORDS,
  requestLength,
  sessionLength,
  sessionPath,
  stepPath,
  UNTITLED_SESSION,
  uncheckedText,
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

/** To the list of sessions, and to the page that led here when that is another one. */
function WayBack() {
  const from = useCameFrom();
  const isList = from?.pathname === PATHS.sessions;
  return (
    <>
      {from && !isList ? (
        <BackLink to={from} state={from.state}>
          {from.pathname === PATHS.home ? 'Home' : 'Back'}
        </BackLink>
      ) : null}
      {/* The list with its filters, when the person came from there. */}
      <BackLink to={isList ? from : PATHS.sessions} state={isList ? from.state : undefined}>
        All sessions
      </BackLink>
    </>
  );
}

function SessionContent({ detail }: { detail: CodingSessionDetail }) {
  const { session } = detail;
  const { advanced, setAdvanced } = useCodingView();
  const isWide = useMediaQuery(THREE_COLUMNS);
  const [search] = useSearchParams();
  const showSteps = advanced || PLACES.some((place) => search.has(place));
  const about = (
    <>
      <Problems detail={detail} />
      <InShort detail={detail} />
      <Tokens session={session} />
      <Details session={session} />
    </>
  );

  return (
    <div className={`${PAGE} ${STACK}`}>
      <InBar>
        <WayBack />
      </InBar>
      <Head session={session} />
      <Numbers detail={detail} />
      {!showSteps ? (
        <div className={DUO}>
          <Requests detail={detail} onShowSteps={() => setAdvanced(true)} />
          <Card label="About this session" className={ABOUT}>
            {about}
          </Card>
        </div>
      ) : (
        <>
          <SessionSteps detail={detail} about={isWide ? about : null} />
          {isWide ? null : (
            <Card label="About this session" className={ABOUT}>
              {about}
            </Card>
          )}
        </>
      )}
    </div>
  );
}

/** From here, what is known about the session has its place beside the steps. */
const THREE_COLUMNS = '(min-width: 1600px)';
const ABOUT = '!p-0';
const PART = 'border-b border-line px-4 py-3.5 last:border-b-0';

/** What the person asked for, and where. */
function Head({ session }: { session: CodingSession }) {
  const { agent, branch, live, models, repository } = session;
  const { setProjects } = useCodingView();
  const titleOf = useTitleOf();
  const { tint } = useProjectLook()(repository.id);
  const colorOf = useModelColor();
  return (
    <header className="pb-1 pt-0.5">
      <h1 className="m-0 text-[22px] font-semibold leading-[1.3] tracking-[-0.015em] [overflow-wrap:anywhere]">
        {titleOf(session)}
      </h1>
      <p className="m-0 mt-1.5 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-fg-2">
        <Link
          to={PATHS.sessions}
          aria-label={`All sessions of ${fullName(repository)}`}
          onClick={() => setProjects([repository.id])}
          className="inline-flex items-center gap-2 font-medium text-fg underline-offset-[3px] hover:underline max-md:min-h-[28px]"
        >
          <ProjectIcon name={repository.name} tint={tint} />
          {fullName(repository)}
        </Link>
        {branch ? <span className="font-mono text-[11px] text-fg-3">{branch}</span> : null}
        <span>{AGENT_NAMES[agent]}</span>
        {models.length > 0 ? (
          models.map((model) => (
            <span key={model} className="inline-flex items-center gap-1.5">
              <Dot color={colorOf(model)} />
              {modelName(model)}
            </span>
          ))
        ) : (
          <span className="text-fg-3">model not recorded</span>
        )}
        <span className="text-fg-3">{whenText(session.last_activity_at)}</span>
        {live ? <LiveMark /> : null}
      </p>
    </header>
  );
}

/** The bar has room for so many parts. */
const PARTS = 30;

/** The requests as parts of the bar. In a long session, some that follow each other are one part. */
function partsOf(requests: CodingSessionDetail['requests']) {
  const each = Math.ceil(requests.length / PARTS);
  const parts: Array<{ isBad: boolean; ms: number }> = [];
  requests.forEach(({ facts, length_ms }, index) => {
    const isBad = facts.some(({ kind }) => isProblemFact(kind));
    if (index % each === 0) parts.push({ isBad, ms: length_ms });
    else {
      const last = parts[parts.length - 1];
      last.ms += length_ms;
      last.isBad ||= isBad;
    }
  });
  return parts;
}

function Numbers({ detail: { requests, session } }: { detail: CodingSessionDetail }) {
  const { estimated_cost, longest_wait_ms, step_count, subagent_count, tokens } = session;
  const own = requests.filter(({ inherited }) => !inherited);
  const all = allTokens(tokens);
  const parts = partsOf(own);
  return (
    <NumberCards label="This session in numbers">
      <NumberCard
        name="Worked"
        value={sessionLength(session.length_ms)}
        note={
          !longest_wait_ms
            ? `since ${whenText(session.started_at)}`
            : `${longDuration(longest_wait_ms)} was the longest wait`
        }
      >
        <PartsBar
          colors={parts.map(({ isBad }) => (isBad ? 'var(--alarm)' : 'var(--series-1)'))}
          parts={parts.map(({ ms }) => ms)}
        />
      </NumberCard>
      <NumberCard
        name="Requests"
        value={session.request_count.toLocaleString('en-US')}
        note={[
          plural(step_count, 'step'),
          ...(subagent_count > 0 ? [plural(subagent_count, 'subagent')] : []),
        ].join(', ')}
      />
      <NumberCard
        name="Tokens"
        value={all === 0 && step_count > 0 ? NOT_KNOWN : formatTokens(all)}
        note={
          all > 0
            ? `${Math.round((100 * tokens.cache_read) / all)}% is the chat, read again`
            : step_count > 0
              ? `${AGENT_NAMES[session.agent]} kept no counts for it`
              : undefined
        }
      >
        <PartsBar parts={[tokens.cache_read, tokens.cache_write, tokens.input, tokens.output]} />
      </NumberCard>
      <NumberCard
        name="Est. cost"
        value={estimated_cost ? costText(estimated_cost) : 'No price'}
        note={
          estimated_cost
            ? `list prices of ${estimated_cost.prices_from}`
            : all === 0 && step_count > 0
              ? 'without tokens there is no cost'
              : 'Continua knows no price for the model'
        }
      />
    </NumberCards>
  );
}

/** What went wrong, with its proof and what to do about it. */
function Problems({ detail }: { detail: CodingSessionDetail }) {
  const { problems, session } = detail;
  if (problemOf(session)) {
    return session.facts.map((fact) =>
      isProblemFact(fact.kind) ? (
        <WhatWentWrong key={fact.kind} detail={detail} fact={fact} kind={fact.kind} />
      ) : null
    );
  }
  // A step can go wrong and be the proof of a suggestion, also in a session that ended well.
  const wrong = problems.filter(({ kind }) => kind !== 'long_wait').length;
  return (
    <p className={`m-0 flex items-center gap-2 ${PART}`}>
      <Dot color={wrong > 0 || NO_RESULTS.has(session.agent) ? 'var(--fg-3)' : 'var(--ok)'} />
      {wrong > 0
        ? `The agent went on after ${plural(wrong, 'step')} that did not work.`
        : noProblemText(session)}
    </p>
  );
}

/** Each request with the time that the agent worked on it. A click opens its steps. */
function Requests({
  detail: { requests },
  onShowSteps,
}: {
  detail: CodingSessionDetail;
  onShowSteps: () => void;
}) {
  const own = requests.filter(({ inherited }) => !inherited);
  const longest = Math.max(1, ...own.map(({ length_ms }) => length_ms));
  return (
    <Card labelledBy="requests" className="!pb-2">
      <CardHead id="requests" title="What you asked" note={plural(own.length, 'request')}>
        <button type="button" onClick={onShowSteps} className={SECOND_ACTION}>
          Show every step
        </button>
      </CardHead>
      <ol className="-mx-2 my-0 list-none p-0">
        {own.map(({ automatic, facts, id, length_ms, number, prompt, step_count }) => {
          const wrong = facts.find(({ kind }) => isProblemFact(kind));
          return (
            <li key={id} className="border-b border-line last:border-b-0">
              <Link
                to={`?request=${number}`}
                className="flex items-start gap-3 rounded-[6px] px-2 py-3 hover:bg-hover"
              >
                <span className="flex h-[22px] w-[22px] shrink-0 items-center justify-center rounded-[6px] bg-sel text-xs font-medium text-fg-2">
                  {number}
                </span>
                <span className="min-w-0 flex-1">
                  <span className="line-clamp-3 block max-w-[76ch] leading-[1.55]">
                    {prompt ?? `Request ${number}`}
                  </span>
                  {automatic ? (
                    <span className="mt-1 block text-xs text-fg-3">{NOT_TYPED}</span>
                  ) : null}
                  {wrong ? (
                    <span className="mt-1 block">
                      <FactLine fact={wrong} />
                    </span>
                  ) : null}
                </span>
                <span className="w-[22%] min-w-[110px] shrink-0 text-xs">
                  <span className="flex justify-between gap-2 text-fg-3">
                    <span className="font-medium text-fg">{requestLength(length_ms)}</span>
                    {plural(step_count, 'step')}
                  </span>
                  <span className="mt-1.5 block">
                    <Bar
                      color={wrong ? 'var(--alarm)' : 'var(--series-1)'}
                      share={length_ms / longest}
                    />
                  </span>
                </span>
              </Link>
            </li>
          );
        })}
      </ol>
    </Card>
  );
}

/** What else the log says for sure, in sentences. */
function InShort({ detail: { session } }: { detail: CodingSessionDetail }) {
  const { continued_from } = session;
  const others = session.facts.filter(({ kind }) => !isProblemFact(kind));
  if (others.length === 0 && !continued_from) return null;
  return (
    <section aria-label="Good to know" className={PART}>
      <Label as="h2">Good to know</Label>
      <ul className="m-0 mt-1 list-none p-0 text-fg-2 [&>li]:py-0.5">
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
    <section aria-label={PROBLEM_WORDS[kind].title} className={PART}>
      <h2 className="m-0 flex items-center gap-2 text-[13px] font-semibold">
        <Dot /> {factText(fact)}
      </h2>
      <p className="m-0 mt-1 max-w-[76ch] text-fg-2">{PROBLEM_WORDS[kind].why}</p>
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

/** What the tokens were for, and what the cost leaves out. */
function Tokens({ session }: { session: CodingSession }) {
  const { agent, estimated_cost, tokens } = session;
  if (allTokens(tokens) === 0) return null;
  return (
    <div className={`${PART} [&>section]:mt-0`}>
      <TokenBar session={session} />
      <p className="m-0 mt-2.5 text-xs text-fg-3">
        Only the tokens in the files of this session. {AGENT_NAMES[agent]} can show more.
        {estimated_cost
          ? ` Cost at the list prices of ${estimated_cost.prices_from}. A plan does not charge by token.`
          : ''}
        {estimated_cost?.partial ? ' Models without a known price are left out.' : ''}
      </p>
    </div>
  );
}

function Details({ session }: { session: CodingSession }) {
  const { agent, branch, folder, repository } = session;
  const path = (folder ?? repository).path;
  const rows: Array<readonly [string, ReactNode]> = [
    ...(path ? [['Folder', <Path key="folder">{path}</Path>] as const] : []),
    ...(branch ? [['Branch', <Path key="branch">{branch}</Path>] as const] : []),
    ['Agent', AGENT_NAMES[agent]],
    ['Started', whenText(session.started_at)],
  ];
  return (
    <section aria-label="Details" className={PART}>
      <Label as="h2">Details</Label>
      <dl className="m-0 mt-1">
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
    </section>
  );
}

function Path({ children }: { children: string }) {
  return <span className="font-mono text-xs">{children}</span>;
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
