import { useEffect, useRef, useState, type ReactNode } from 'react';
import { ChevronDown } from 'lucide-react';
import { useLocation, useNavigate } from 'react-router-dom';
import type { CodingDecisionRequest } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { Card, CardHead, HERO, LoadError, PAGE, PageTitle, Sentence, STACK, Waiting } from '../kit';
import { BESIDE, ROOMY } from '../findings/look';
import { useDecideCoding } from '../queries';
import { plainSentence } from '../words';
import { Decided, Noted } from './Decided';
import { TypeAndPlace, Updating } from './parts';
import { SavedContext } from './saved';
import { SuggestionDetail } from './SuggestionDetail';
import { useSuggestions, type Suggestion } from './useSuggestions';

/** From this width on, the open suggestion stands beside the list. */
const WIDE = '(min-width: 1181px)';
const LIST_AND_ONE =
  'grid items-start gap-3 min-[1181px]:grid-cols-[minmax(280px,1fr)_minmax(0,1.6fr)]';
/** For what is scrolled to, below the bar. */
const BELOW_BAR = 'scroll-mt-[calc(var(--top)+12px)]';

/** What the person can change or make, each with what Continua saw, and what they decided before. */
export function SuggestionsPage() {
  useDocumentTitle('Suggestions');
  const { claimsQuery, findings, findingsQuery, noted, open, outdated } = useSuggestions();
  const failed = [findingsQuery, claimsQuery].find(({ data, isError }) => isError && !data);
  const note = outdated ? <Updating /> : null;
  const [saved, setSaved] = useState<CodingDecisionRequest>();

  return (
    <SavedContext.Provider value={setSaved}>
      <div className={`${PAGE} ${STACK}`}>
        <PageTitle lead="What came back in your sessions, over all the time that Continua knows. Nothing changes unless you change it.">
          Suggestions
        </PageTitle>
        {failed?.error ? (
          <LoadError
            title="Could not load the suggestions."
            error={failed.error}
            onRetry={() => void failed.refetch()}
          />
        ) : findingsQuery.isPending || claimsQuery.isPending ? (
          <div className={LIST_AND_ONE}>
            <Waiting className="h-[430px]" />
            <Waiting className="h-[360px]" />
          </div>
        ) : open.length === 0 ? (
          <Card labelledBy="to-decide">
            <CardHead id="to-decide" title="To decide" note={note} />
            <p className="m-0 text-fg-2">
              Nothing to change right now. A suggestion shows up here when something comes back in
              several sessions of a project.
            </p>
          </Card>
        ) : (
          <ToDecide note={note} suggestions={open} />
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

/** Closes the open one, where it opens below its title. */
const NONE = '';

/** The list, and the open one: beside it, or below its title when there is no room. */
function ToDecide({ note, suggestions }: { note: ReactNode; suggestions: readonly Suggestion[] }) {
  const isWide = useMediaQuery(WIDE);
  const { hash, search, state } = useLocation();
  const navigate = useNavigate();
  const linked = suggestions.find(({ id }) => `#${id}` === hash)?.id;
  // In the history, so that the way back from a proof finds it as it was.
  const picked = (state as { picked?: string } | null)?.picked ?? linked;
  const shown =
    picked === NONE && !isWide
      ? undefined
      : (suggestions.find(({ id }) => id === picked) ?? suggestions[0]);
  const clicked = useRef<HTMLElement>();
  const pick = (id: string, row: HTMLElement) => {
    clicked.current = row;
    navigate({ hash, search }, { replace: true, state: { picked: id } });
  };
  // The one that closes above it can take the clicked title out of view.
  useEffect(() => {
    clicked.current?.scrollIntoView({ block: 'nearest' });
    clicked.current = undefined;
  }, [shown?.id]);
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
      id={shown.id}
      tabIndex={-1}
      aria-label={plainSentence(shown.title)}
      className={isWide ? `min-w-0 rounded-[10px] ${BESIDE} ${BELOW_BAR}` : 'px-2 pb-5'}
    >
      {isWide ? (
        <Card className={ROOMY}>
          <TypeAndPlace suggestion={shown} />
          <h2 className={`mt-1 [&_code]:text-base ${HERO}`}>
            <Sentence>{shown.title}</Sentence>
          </h2>
          <SuggestionDetail suggestion={shown} />
        </Card>
      ) : (
        <SuggestionDetail suggestion={shown} />
      )}
    </article>
  ) : null;

  return (
    <div className={LIST_AND_ONE}>
      <Card labelledBy="to-decide">
        <CardHead id="to-decide" title="To decide" note={note} />
        <ul className="-mx-2 my-0 list-none p-0">
          {suggestions.map((suggestion) => {
            const { id, title } = suggestion;
            const isShown = id === shown?.id;
            return (
              <li key={id} className={`border-t border-line first:border-t-0 ${BELOW_BAR}`}>
                <button
                  type="button"
                  aria-controls={isShown ? id : undefined}
                  aria-current={isWide ? isShown : undefined}
                  aria-expanded={isWide ? undefined : isShown}
                  onClick={(event) => pick(isShown && !isWide ? NONE : id, event.currentTarget)}
                  className={`flex w-full items-center gap-2.5 rounded-[6px] p-2 text-left ${BELOW_BAR} ${
                    isShown ? 'bg-sel' : 'hover:bg-hover'
                  }`}
                >
                  <span className="min-w-0 flex-1">
                    <span className="block font-medium [overflow-wrap:anywhere]">
                      <Sentence>{title}</Sentence>
                    </span>
                    <TypeAndPlace suggestion={suggestion} />
                  </span>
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
      {isWide ? detail : null}
    </div>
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
