import { useEffect, useRef, useState, type ReactNode } from 'react';
import { ChevronDown } from 'lucide-react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import type {
  CodingClaim,
  CodingDecisionRequest,
  CodingFinding,
  CodingFindingKind,
} from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  Chip,
  Code,
  LoadError,
  MAIN_ACTION,
  PAGE,
  PageTitle,
  PlannedAction,
  SECOND_ACTION,
  SectionTitle,
  Sentence,
  TEXT_LINK,
  WaitingRows,
  type ChipTone,
} from '../kit';
import { useDecideCoding } from '../queries';
import {
  AGENT_NAMES,
  comparisonText,
  draftPath,
  findingPath,
  findingTitle,
  plainSentence,
  PATHS,
  plural,
  proofPath,
  sinceChangeText,
  whenInSentence,
} from '../words';
import { Decide } from './Decide';
import { GroupBody } from './GroupBody';
import { Body, Draft, Part } from './parts';
import { ScopeChip } from './ScopeChip';
import { SavedContext, useOnSaved } from './saved';
import { useDecidedClaims, useSuggestions, type Suggestion } from './useSuggestions';

const KIND_CHIPS: Partial<Record<CodingClaim['kind'], { text: string; tone: ChipTone }>> = {
  unmarked_failures: { text: 'A problem that comes back', tone: 'bad' },
  worked_instead: { text: 'A problem that comes back', tone: 'bad' },
  said_passed: { text: 'A problem that comes back', tone: 'bad' },
  long_sessions: { text: 'A large part of the cost', tone: 'accent' },
  repeated: { text: 'Something you repeat', tone: 'accent' },
};

/** What the person can change or make, each with what Continua saw, and what they decided before. */
export function SuggestionsPage() {
  useDocumentTitle('Suggestions');
  const { claimsQuery, findings, findingsQuery, noted, open } = useSuggestions();
  const failed = [findingsQuery, claimsQuery].find(({ data, isError }) => isError && !data);
  const { hash, search, state } = useLocation();
  const navigate = useNavigate();
  const [saved, setSaved] = useState<CodingDecisionRequest>();
  /** What the person opened or closed. At first, only the first and the linked one are open. */
  const toggled = (state as { toggled?: Record<string, boolean> } | null)?.toggled ?? {};
  // In the history, so that the way back from a proof finds it as it was.
  const toggle = (id: string, isOpen: boolean) =>
    navigate({ hash, search }, { replace: true, state: { toggled: { ...toggled, [id]: isOpen } } });
  const linked = open.find(({ id }) => `#${id}` === hash)?.id;
  // The browser looks for the place of a link before the suggestions are here.
  useEffect(() => {
    if (!linked) return;
    const place = document.getElementById(linked);
    place?.scrollIntoView();
    place?.focus({ preventScroll: true });
  }, [linked]);

  return (
    <SavedContext.Provider value={setSaved}>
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
            Today you make the change yourself, from a draft, or ask your{' '}
            <Link to={PATHS.connect} className={TEXT_LINK}>
              connected agent
            </Link>{' '}
            to make it. Skills, servers and rules that you do not need go off under{' '}
            <Link to={PATHS.cleanUp} className={TEXT_LINK}>
              Clean up
            </Link>
            .
          </span>
        </div>
        {failed?.error ? (
          <LoadError
            title="Could not load the suggestions."
            error={failed.error}
            onRetry={() => void failed.refetch()}
          />
        ) : findingsQuery.isPending || claimsQuery.isPending ? (
          <WaitingRows rows={4} />
        ) : open.length === 0 ? (
          <p className="mt-7 max-w-[72ch] leading-[1.5] text-fg-2">
            Nothing to change right now. A suggestion shows up here when something comes back in
            several sessions of a project.
          </p>
        ) : (
          <div className="mt-5 border-t border-line">
            {open.map((suggestion, index) => {
              const { id } = suggestion;
              const isOpen = toggled[id] ?? (index === 0 || id === linked);
              return (
                <SuggestionItem
                  key={id}
                  isOpen={isOpen}
                  onToggle={() => toggle(id, !isOpen)}
                  suggestion={suggestion}
                />
              );
            })}
          </div>
        )}
        <Noted claims={noted} />
        <Decided findings={findings} />
        {saved ? (
          <Saved
            key={saved.ids.join() + saved.state}
            decision={saved}
            onDone={() => setSaved(undefined)}
          />
        ) : null}
      </div>
    </SavedContext.Provider>
  );
}

function SuggestionItem({
  isOpen,
  onToggle,
  suggestion,
}: {
  isOpen: boolean;
  onToggle: () => void;
  suggestion: Suggestion;
}) {
  const { claim, id, reasons, title } = suggestion;
  const [{ finding }] = reasons;
  const chip = KIND_CHIPS[claim.kind] ?? {
    text: 'Worth a look',
    tone: 'look' as const,
  };
  return (
    <article
      id={id}
      tabIndex={-1}
      aria-labelledby={`${id}-title`}
      className="scroll-mt-[calc(var(--top)+16px)] border-b border-line"
    >
      <h2 className="m-0">
        <button
          type="button"
          aria-expanded={isOpen}
          aria-controls={`${id}-body`}
          onClick={onToggle}
          className="flex w-full items-start gap-3 py-4 text-left hover:bg-soft"
        >
          <span className="min-w-0 flex-1">
            <span className="flex flex-wrap gap-1.5">
              <Chip tone={chip.tone}>{chip.text}</Chip>
              <ScopeChip suggestion={suggestion} />
            </span>
            <span
              id={`${id}-title`}
              className="mt-2 block max-w-[38em] text-[17px] font-bold leading-[1.35]"
            >
              <Sentence>{title}</Sentence>
            </span>
          </span>
          <ChevronDown
            aria-hidden
            size={18}
            className={`mt-1 shrink-0 text-fg-3 ${isOpen ? 'rotate-180' : ''}`}
          />
        </button>
      </h2>
      <div id={`${id}-body`} hidden={!isOpen} className="pb-7">
        {!isOpen ? null : reasons.length > 1 ? (
          <GroupBody suggestion={suggestion} />
        ) : finding ? (
          <FindingBody finding={finding} reasons={reasons} />
        ) : (
          <ClaimBody claim={claim} reasons={reasons} />
        )}
      </div>
    </article>
  );
}

const WHAT_HELPS: Partial<Record<CodingFindingKind, string>> = {
  unmarked_failures:
    'One line in the instructions of the agent, so that a failed check always shows.',
  worked_instead: 'One line in the instructions of the agent that names the command that works.',
  repeated: 'A skill with these steps, so you do not ask for them each time.',
};

function FindingBody({
  finding,
  reasons,
}: {
  finding: CodingFinding;
  reasons: Suggestion['reasons'];
}) {
  const { agent, change, drafts, drafts_off, id, kind, last_seen_at, repeated, session_count } =
    finding;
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
      {/* The page of the finding asks for the name of a skill that the person made. */}
      <Decide reasons={reasons} canApply={kind !== 'repeated'} change={change?.text}>
        {(drafts_off ? [] : drafts).map((draft, index) => (
          <Link
            key={draft}
            to={draftPath(id, draft)}
            className={index === 0 && !change ? MAIN_ACTION : SECOND_ACTION}
          >
            {draft === 'skill' ? 'Create a skill' : 'Create an eval'}
          </Link>
        ))}
        <PlannedAction>Make the change for me</PlannedAction>
      </Decide>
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
  reasons,
}: {
  claim: CodingClaim;
  reasons: Suggestion['reasons'];
}) {
  return (
    <>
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
      <Decide reasons={reasons} change={where ? change : undefined} />
    </>
  );
}

/** What came back and has no change that Continua can name. The person may know one. */
function Noted({ claims }: { claims: readonly CodingClaim[] }) {
  return claims.length > 0 ? (
    <section aria-labelledby="noted" className="mt-9">
      <SectionTitle id="noted">Good to know</SectionTitle>
      <p className="m-0 mt-1 max-w-[72ch] text-[13px] leading-[1.5] text-fg-2">
        This came back too, but Continua has no change to suggest for it.
      </p>
      <ul className="m-0 mt-2.5 list-none border-t border-line-strong p-0">
        {claims.map(({ id, proof, repository, says }) => (
          <li key={id} className="border-b border-line py-3 leading-[1.5]">
            <Sentence>{says}</Sentence>{' '}
            {proof[0] ? (
              <Link
                to={proofPath(proof[0])}
                aria-label={`Show the proof: ${plainSentence(says)}`}
                className={TEXT_LINK}
              >
                Show the proof
              </Link>
            ) : null}
            <span className="block text-[13px] text-fg-3">
              {repository?.name ?? 'Your whole setup'}
            </span>
          </li>
        ))}
      </ul>
    </section>
  ) : null;
}

interface Group {
  title: string;
  /** Also the claims without a finding that the person decided about in this way. */
  state?: CodingFinding['decision']['state'];
  has: (finding: CodingFinding) => boolean;
}

const DECIDED: readonly Group[] = [
  {
    title: 'You made the change',
    state: 'applied',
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
    state: 'rejected',
    has: ({ decision }) => decision.state === 'rejected',
  },
];

/** What needs nothing more from the person. What they changed says if it helped. */
function Decided({ findings }: { findings: readonly CodingFinding[] }) {
  const claims = useDecidedClaims();
  return DECIDED.map(({ has, state, title }) => {
    const group = findings.filter(has);
    const others = claims.filter(({ claim }) => state && claim.decision?.state === state);
    return group.length + others.length > 0 ? (
      <section key={title} aria-label={title} className="mt-9">
        <SectionTitle>{title}</SectionTitle>
        <ul className="m-0 mt-2.5 list-none border-t border-line-strong p-0">
          {together(group).map((findings) => (
            <DecidedFindings key={findings[0].id} findings={findings} />
          ))}
          {others.map((suggestion) => (
            <DecidedClaim key={suggestion.id} suggestion={suggestion} />
          ))}
        </ul>
      </section>
    ) : null;
  });
}

/** One decision about several findings has one time, and is one entry. */
function together(findings: readonly CodingFinding[]): Array<[CodingFinding, ...CodingFinding[]]> {
  const groups = new Map<string, [CodingFinding, ...CodingFinding[]]>();
  for (const finding of findings) {
    const key = finding.decision.decided_at ?? finding.id;
    const group = groups.get(key);
    if (group) group.push(finding);
    else groups.set(key, [finding]);
  }
  return [...groups.values()];
}

function DecidedFindings({ findings }: { findings: readonly [CodingFinding, ...CodingFinding[]] }) {
  const [{ decision, repository, review }] = findings;
  const reason = decision.reason ?? review?.reason;
  const lastSeen = findings
    .map(({ last_seen_at }) => last_seen_at)
    .sort()
    .at(-1);
  return (
    <li className="border-b border-line py-3">
      {findings.map((finding) => {
        const { comparison, id } = finding;
        const since = comparison ? comparisonText(comparison) : sinceChangeText(finding);
        return (
          <Link key={id} to={findingPath(id)} className="block py-0.5 hover:bg-soft">
            <span className="block break-words font-semibold">{findingTitle(finding)}</span>
            {since ? <span className="block">{since}</span> : null}
          </Link>
        );
      })}
      {reason ? <span className="block">Your reason: {reason}</span> : null}
      <Footer
        ids={decision.state === 'open' ? [] : findings.map(({ id }) => id)}
        title={findingTitle(findings[0])}
      >
        {repository.name}, last seen <DateTime relative value={lastSeen} />
      </Footer>
    </li>
  );
}

function DecidedClaim({ suggestion: { claim, reasons, title } }: { suggestion: Suggestion }) {
  return (
    <li className="border-b border-line py-3">
      <span className="block font-semibold">
        <Sentence>{title}</Sentence>
      </span>
      {claim.decision?.reason ? (
        <span className="block">Your reason: {claim.decision.reason}</span>
      ) : null}
      <Footer ids={reasons.map(({ id }) => id)} title={plainSentence(title)}>
        Last seen <DateTime relative value={claim.last_seen_at} />
      </Footer>
    </li>
  );
}

/** The last line of something that is decided, with the way to take the decision about `ids` back. */
function Footer({ children, ids, title }: { children: ReactNode; ids: string[]; title: string }) {
  const decide = useDecideCoding();
  const onSaved = useOnSaved();
  const open = { ids, state: 'open' } as const;
  return (
    <>
      <span className="mt-0.5 flex flex-wrap items-center gap-x-3 text-[13px] text-fg-3">
        <span>{children}</span>
        {ids.length > 0 ? (
          <button
            type="button"
            aria-label={`Take this back: ${title}`}
            aria-disabled={decide.isPending || undefined}
            className={`${TEXT_LINK} max-md:min-h-[40px]`}
            onClick={() => {
              if (!decide.isPending) decide.mutate(open, { onSuccess: () => onSaved(open) });
            }}
          >
            Take this back
          </button>
        ) : null}
      </span>
      {decide.isError ? (
        <span role="alert" className="block text-[13px] text-err">
          {decide.error.message}
        </span>
      ) : null}
    </>
  );
}

const SAVED = {
  applied: 'Saved. It is below now, under “You made the change”.',
  rejected: 'Saved. It is below now, under “Not useful for you”.',
  open: 'Taken back. It is in the list again.',
};

/** Stays in view while the list changes, and takes the focus from the button that is gone. */
function Saved({ decision, onDone }: { decision: CodingDecisionRequest; onDone: () => void }) {
  const box = useRef<HTMLDivElement>(null);
  const decide = useDecideCoding();
  useEffect(() => box.current?.focus({ preventScroll: true }), []);
  return (
    <div
      ref={box}
      tabIndex={-1}
      role="status"
      className="sticky bottom-4 z-20 mt-6 flex w-fit max-w-full flex-wrap items-center gap-x-4 gap-y-1 rounded-[10px] bg-tip px-4 py-2.5 font-semibold text-tip-on shadow-lg focus-visible:!outline-none"
    >
      <span>{decide.isError ? decide.error.message : SAVED[decision.state]}</span>
      {decision.state === 'open' ? null : (
        <button
          type="button"
          className="underline max-md:min-h-[40px]"
          onClick={() => decide.mutate({ ids: decision.ids, state: 'open' }, { onSuccess: onDone })}
        >
          Undo
        </button>
      )}
      <button type="button" className="underline max-md:min-h-[40px]" onClick={onDone}>
        Close
      </button>
    </div>
  );
}
