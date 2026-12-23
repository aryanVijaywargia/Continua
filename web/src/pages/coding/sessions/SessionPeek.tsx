import type { ReactNode } from 'react';
import { ArrowRight, ChevronRight } from 'lucide-react';
import { Link } from 'react-router-dom';
import type { CodingRequest, CodingSession, CodingSessionDetail } from '../../../api/coding';
import { formatTokens } from '../../../utils/format';
import { LegendItem } from '../charts/parts';
import { useModelColor } from '../home/useHomeChart';
import { Bar, Card, Dot, Label, LoadError, MAIN_ACTION, Waiting } from '../kit';
import { ProjectIcon } from '../ProjectIcon';
import { fullName, useProjectLook } from '../projectLook';
import { useCodingSession, useTitleOf } from '../queries';
import { LiveMark } from '../SessionsTable';
import {
  AGENT_NAMES,
  allTokens,
  costText,
  factText,
  isProblemFact,
  matchPath,
  modelName,
  NO_RESULTS,
  noProblemText,
  plural,
  PROBLEM_WORDS,
  requestLength,
  sessionLength,
  sessionPath,
  stepPath,
  whenText,
} from '../words';

const REQUESTS = 6;
const PROOFS = 3;
const TOKEN_PARTS = [
  { kind: 'cache_read', name: 'Chat, read again' },
  { kind: 'cache_write', name: 'New, kept' },
  { kind: 'input', name: 'New, read once' },
  { kind: 'output', name: 'Written' },
] as const;

/** One session in short, beside the list. */
export function SessionPeek({ q = '', session }: { q?: string; session: CodingSession }) {
  const { data, error, isError, refetch } = useCodingSession(session.id);
  const { tint } = useProjectLook()(session.repository.id);
  const titleOf = useTitleOf();
  const colorOf = useModelColor();
  const { found, id } = session;
  // With a search, it opens at the place that was found, as a click on the row does.
  const path = found && q ? matchPath(id, found.best, q) : sessionPath(id);
  return (
    <Card label={`The session ${titleOf(session)}`} className="!px-5 !pb-5 !pt-4">
      <div className="flex min-h-7 items-center gap-2 text-xs text-fg-3">
        <ProjectIcon name={session.repository.name} tint={tint} />
        <span className="truncate font-medium text-fg-2">{fullName(session.repository)}</span>
        <span className="shrink-0">{whenText(session.last_activity_at)}</span>
        {session.live ? <LiveMark /> : null}
        <Link to={path} className={`ml-auto shrink-0 ${MAIN_ACTION}`}>
          Open session
          <ArrowRight aria-hidden="true" className="h-3.5 w-3.5" />
        </Link>
      </div>
      <h2 className="m-0 mt-2.5 text-lg font-semibold leading-[1.3] tracking-[-0.01em] [overflow-wrap:anywhere]">
        {titleOf(session)}
      </h2>
      <p className="m-0 mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg-2">
        <span>{AGENT_NAMES[session.agent]}</span>
        {session.models.map((model) => (
          <span key={model} className="inline-flex items-center gap-1.5">
            <Dot color={colorOf(model)} />
            {modelName(model)}
          </span>
        ))}
        {session.branch ? (
          <span className="min-w-0 truncate font-mono text-[11px] text-fg-3">{session.branch}</span>
        ) : null}
      </p>

      <Stats
        items={[
          ['Worked', sessionLength(session.length_ms)],
          ['Requests', session.request_count.toLocaleString('en-US')],
          ['Steps', session.step_count.toLocaleString('en-US')],
          ['Est. cost', costText(session.estimated_cost).replace('no known price', 'no price')],
        ]}
      />

      {data ? (
        <>
          <Wrong detail={data} />
          <Asked detail={data} />
        </>
      ) : isError ? (
        <div className="mt-4">
          <LoadError title="Could not load it." error={error} onRetry={() => void refetch()} />
        </div>
      ) : (
        <Waiting className="mt-4 h-[320px] !border-0 !bg-soft" />
      )}
      <TokenBar session={session} />
    </Card>
  );
}

export function Stats({ items }: { items: ReadonlyArray<readonly [string, ReactNode]> }) {
  return (
    <dl className="m-0 mt-4 grid auto-cols-fr grid-flow-col divide-x divide-line rounded-[8px] border border-line bg-raised">
      {items.map(([name, value]) => (
        <div key={name} className="min-w-0 px-3 py-2">
          <dt className="text-xs text-fg-3">{name}</dt>
          <dd className="m-0 truncate text-[15px] font-semibold tracking-[-0.01em] max-md:whitespace-normal max-md:[overflow-wrap:anywhere]">
            {value}
          </dd>
        </div>
      ))}
    </dl>
  );
}

function Wrong({ detail: { problems, session } }: { detail: CodingSessionDetail }) {
  const facts = session.facts.filter(({ kind }) => isProblemFact(kind));
  if (facts.length === 0) {
    return (
      <p className="m-0 mt-4 flex items-center gap-2 rounded-[8px] bg-soft px-3 py-2.5 text-fg-2">
        <Dot color={NO_RESULTS.has(session.agent) ? 'var(--fg-3)' : 'var(--ok)'} />
        {noProblemText(session)}
      </p>
    );
  }
  const proofs = problems.filter(({ kind }) => kind !== 'long_wait').slice(0, PROOFS);
  return (
    <section
      aria-label="What went wrong"
      className="mt-4 rounded-[8px] border border-err-line bg-err-bg px-3 py-2.5"
    >
      {facts.map((fact) => (
        <div key={fact.kind}>
          <h3 className="m-0 flex items-center gap-2 text-[13px] font-semibold">
            <Dot /> {factText(fact)}
          </h3>
          {isProblemFact(fact.kind) ? (
            <p className="m-0 mt-0.5 text-xs leading-[1.5] text-fg-2">
              {PROBLEM_WORDS[fact.kind].why}
            </p>
          ) : null}
        </div>
      ))}
      <ol className="m-0 mt-2 list-none space-y-0.5 p-0">
        {proofs.map(({ step, title }) => (
          <li key={step.step_id}>
            <Link
              to={stepPath(step)}
              className="flex items-center gap-2 rounded-[5px] bg-code px-2 py-1 font-mono text-xs hover:bg-hover"
            >
              <span className="min-w-0 flex-1 truncate">{title ?? `Step ${step.seq}`}</span>
              <ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0 text-fg-3" />
            </Link>
          </li>
        ))}
      </ol>
    </section>
  );
}

/** Each request with the time that the agent worked on it. */
function Asked({ detail: { requests, session } }: { detail: CodingSessionDetail }) {
  const own = requests.filter(({ inherited }) => !inherited);
  const most = Math.max(1, ...own.map(({ length_ms }) => length_ms));
  return (
    <section aria-label="What you asked" className="mt-5">
      <Label as="h3">What you asked</Label>
      <ol className="m-0 mt-1 list-none p-0">
        {own.slice(0, REQUESTS).map((request) => (
          <Asking key={request.id} request={request} sessionId={session.id} most={most} />
        ))}
      </ol>
      {own.length > REQUESTS ? (
        <p className="m-0 mt-1 text-xs text-fg-3">
          and {plural(own.length - REQUESTS, 'more request')}
        </p>
      ) : null}
    </section>
  );
}

function Asking({
  most,
  request,
  sessionId,
}: {
  most: number;
  request: CodingRequest;
  sessionId: string;
}) {
  const isBad = request.facts.some(({ kind }) => isProblemFact(kind));
  return (
    <li>
      <Link
        to={`${sessionPath(sessionId)}?request=${request.number}`}
        className="-mx-2 flex items-start gap-2.5 rounded-[6px] px-2 py-1.5 hover:bg-hover"
      >
        <span className="w-4 shrink-0 text-right text-xs leading-[1.6] text-fg-3">
          {request.number}
        </span>
        <span className="line-clamp-2 min-w-0 flex-1 leading-[1.45]">
          {request.prompt ?? `Request ${request.number}`}
        </span>
        <span className="w-[92px] shrink-0 text-right text-xs text-fg-3">
          {requestLength(request.length_ms)}
          <span className="mt-1 block">
            <Bar
              color={isBad ? 'var(--alarm)' : 'var(--series-1)'}
              share={request.length_ms / most}
            />
          </span>
        </span>
      </Link>
    </li>
  );
}

/** What the tokens of a session were for. */
export function TokenBar({ session: { tokens } }: { session: CodingSession }) {
  const all = allTokens(tokens);
  if (all === 0) return null;
  return (
    <section aria-label="Tokens" className="mt-5">
      <div className="flex items-baseline justify-between">
        <Label as="h3">Tokens</Label>
        <span className="text-xs font-medium">{formatTokens(all)}</span>
      </div>
      <span aria-hidden="true" className="mt-2 flex h-2 gap-0.5">
        {TOKEN_PARTS.map(({ kind }, index) =>
          tokens[kind] > 0 ? (
            <span
              key={kind}
              className="min-w-[2px] rounded-[2px]"
              style={{ background: `var(--part-${index + 1})`, flex: `${tokens[kind]} 1 0` }}
            />
          ) : null
        )}
      </span>
      <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-fg-3">
        {TOKEN_PARTS.map(({ kind, name }, index) => (
          <LegendItem key={kind} color={`var(--part-${index + 1})`}>
            {name} <span className="text-fg-2">{formatTokens(tokens[kind])}</span>
          </LegendItem>
        ))}
      </div>
    </section>
  );
}
