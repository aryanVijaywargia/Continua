import { useEffect, useRef, useState, type ReactNode } from 'react';
import { ChevronDown } from 'lucide-react';
import { useLocation, useNavigate } from 'react-router-dom';
import type { CodingDecisionRequest, CodingFinding } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { zoomOf } from '../../../utils/zoomOf';
import {
  Bar,
  Card,
  CardHead,
  Dot,
  HERO,
  LoadError,
  PAGE,
  PageTitle,
  PICKED_CARD,
  Sentence,
  STACK,
  Waiting,
} from '../kit';
import { ROOMY } from '../findings/look';
import { useDecideCoding } from '../queries';
import { Stats } from '../sessions/SessionPeek';
import { ageText, plainSentence, plural } from '../words';
import { NumberCard, NumberCards, PartsBar } from '../charts/NumberCard';
import { Decided, Noted } from './Decided';
import { TypeAndPlace, TypeIcon, Updating } from './parts';
import { SavedContext } from './saved';
import { SuggestionDetail } from './SuggestionDetail';
import { typeOf, TYPES, type SuggestionType } from './types';
import { useDecidedClaims, useSuggestions, type Suggestion } from './useSuggestions';

/** From this width on, the open suggestion stands beside the list. */
const WIDE = '(min-width: 1417px)';
const LIST_AND_ONE =
  'grid items-start gap-3 min-[1417px]:grid-cols-[minmax(280px,1fr)_minmax(0,1.6fr)]';
/** For what is scrolled to, below the bar. */
const BELOW_BAR = 'scroll-mt-[calc(var(--top)+12px)]';

/** What the person can change or make, each with what Continua saw, and what they decided before. */
export function SuggestionsPage() {
  useDocumentTitle('Suggestions');
  const { claimsQuery, findings, findingsQuery, noted, open, outdated } = useSuggestions();
  const failed = [findingsQuery, claimsQuery].find(({ data, isError }) => isError && !data);
  const note = outdated ? <Updating /> : null;
  const [saved, setSaved] = useState<CodingDecisionRequest>();
  const isPending = findingsQuery.isPending || claimsQuery.isPending;
  const isListed = !failed && !isPending && open.length > 0;
  const before = (
    <>
      <Decided findings={findings} />
      <Noted claims={noted} />
    </>
  );

  return (
    <SavedContext.Provider value={setSaved}>
      <div className={`${PAGE} ${STACK}`}>
        <PageTitle>Suggestions</PageTitle>
        {findingsQuery.data && claimsQuery.data ? (
          <Numbers findings={findings} open={open} />
        ) : null}
        {failed?.error ? (
          <LoadError
            title="Could not load the suggestions."
            error={failed.error}
            onRetry={() => void failed.refetch()}
          />
        ) : isPending ? (
          <>
            <Waiting className="h-[104px]" />
            <div className={LIST_AND_ONE}>
              <Waiting className="h-[430px]" />
              <Waiting className="h-[360px]" />
            </div>
          </>
        ) : open.length === 0 ? (
          <Card labelledBy="to-decide">
            <CardHead id="to-decide" title="To decide" note={note} />
            <p className="m-0 text-fg-2">
              Nothing to change right now. A suggestion shows up here when something comes back in
              several sessions of a project.
            </p>
          </Card>
        ) : (
          <ToDecide note={note} suggestions={open}>
            {before}
          </ToDecide>
        )}
        {isListed ? null : before}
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

const count = (value: number) => value.toLocaleString('en-US');

/** What is open, and what came of the changes that the person made. */
function Numbers({
  findings,
  open,
}: {
  findings: readonly CodingFinding[];
  open: readonly Suggestion[];
}) {
  const types = TYPE_ORDER.map((type) => ({
    type,
    count: open.filter((one) => typeOf(one) === type).length,
  })).filter((one) => one.count > 0);
  const others = useDecidedClaims();
  const decided = (state: 'applied' | 'rejected') =>
    findings.filter(({ decision }) => decision.state === state).length +
    others.filter(({ claim }) => claim.decision?.state === state).length;
  const changed = decided('applied');
  const made = findings.filter(({ decision }) => decision.state === 'applied');
  const results = made.flatMap(({ comparison }) => comparison?.result ?? []);
  const again = results.filter((result) => result === 'seen_again').length;
  const stayedAway = results.filter((result) => result === 'not_seen').length;
  const gone =
    stayedAway +
    findings.filter(({ decision, kind }) => decision.state === 'open' && kind === 'not_seen_again')
      .length;
  const rejected = decided('rejected');
  const projects = new Set(open.flatMap(({ claim }) => claim.repository?.id ?? [])).size;
  return (
    <NumberCards label="Your suggestions in numbers">
      <NumberCard
        name="To decide"
        value={count(open.length)}
        note={types.map((one) => countOf(one.type, one.count)).join(', ')}
      >
        <PartsBar
          colors={types.map(({ type }) => TYPES[type].color)}
          parts={types.map((one) => one.count)}
        />
      </NumberCard>
      <NumberCard
        name="Projects with something to do"
        value={count(projects)}
        note="over all the time that Continua knows"
      />
      <NumberCard
        name="Changes you made"
        value={count(changed)}
        note={
          changed > 0
            ? [
                [again, 'came back'],
                [stayedAway, 'did not'],
                [changed - again - stayedAway, 'cannot be told yet'],
              ]
                .filter(([number]) => number)
                .map((part) => part.join(' '))
                .join(', ')
            : 'none yet'
        }
        noteTone={again > 0 ? 'text-err' : 'text-fg-3'}
      >
        <PartsBar
          colors={['var(--ok)', 'var(--alarm)', 'var(--bar)']}
          parts={[stayedAway, again, changed - again - stayedAway]}
        />
      </NumberCard>
      <NumberCard
        name="Did not come back"
        value={count(gone)}
        note={rejected > 0 ? `${rejected} more were not useful for you` : 'gone since it was seen'}
      />
    </NumberCards>
  );
}

/** "5 problems", "1 cost", but "2 worth a look". */
function countOf(type: SuggestionType, number: number): string {
  const name = TYPES[type].name.toLowerCase();
  return type === 'problem' || type === 'cost' ? plural(number, name) : `${count(number)} ${name}`;
}

const TYPE_ORDER: readonly SuggestionType[] = ['problem', 'cost', 'repeated', 'clean_up', 'other'];

/** Scrolls only the list, which can be longer than its card. */
function showInList(row: HTMLElement | null) {
  const card = row?.closest('section');
  if (!row || !card) return;
  const { bottom, top } = card.getBoundingClientRect();
  const place = row.getBoundingClientRect();
  if (place.top < top || place.bottom > bottom) {
    card.scrollTop += (place.top - top - (bottom - top - place.height) / 2) / zoomOf(card);
  }
}

/** Goes back up to the start of what is open, when that is out of view or behind the bar. */
function showStart(article: HTMLElement | null) {
  if (!article) return;
  const bar = parseFloat(getComputedStyle(article).scrollMarginTop) || 0;
  if (article.getBoundingClientRect().top < bar * zoomOf(article)) article.scrollIntoView();
}

/** Closes the open one, where it opens below its title. */
const NONE = '';

/** The list, and the open one: beside it, or below its title when there is no room. */
function ToDecide({
  children,
  note,
  suggestions,
}: {
  /** Stands below the open one, or below the list when there is no room beside it. */
  children: ReactNode;
  note: ReactNode;
  suggestions: readonly Suggestion[];
}) {
  const isWide = useMediaQuery(WIDE);
  const [chosen, setType] = useState<SuggestionType>();
  const types = TYPE_ORDER.filter((one) => suggestions.some((each) => typeOf(each) === one));
  // After the last one of a kind is decided, all the others show.
  const type = chosen && types.includes(chosen) ? chosen : undefined;
  const listed = type ? suggestions.filter((each) => typeOf(each) === type) : suggestions;
  const { hash, search, state } = useLocation();
  const navigate = useNavigate();
  const linked = suggestions.find(({ id }) => `#${id}` === hash)?.id;
  // In the history, so that the way back from a proof finds it as it was.
  const picked = (state as { picked?: string } | null)?.picked ?? linked;
  const shown =
    picked === NONE && !isWide ? undefined : (listed.find(({ id }) => id === picked) ?? listed[0]);
  const hasClicked = useRef(false);
  const article = useRef<HTMLElement>(null);
  const row = useRef<HTMLButtonElement>(null);
  const pick = (id: string) => {
    hasClicked.current = true;
    navigate({ hash, search }, { replace: true, state: { picked: id } });
  };
  const showOnly = (one?: SuggestionType) => {
    hasClicked.current = true;
    setType(one);
  };
  useEffect(() => {
    if (isWide) showInList(row.current);
    if (!hasClicked.current) return;
    hasClicked.current = false;
    if (isWide) showStart(article.current);
    // The one that closes above it can take the clicked title out of view.
    else row.current?.scrollIntoView({ block: 'nearest' });
  }, [isWide, shown?.id]);
  // The browser looks for the place of a link before the suggestions are here.
  useEffect(() => {
    const place = linked ? document.getElementById(linked) : null;
    // With its title, which stands above it in the list.
    (place?.closest('li') ?? place)?.scrollIntoView();
    place?.focus({ preventScroll: true });
  }, [linked]);

  const detail = shown ? (
    <article
      key={shown.id}
      ref={article}
      id={shown.id}
      tabIndex={-1}
      aria-label={plainSentence(shown.title)}
      className={isWide ? `min-w-0 rounded-[10px] ${BELOW_BAR}` : 'px-2 pb-5'}
    >
      {isWide ? (
        <Card className={ROOMY}>
          <div className="flex items-start gap-3">
            <TypeIcon type={typeOf(shown)} />
            <div className="min-w-0">
              <h2 className={`[&_code]:text-base ${HERO}`}>
                <Sentence>{shown.title}</Sentence>
              </h2>
              <TypeAndPlace suggestion={shown} />
            </div>
          </div>
          <Seen suggestion={shown} />
          <SuggestionDetail suggestion={shown} />
        </Card>
      ) : (
        <SuggestionDetail suggestion={shown} />
      )}
    </article>
  ) : null;

  return (
    <div className={LIST_AND_ONE}>
      <Card labelledBy="to-decide" className={PICKED_CARD}>
        <CardHead id="to-decide" title="To decide" note={note}>
          <span className="text-xs text-fg-3 max-md:hidden">sessions with it</span>
        </CardHead>
        {types.length > 1 ? (
          <div role="group" aria-label="What to show" className="mb-1.5 flex flex-wrap gap-1.5">
            <Pick isOn={!type} onClick={() => showOnly(undefined)}>
              All <span className="text-fg-3">{suggestions.length}</span>
            </Pick>
            {types.map((one) => (
              <Pick key={one} isOn={type === one} onClick={() => showOnly(one)}>
                <Dot color={TYPES[one].color} />
                {TYPES[one].name}{' '}
                <span className="text-fg-3">
                  {suggestions.filter((suggestion) => typeOf(suggestion) === one).length}
                </span>
              </Pick>
            ))}
          </div>
        ) : null}
        <ul className="-mx-2 my-0 list-none p-0">
          {listed.map((suggestion) => {
            const { id, title } = suggestion;
            const isShown = id === shown?.id;
            return (
              <li key={id} className={`border-t border-line first:border-t-0 ${BELOW_BAR}`}>
                <button
                  ref={isShown ? row : undefined}
                  type="button"
                  aria-controls={isShown ? id : undefined}
                  aria-current={isWide ? isShown : undefined}
                  aria-expanded={isWide ? undefined : isShown}
                  onClick={() => pick(isShown && !isWide ? NONE : id)}
                  className={`flex w-full items-center gap-3 rounded-[6px] px-2 py-2.5 text-left ${BELOW_BAR} ${
                    isShown ? 'bg-sel' : 'hover:bg-hover'
                  }`}
                >
                  <TypeIcon type={typeOf(suggestion)} />
                  <span className="min-w-0 flex-1">
                    <span className="block font-medium [overflow-wrap:anywhere]">
                      <Sentence>{title}</Sentence>
                    </span>
                    <TypeAndPlace suggestion={suggestion} />
                  </span>
                  <Share claim={suggestion.claim} />
                  {isWide ? null : (
                    <ChevronDown
                      aria-hidden
                      size={16}
                      className={`shrink-0 text-fg-3 ${isShown ? 'rotate-180' : ''}`}
                    />
                  )}
                </button>
                {isShown && !isWide ? detail : null}
              </li>
            );
          })}
        </ul>
      </Card>
      <div className={STACK}>
        {isWide ? detail : null}
        {children}
      </div>
    </div>
  );
}

function Pick({
  children,
  isOn,
  onClick,
}: {
  children: ReactNode;
  isOn: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      aria-pressed={isOn}
      onClick={onClick}
      className={`inline-flex min-h-[26px] items-center gap-1.5 rounded-full border px-2.5 text-xs font-medium max-md:min-h-[38px] ${
        isOn ? 'border-fg-3 bg-sel text-fg' : 'border-line text-fg-2 hover:bg-hover hover:text-fg'
      }`}
    >
      {children}
    </button>
  );
}

/** In how many of the sessions that could have it. */
function Share({ claim: { of_sessions, sessions } }: { claim: Suggestion['claim'] }) {
  return (
    <span className="w-[76px] shrink-0 text-right text-xs max-md:hidden">
      <span className="font-medium">{sessions}</span>{' '}
      <span className="text-fg-3">of {of_sessions}</span>
      <span className="mt-1 block">
        <Bar share={sessions / Math.max(1, of_sessions)} />
      </span>
    </span>
  );
}

/** How often it was seen, and when last. */
function Seen({ suggestion: { claim, reasons } }: { suggestion: Suggestion }) {
  const now = new Date();
  return (
    <Stats
      items={[
        ['Seen', plural(claim.times, 'time')],
        ['In sessions', `${claim.sessions} of ${claim.of_sessions}`],
        ['First', ageText(claim.first_seen_at, now)],
        ['Last', ageText(claim.last_seen_at, now)],
        ...(reasons.length > 1 ? [['One change for', `${reasons.length} things`] as const] : []),
      ]}
    />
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
      className="sticky bottom-4 z-20 flex w-fit max-w-full flex-wrap items-center gap-x-4 gap-y-1 rounded-[8px] border border-line-strong bg-tip px-3.5 py-2 font-medium text-tip-on shadow-lg focus-visible:!outline-none"
    >
      <span>{decide.isError ? decide.error.message : SAVED[decision.state]}</span>
      {decision.state === 'open' ? null : (
        <button
          type="button"
          className="underline underline-offset-[3px] max-md:min-h-[40px]"
          onClick={() => decide.mutate({ ids: decision.ids, state: 'open' }, { onSuccess: onDone })}
        >
          Undo
        </button>
      )}
      <button
        type="button"
        className="underline underline-offset-[3px] max-md:min-h-[40px]"
        onClick={onDone}
      >
        Close
      </button>
    </div>
  );
}
