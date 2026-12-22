import { useEffect, useState, type ReactNode } from 'react';
import { Link, useLocation } from 'react-router-dom';
import type { CodingClaim, CodingFinding, CodingFindingKind } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { ReasonForm } from '../findings/ReasonForm';
import {
  Chip,
  Code,
  LoadError,
  MAIN_ACTION,
  PAGE,
  PageTitle,
  PlannedAction,
  QUIET_ACTION,
  SECOND_ACTION,
  SectionTitle,
  Sentence,
  TEXT_LINK,
  WaitingRows,
  type ChipTone,
} from '../kit';
import { useDecideCodingFinding } from '../queries';
import {
  AGENT_NAMES,
  comparisonText,
  draftPath,
  findingPath,
  findingTitle,
  plural,
  proofPath,
  sinceChangeText,
  whenInSentence,
} from '../words';
import { ScopeChip } from './ScopeChip';
import { useSuggestions, type Suggestion } from './useSuggestions';

const KIND_CHIPS: Partial<Record<CodingFindingKind, { text: string; tone: ChipTone }>> = {
  unmarked_failures: { text: 'A problem that comes back', tone: 'bad' },
  worked_instead: { text: 'A problem that comes back', tone: 'bad' },
  repeated: { text: 'Something you repeat', tone: 'accent' },
};

/** What the person can change or make, each with what Continua saw, and what they decided before. */
export function SuggestionsPage() {
  useDocumentTitle('Suggestions');
  const { claimsQuery, findings, findingsQuery, open } = useSuggestions();
  const { hash } = useLocation();
  const linked = open.find(({ id }) => `#${id}` === hash)?.id;
  // The browser looks for the place of a link before the suggestions are here.
  useEffect(() => {
    if (!linked) return;
    const place = document.getElementById(linked);
    place?.scrollIntoView();
    place?.focus({ preventScroll: true });
  }, [linked]);

  return (
    <div className={PAGE}>
      <PageTitle lead="What came back in your sessions, over all the time that Continua knows. Each one says what Continua saw, and if it is about one project or your whole setup. Nothing changes unless you change it.">
        Suggestions
      </PageTitle>
      <div className="mt-5 flex flex-wrap items-center gap-x-4 gap-y-2.5 rounded-[10px] bg-soft px-4 py-3">
        <span className="font-bold">When a change is needed:</span>
        <span className="rounded-[7px] border border-line-strong bg-raised px-3 py-1.5 font-semibold">
          Ask me first
        </span>
        <PlannedAction>Full access</PlannedAction>
        <span className="min-w-0 flex-[1_1_300px] text-[13px] leading-[1.45] text-fg-2">
          Today you make the change yourself, from a draft. Later you say yes here or in your coding
          agent.
        </span>
      </div>
      {[findingsQuery, claimsQuery].map((query, index) =>
        query.isError && !query.data ? (
          <LoadError
            key={index}
            title={
              index === 0 ? 'Could not load the suggestions.' : 'Could not load a part of them.'
            }
            error={query.error}
            onRetry={() => void query.refetch()}
          />
        ) : null
      )}
      {findingsQuery.isPending ? (
        <WaitingRows rows={4} />
      ) : findingsQuery.data && claimsQuery.data && open.length === 0 ? (
        <p className="mt-7 max-w-[72ch] leading-[1.5] text-fg-2">
          Nothing to change right now. A suggestion shows up here when something comes back in
          several sessions of a project.
        </p>
      ) : (
        open.map((suggestion) => <SuggestionItem key={suggestion.id} suggestion={suggestion} />)
      )}
      <Decided findings={findings} />
    </div>
  );
}

function SuggestionItem({ suggestion }: { suggestion: Suggestion }) {
  const { claim, finding, id, title } = suggestion;
  const chip = (finding && KIND_CHIPS[finding.kind]) ?? {
    text: 'Worth a look',
    tone: 'look' as const,
  };
  return (
    <article
      id={id}
      tabIndex={-1}
      aria-labelledby={`${id}-title`}
      className="scroll-mt-[calc(var(--top)+16px)] border-b border-line py-7"
    >
      <div className="flex flex-wrap gap-1.5">
        <Chip tone={chip.tone}>{chip.text}</Chip>
        <ScopeChip suggestion={suggestion} />
      </div>
      <h2
        id={`${id}-title`}
        className="m-0 mt-2.5 max-w-[34em] text-[19px] font-bold leading-[1.3]"
      >
        {finding ? (
          <Link to={findingPath(id)} className="hover:underline">
            {title}
          </Link>
        ) : (
          <Sentence>{title}</Sentence>
        )}
      </h2>
      {finding ? <FindingBody finding={finding} /> : claim ? <ClaimBody claim={claim} /> : null}
    </article>
  );
}

function Body({ change, children }: { change?: ReactNode; children: ReactNode }) {
  return (
    <div className="mt-3.5 grid gap-x-10 gap-y-5 lg:grid-cols-2">
      <div className="min-w-0 space-y-3.5">{children}</div>
      {change ? <div className="min-w-0">{change}</div> : null}
    </div>
  );
}

function Part({ children, title }: { children: ReactNode; title: string }) {
  return (
    <div>
      <h3 className="m-0 text-[13px] font-bold text-fg-3">{title}</h3>
      <div className="mt-1 max-w-[62ch] leading-[1.5] text-fg-2">{children}</div>
    </div>
  );
}

function Draft({ children, file }: { children: ReactNode; file?: string }) {
  return (
    <Part title="The change, as a draft">
      <div className="max-w-none break-words rounded-[7px] border border-line bg-soft px-3.5 py-2.5 font-mono text-[12.5px] leading-[1.55] text-fg">
        {file ? <div className="text-fg-3">{file}</div> : null}
        {children}
      </div>
    </Part>
  );
}

const WHAT_HELPS: Partial<Record<CodingFindingKind, string>> = {
  unmarked_failures:
    'One line in the instructions of the agent, so that a failed check always shows.',
  worked_instead: 'One line in the instructions of the agent that names the command that works.',
  repeated: 'A skill with these steps, so you do not ask for them each time.',
};

function FindingBody({ finding }: { finding: CodingFinding }) {
  const { agent, change, drafts, drafts_off, id, kind, last_seen_at, repeated, session_count } =
    finding;
  const [asking, setAsking] = useState(false);
  const decide = useDecideCodingFinding(id);
  return (
    <>
      <Body
        change={
          change ? (
            <Draft file={change.put_in}>+ {change.text}</Draft>
          ) : repeated ? (
            <Part title={repeated.commands ? 'What comes back' : 'What you wrote'}>
              <div className="break-words rounded-[7px] border border-line bg-soft px-3.5 py-2.5 font-mono text-[12.5px] leading-[1.55] text-fg">
                {(repeated.commands ?? [repeated.request]).map((line) => (
                  <div key={line}>{line}</div>
                ))}
              </div>
            </Part>
          ) : null
        }
      >
        <Part title="What Continua saw">
          <SawText finding={finding} /> In {plural(session_count, 'session')} of{' '}
          {AGENT_NAMES[agent]}, most recently {whenInSentence(last_seen_at)}.{' '}
          <Link to={findingPath(id)} className={TEXT_LINK}>
            Show the proof
          </Link>
        </Part>
        <Part title="What would help">{WHAT_HELPS[kind]}</Part>
      </Body>
      {asking ? (
        <div className="mt-5 max-w-[480px]">
          <ReasonForm
            busy={decide.isPending}
            label="Why is this not useful?"
            onCancel={() => setAsking(false)}
            onSave={(reason) => decide.mutate({ state: 'rejected', reason })}
          />
          {decide.isError ? (
            <p role="alert" className="m-0 mt-2 text-[13px] text-err">
              {decide.error.message}
            </p>
          ) : null}
        </div>
      ) : (
        <div className="mt-5 flex flex-wrap items-center gap-2">
          {(drafts_off ? [] : drafts).map((draft, index) => (
            <Link
              key={draft}
              to={draftPath(id, draft)}
              className={index === 0 ? MAIN_ACTION : SECOND_ACTION}
            >
              {draft === 'skill' ? 'Create a skill' : 'Create an eval'}
            </Link>
          ))}
          <PlannedAction>Make the change for me</PlannedAction>
          <button
            type="button"
            className={`ml-auto ${QUIET_ACTION}`}
            onClick={() => setAsking(true)}
          >
            Dismiss
          </button>
        </div>
      )}
    </>
  );
}

function SawText({
  finding: { repeated, unmarked_failures, worked_instead },
}: {
  finding: CodingFinding;
}) {
  if (unmarked_failures) {
    return 'The output of these runs shows a failure, but the agent got no error with it, so it can miss it and go on.';
  }
  if (worked_instead) {
    return (
      <>
        Soon after it failed, <Code>{worked_instead.worked_command}</Code> worked. The next session
        does not know this and starts with the same error.
      </>
    );
  }
  return repeated
    ? `${plural(repeated.times, 'time')} ${repeated.commands ? 'in the same order' : 'in nearly the same words'}.`
    : null;
}

function ClaimBody({
  claim: { agent, change = '', last_seen_at, of_sessions, proof, sessions, where },
}: {
  claim: CodingClaim;
}) {
  return (
    <Body
      change={
        where ? (
          <Draft file={where}>+ {change}</Draft>
        ) : (
          <Part title="What would help">
            <Sentence>{change}</Sentence>
          </Part>
        )
      }
    >
      <Part title="What Continua saw">
        Seen in{' '}
        {sessions === of_sessions
          ? plural(sessions, 'session')
          : `${sessions} of ${plural(of_sessions, 'session')}`}{' '}
        of {AGENT_NAMES[agent]}, most recently {whenInSentence(last_seen_at)}.{' '}
        {proof[0] ? (
          <Link to={proofPath(proof[0])} className={TEXT_LINK}>
            Show the proof
          </Link>
        ) : null}
      </Part>
    </Body>
  );
}

interface Group {
  title: string;
  has: (finding: CodingFinding) => boolean;
}

const DECIDED: readonly Group[] = [
  {
    title: 'You made the change',
    has: ({ decision }) => decision.state === 'applied',
  },
  {
    title: 'Did not come back',
    has: ({ decision, kind }) => decision.state === 'open' && kind === 'not_seen_again',
  },
  {
    title: 'You said that this is wrong',
    has: ({ decision, kind, review }) =>
      decision.state === 'open' && kind !== 'not_seen_again' && review?.verdict === 'wrong',
  },
  {
    title: 'Not useful for you',
    has: ({ decision }) => decision.state === 'rejected',
  },
];

/** What needs nothing more from the person. What they changed says if it helped. */
function Decided({ findings }: { findings: readonly CodingFinding[] }) {
  return DECIDED.map(({ has, title }) => {
    const group = findings.filter(has);
    return group.length > 0 ? (
      <section key={title} aria-label={title} className="mt-9">
        <SectionTitle>{title}</SectionTitle>
        <ul className="m-0 mt-2.5 list-none border-t border-line-strong p-0">
          {group.map((finding) => {
            const { comparison, decision, id, last_seen_at, repository, review } = finding;
            const since = comparison ? comparisonText(comparison) : sinceChangeText(finding);
            const reason = decision.reason ?? review?.reason;
            return (
              <li key={id} className="border-b border-line">
                <Link to={findingPath(id)} className="block py-3 hover:bg-soft">
                  <span className="block font-semibold">{findingTitle(finding)}</span>
                  {since ? <span className="block">{since}</span> : null}
                  {reason ? <span className="block">Your reason: {reason}</span> : null}
                  <span className="block text-[13px] text-fg-3">
                    {repository.name}, last seen <DateTime relative value={last_seen_at} />
                  </span>
                </Link>
              </li>
            );
          })}
        </ul>
      </section>
    ) : null;
  });
}
