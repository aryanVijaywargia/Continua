import { useEffect, useId, useRef, useState } from 'react';
import { ChevronDown } from 'lucide-react';
import { useLocation, useNavigate } from 'react-router-dom';
import type { CodingDecisionRequest } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { zoomOf } from '../../../utils/zoomOf';
import { ROOMY } from '../findings/look';
import { Card, Dot, HERO, LoadError, PAGE, PageTitle, QUIET_ACTION, STACK, Waiting } from '../kit';
import { useDecideCoding } from '../queries';
import { Answer } from '../simple';
import { plainSentence, plural } from '../words';
import { Decided, Noted } from './Decided';
import { placesOf, problemsOf, type Problem } from './kinds';
import { Updating } from './parts';
import { SavedContext } from './saved';
import { SuggestionDetail } from './SuggestionDetail';
import { placeOf, useSuggestions, type Suggestion } from './useSuggestions';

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
  const problems = problemsOf(open);
  const [saved, setSaved] = useState<CodingDecisionRequest>();
  const isPending = findingsQuery.isPending || claimsQuery.isPending;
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
        {failed?.error ? (
          <LoadError
            title="Could not load the suggestions."
            error={failed.error}
            onRetry={() => void failed.refetch()}
          />
        ) : isPending ? (
          <>
            <div className={LIST_AND_ONE}>
              <Waiting className="h-[430px]" />
              <Waiting className="h-[360px]" />
            </div>
          </>
        ) : open.length === 0 ? (
          <Answer more="A suggestion shows up here when a problem comes back in several sessions of a project.">
            Nothing to change right now
          </Answer>
        ) : (
          <>
            <Answer
              more={
                <>Each of these happened in several sessions. Start with the first one. {note}</>
              }
            >
              {plural(problems.length, 'thing')} to improve
            </Answer>
            <ToDecide problems={problems} />
          </>
        )}
        {before}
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

/** So many problems are in view before the person asks for more. */
const FIRST = 5;

/** Goes back up to the start of what is open, when that is out of view or behind the bar. */
function showStart(article: HTMLElement | null) {
  if (!article) return;
  const bar = parseFloat(getComputedStyle(article).scrollMarginTop) || 0;
  if (article.getBoundingClientRect().top < bar * zoomOf(article)) article.scrollIntoView();
}

/** Closes the open one, where it opens below its title. */
const NONE = '';

/** The problems, and the open one: beside them, or below its title when there is no room. */
function ToDecide({ problems }: { problems: readonly Problem[] }) {
  const isWide = useMediaQuery(WIDE);
  const [all, setAll] = useState(false);
  const { hash, search, state } = useLocation();
  const navigate = useNavigate();
  const suggestions = problems.flatMap((problem) => problem.suggestions);
  const linked = suggestions.find(({ id }) => `#${id}` === hash)?.id;
  // In the history, so that the way back from a proof finds it as it was.
  const picked = (state as { picked?: string } | null)?.picked ?? linked;
  // After a decision about one project, the next one with the same problem comes.
  const [lastKind, setLastKind] = useState<Problem['kind']>();
  const next = problems.find(({ kind }) => kind === lastKind)?.suggestions[0];
  const shown =
    picked === NONE || (picked === undefined && !isWide)
      ? undefined
      : (suggestions.find(({ id }) => id === picked) ??
        next ??
        (isWide ? suggestions[0] : undefined));
  const isOpen = (problem: Problem) => shown !== undefined && problem.suggestions.includes(shown);
  const openAt = problems.findIndex(isOpen);
  const hasClicked = useRef(false);
  const article = useRef<HTMLElement>(null);
  const row = useRef<HTMLButtonElement>(null);
  const pick = (id: string) => {
    hasClicked.current = true;
    navigate({ hash, search }, { replace: true, state: { picked: id } });
  };
  useEffect(() => {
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

  const problem = problems[openAt];
  if (problem && problem.kind !== lastKind) setLastKind(problem.kind);
  const detail =
    shown && problem ? (
      <article
        key={problem.kind}
        ref={article}
        id={shown.id}
        tabIndex={-1}
        aria-label={problem.title}
        className={isWide ? `min-w-0 rounded-[10px] ${BELOW_BAR}` : 'pb-5 pl-[17px]'}
      >
        {isWide ? (
          <Card className={ROOMY}>
            <h2 className={HERO}>{problem.title}</h2>
            <p className="m-0 mt-1 text-[15px] leading-[1.5] text-fg-2">{problem.why}</p>
            <OneOf problem={problem} shown={shown} onPick={pick} />
          </Card>
        ) : (
          <OneOf problem={problem} shown={shown} onPick={pick} />
        )}
      </article>
    ) : null;
  const listed = all || openAt >= FIRST ? problems : problems.slice(0, FIRST);

  return (
    <div className={LIST_AND_ONE}>
      <section
        aria-label="Problems"
        className="min-w-0 rounded-[10px] border border-line bg-panel px-2 py-1"
      >
        <ul className="m-0 list-none divide-y divide-line p-0">
          {listed.map((one) => {
            const isShown = isOpen(one);
            const [first] = one.suggestions;
            return (
              <li key={one.kind} className={BELOW_BAR}>
                <button
                  ref={isShown ? row : undefined}
                  type="button"
                  aria-controls={isShown ? shown?.id : undefined}
                  aria-current={isWide ? isShown : undefined}
                  aria-expanded={isWide ? undefined : isShown}
                  onClick={() => pick(isShown && !isWide ? NONE : first.id)}
                  className={`my-1 flex w-full gap-2.5 rounded-[6px] px-2 py-2.5 text-left leading-[1.45] ${BELOW_BAR} ${
                    isShown && isWide ? 'bg-sel' : 'hover:bg-hover'
                  }`}
                >
                  <span className="flex h-[1.45em] items-center">
                    <Dot color={one.mark === 'repair' ? undefined : 'var(--warn)'} />
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="block font-medium">{one.title}</span>
                    <span className="block text-xs text-fg-3">{placesOf(one)}</span>
                  </span>
                  {isWide ? null : (
                    <ChevronDown
                      aria-hidden
                      size={16}
                      className={`mt-0.5 shrink-0 text-fg-3 ${isShown ? 'rotate-180' : ''}`}
                    />
                  )}
                </button>
                {isShown && !isWide ? (
                  <>
                    <p className="m-0 pl-[25px] text-fg-2">{one.why}</p>
                    {detail}
                  </>
                ) : null}
              </li>
            );
          })}
        </ul>
        {listed.length < problems.length ? (
          <button type="button" className={`my-1 ${QUIET_ACTION}`} onClick={() => setAll(true)}>
            Show {problems.length - listed.length} more
          </button>
        ) : null}
      </section>
      {isWide ? detail : null}
    </div>
  );
}

/** What to do about a problem. With several places, the person picks one of them. */
function OneOf({
  onPick,
  problem: { suggestions },
  shown,
}: {
  onPick: (id: string) => void;
  problem: Problem;
  shown: Suggestion;
}) {
  const id = useId();
  const arePlaces = new Set(suggestions.map(({ claim }) => placeOf(claim))).size > 1;
  return (
    <>
      {suggestions.length > 1 ? (
        <div className="mt-4">
          <label htmlFor={id} className="block text-xs font-medium text-fg-3">
            {arePlaces
              ? 'Each project needs its own change. This is for'
              : `There are ${suggestions.length} of them. This is about`}
          </label>
          <select
            id={id}
            value={shown.id}
            onChange={(event) => onPick(event.target.value)}
            className="mt-1 h-8 w-full max-w-[440px] rounded-[8px] border border-line-strong bg-raised px-2 text-fg max-md:h-10"
          >
            {suggestions.map((one) => (
              <option key={one.id} value={one.id}>
                {!arePlaces
                  ? plainSentence(one.title)
                  : suggestions.filter(({ claim }) => placeOf(claim) === placeOf(one.claim))
                        .length > 1
                    ? `${placeOf(one.claim)}: ${plainSentence(one.title)}`
                    : placeOf(one.claim)}
              </option>
            ))}
          </select>
        </div>
      ) : null}
      <SuggestionDetail key={shown.id} suggestion={shown} />
    </>
  );
}

const SAVED = {
  applied: 'Saved. You find it below, in “What you decided before”.',
  rejected: 'Saved. You find it below, in “What you decided before”.',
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
