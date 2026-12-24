import { useEffect, useId, useRef, useState } from 'react';
import { ChevronDown } from 'lucide-react';
import { Link, NavLink, useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import type { CodingDecisionRequest, CodingSkillAdvice } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { zoomOf } from '../../../utils/zoomOf';
import { ROOMY } from '../findings/look';
import {
  Card,
  HERO,
  LoadError,
  PAGE,
  PageTitle,
  QUIET_ACTION,
  Sentence,
  STACK,
  Waiting,
} from '../kit';
import { SetupsBody } from '../oneSetup/SetupsBody';
import { useDecideCoding } from '../queries';
import { Answer, MarkDot, Purpose } from '../simple';
import { skillsHeadline, tasksOf } from '../skills/skillWords';
import {
  AREAS,
  PATHS,
  plainSentence,
  plural,
  shortText,
  SWITCH_OFF,
  toDoPath,
  type Area,
} from '../words';
import { Noted } from './Decided';
import { Done } from './Done';
import { KINDS, type Problem } from './kinds';
import { BELOW_BAR, Linked, Updating } from './parts';
import { SavedContext } from './saved';
import { ServersBody } from './ServersBody';
import { SetupResult } from './SetupResult';
import { NotesBody, PluginSkills, SkillsBody, TestsBody } from './SkillBodies';
import { SuggestionDetail } from './SuggestionDetail';
import { NothingToSwitchOff, SwitchOffList } from './SwitchOff';
import { useToDo, type ToDo } from './toDo';
import { useSetupChange, type SetupChange } from './useSetupChange';
import { placeOf, type Suggestion } from './useSuggestions';

/** From this width on, the open suggestion stands beside the list. */
const WIDE = '(min-width: 1417px)';
const LIST_AND_ONE =
  'grid items-start gap-3 min-[1417px]:grid-cols-[minmax(280px,1fr)_minmax(0,1.6fr)]';

/** What the person can change, and what came of what they changed. */
export function SuggestionsPage() {
  useDocumentTitle('Suggestions');
  const { pathname } = useLocation();
  const toDo = useToDo();
  const change = useSetupChange();
  const [saved, setSaved] = useState<CodingDecisionRequest>();
  /** Only one message at a time, because both stand at the bottom of the window. */
  const setup: SetupChange = {
    ...change,
    save: (action, ids) => {
      setSaved(undefined);
      change.save(action, ids);
    },
  };
  const isDone = pathname === PATHS.done;

  return (
    <SavedContext.Provider
      value={(decision) => {
        change.forget();
        setSaved(decision);
      }}
    >
      <div className={`${PAGE} ${STACK}`}>
        <PageTitle>Suggestions</PageTitle>
        <Purpose
          of="suggestions"
          more="Repairs, things to remove, and habits that cost time. “Done” shows if your changes helped."
        >
          What can you change, so that your agents work better?
        </Purpose>
        <div className="flex min-h-[36px] flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <nav aria-label="Suggestions" className="flex gap-1">
            <Tab to={PATHS.suggestions}>To do</Tab>
            <Tab to={PATHS.done}>Done</Tab>
          </nav>
          {isDone || toDo.isPending ? null : <Areas entries={toDo.entries} />}
        </div>
        {isDone ? (
          <Done findingsQuery={toDo.suggestions.findingsQuery} setup={setup} />
        ) : (
          <ToDoList setup={setup} toDo={toDo} />
        )}
        <SetupResult setup={setup} />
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

const Tab = ({ children, to }: { children: string; to: string }) => (
  <NavLink
    end
    to={to}
    className="inline-flex min-h-[30px] items-center rounded-[7px] px-3 font-medium text-fg-3 hover:bg-hover hover:text-fg aria-[current=page]:bg-sel aria-[current=page]:text-fg max-md:min-h-[40px]"
  >
    {children}
  </NavLink>
);

/** The part of the list that the person looks at, from the address. */
function useArea(): Area | undefined {
  const about = useSearchParams()[0].get('about');
  return AREA_IDS.find((area) => area === about);
}
const AREA_IDS = Object.keys(AREAS) as Area[];

function Areas({ entries }: { entries: readonly ToDo[] }) {
  const area = useArea();
  const chip = (name: string, count: number, own?: Area) => (
    <Link
      key={name}
      to={toDoPath(own)}
      aria-current={own === area ? 'true' : undefined}
      className="inline-flex min-h-[28px] items-center gap-1.5 rounded-[6px] border border-transparent px-2.5 text-xs font-medium text-fg-3 hover:text-fg aria-[current]:border-line-strong aria-[current]:bg-raised aria-[current]:text-fg max-md:min-h-[38px]"
    >
      {name} <span className="tabular-nums text-fg-3">{count}</span>
    </Link>
  );
  return (
    <nav
      aria-label="What it is about"
      className="flex flex-wrap gap-0.5 rounded-[8px] bg-soft p-0.5"
    >
      {chip('All', entries.length)}
      {AREA_IDS.map((own) =>
        chip(AREAS[own], entries.filter((entry) => entry.area === own).length, own)
      )}
    </nav>
  );
}

function ToDoList({ setup, toDo }: { setup: SetupChange; toDo: ReturnType<typeof useToDo> }) {
  const area = useArea();
  const { hash } = useLocation();
  const { cleanUp, isPending, skillsQuery, suggestions } = toDo;
  const { claimsQuery, findingsQuery, noted, outdated, unused } = suggestions;
  const failed = [findingsQuery, claimsQuery].find(({ data, isError }) => isError && !data);
  if (isPending) {
    return (
      <div className={LIST_AND_ONE}>
        <Waiting className="h-[430px]" />
        <Waiting className="h-[360px]" />
      </div>
    );
  }
  const entries = toDo.entries.filter((entry) => !area || entry.area === area);
  const isReading = Boolean(cleanUp.data?.reading || skillsQuery.data?.reading);
  const wantsOff = hash === `#${SWITCH_OFF}` || unused.some(({ id }) => hash === `#${id}`);
  const hasNothingOff = wantsOff && !entries.some(({ of }) => of.is === 'off');
  return (
    <>
      {failed?.error ? (
        <LoadError
          title="Could not load all suggestions."
          error={failed.error}
          onRetry={() => void failed.refetch()}
        />
      ) : null}
      {cleanUp.isError && !cleanUp.data ? (
        <LoadError
          title="Could not look at your setup."
          error={cleanUp.error}
          onRetry={() => void cleanUp.refetch()}
        />
      ) : null}
      {skillsQuery.isError && !skillsQuery.data ? (
        <LoadError
          title="Could not look at your skills."
          error={skillsQuery.error}
          onRetry={() => void skillsQuery.refetch()}
        />
      ) : null}
      {entries.length === 0 ? (
        <Answer
          more={
            isReading
              ? 'Continua is still reading your sessions. What no session used shows up here after that.'
              : 'A suggestion shows up here when a problem happens in several sessions, or when something in your setup is broken or never used.'
          }
        >
          {!failed && cleanUp.data && skillsQuery.data && !isReading
            ? `Nothing to change ${area ? `in ${IN_AREA[area]} ` : ''}right now`
            : 'Nothing found so far'}
        </Answer>
      ) : (
        <>
          <Answer more={outdated ? <Updating /> : undefined}>
            {headlineOf(entries, area, skillsQuery.data?.skills ?? [])}
          </Answer>
          <ToDecide key={area} entries={entries} setup={setup} />
        </>
      )}
      {hasNothingOff ? (
        <Linked isHere>
          <NothingToSwitchOff isReading={isReading} />
        </Linked>
      ) : isReading && entries.length > 0 ? (
        <p role="status" className="m-0 px-1 text-fg-2">
          Continua is still reading your sessions, so this list can grow.
        </p>
      ) : null}
      <Noted claims={area ? noted.filter(({ kind }) => KINDS[kind].area === area) : noted} />
    </>
  );
}

const IN_AREA: Record<Area, string> = {
  skills: 'your skills',
  tools: 'your tools',
  instructions: 'your instructions',
};

/** What needs the person, with the same numbers as on the page of the area. */
function headlineOf(
  entries: readonly ToDo[],
  area: Area | undefined,
  skills: readonly CodingSkillAdvice[]
): string {
  const inSkills = area === 'skills' ? skillsHeadline(tasksOf(skills)) : undefined;
  return inSkills ?? `${plural(entries.length, 'thing')} to improve`;
}

/** So many are in view before the person asks for more. */
const FIRST = 8;

/** Goes back up to the start of what is open, when that is out of view or behind the bar. */
function showStart(article: HTMLElement | null) {
  if (!article) return;
  const bar = parseFloat(getComputedStyle(article).scrollMarginTop) || 0;
  if (article.getBoundingClientRect().top < bar * zoomOf(article)) article.scrollIntoView();
}

/** The id in an address. A person can type one that is no text. */
function idIn(hash: string): string {
  try {
    return decodeURIComponent(hash.slice(1));
  } catch {
    return hash.slice(1);
  }
}

/** Closes the open one, where it opens below its title. */
const NONE = '';

/** All that can be done, and the open one: beside the list, or below its title when there is no room. */
function ToDecide({ entries, setup }: { entries: readonly ToDo[]; setup: SetupChange }) {
  const isWide = useMediaQuery(WIDE);
  const [all, setAll] = useState(false);
  const { hash, search, state } = useLocation();
  const navigate = useNavigate();
  const has = (id: string | undefined) => (entry: ToDo) =>
    id !== undefined && entry.ids.includes(id);
  const wanted = idIn(hash);
  const linked = entries.some(has(wanted)) ? wanted : undefined;
  // In the history, so that the way back from a proof finds it as it was.
  const picked = (state as { picked?: string } | null)?.picked ?? linked;
  // After a decision about one project, the next one with the same problem comes.
  const [lastKind, setLastKind] = useState<string>();
  const next = entries.find((entry) => kindOf(entry) === lastKind);
  const isClosed = picked === NONE || (picked === undefined && !isWide);
  const entry = isClosed
    ? undefined
    : (entries.find(has(picked)) ?? next ?? (isWide ? entries[0] : undefined));
  /** Of several suggestions in the entry, the one that is open. */
  const shown = entry && (picked !== undefined && has(picked)(entry) ? picked : entry.ids[0]);
  const openAt = entry ? entries.indexOf(entry) : -1;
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
  }, [isWide, shown]);
  // The browser looks for the place of a link before the suggestions are here.
  useEffect(() => {
    const place = linked ? document.getElementById(linked) : null;
    // With its title, which stands above it in the list.
    (place?.closest('li') ?? place)?.scrollIntoView();
    place?.focus({ preventScroll: true });
  }, [linked]);

  if (entry && kindOf(entry) !== lastKind) setLastKind(kindOf(entry));
  const detail =
    entry && shown ? (
      <article
        key={kindOf(entry)}
        ref={article}
        id={shown}
        tabIndex={-1}
        aria-label={entry.title}
        className={isWide ? `min-w-0 rounded-[10px] ${BELOW_BAR}` : 'pb-5 pl-[17px]'}
      >
        {isWide ? (
          <Card className={ROOMY}>
            <h2 className={HERO}>{entry.title}</h2>
            <p className="m-0 mt-1 text-[15px] leading-[1.5] text-fg-2">
              <Sentence>{entry.why}</Sentence>
            </p>
            <Body entry={entry} setup={setup} shown={shown} onPick={pick} />
          </Card>
        ) : (
          <Body entry={entry} setup={setup} shown={shown} onPick={pick} />
        )}
      </article>
    ) : null;
  const listed = all || openAt >= FIRST ? entries : entries.slice(0, FIRST);

  return (
    <div className={LIST_AND_ONE}>
      <section
        aria-label="What you can do"
        className="min-w-0 rounded-[10px] border border-line bg-panel px-2 py-1"
      >
        <ul className="m-0 list-none divide-y divide-line p-0">
          {listed.map((one) => {
            const isShown = one === entry;
            return (
              <li key={kindOf(one)} className={BELOW_BAR}>
                <button
                  ref={isShown ? row : undefined}
                  type="button"
                  aria-controls={isShown ? shown : undefined}
                  aria-current={isWide ? isShown : undefined}
                  aria-expanded={isWide ? undefined : isShown}
                  onClick={() => pick(isShown && !isWide ? NONE : one.ids[0])}
                  className={`my-1 flex w-full gap-2.5 rounded-[6px] px-2 py-2 text-left leading-[1.45] ${BELOW_BAR} ${
                    isShown && isWide ? 'bg-sel' : 'hover:bg-hover'
                  }`}
                >
                  <span className="flex h-[1.45em] items-center">
                    <MarkDot mark={one.mark} />
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="block font-medium">{one.title}</span>
                    <span className="block truncate text-xs text-fg-3">{one.note}</span>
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
                    <p className="m-0 pl-[25px] text-fg-2">
                      <Sentence>{one.why}</Sentence>
                    </p>
                    {detail}
                  </>
                ) : null}
              </li>
            );
          })}
        </ul>
        {listed.length < entries.length ? (
          <button type="button" className={`my-1 ${QUIET_ACTION}`} onClick={() => setAll(true)}>
            Show {entries.length - listed.length} more
          </button>
        ) : null}
      </section>
      {isWide ? detail : null}
    </div>
  );
}

/** Stays the same when a decision takes one suggestion of an entry away. */
const kindOf = ({ id, of }: ToDo) => (of.is === 'problem' ? of.problem.kind : id);

function Body({
  entry: { area, of },
  onPick,
  setup,
  shown,
}: {
  entry: ToDo;
  onPick: (id: string) => void;
  setup: SetupChange;
  shown: string;
}) {
  switch (of.is) {
    case 'problem': {
      const { suggestions } = of.problem;
      const suggestion = suggestions.find(({ id }) => id === shown) ?? suggestions[0];
      return <OneOf problem={of.problem} shown={suggestion} onPick={onPick} />;
    }
    case 'setups':
      return <SetupsBody setups={of.setups} />;
    case 'servers':
      return <ServersBody claims={of.claims} />;
    case 'skills':
      return <SkillsBody task={of.task} />;
    case 'notes':
      return <NotesBody notes={of.notes} />;
    case 'tests':
      return <TestsBody skills={of.skills} />;
    case 'off':
      return (
        <>
          {of.items.length > 0 ? (
            <SwitchOffList
              key={area}
              isReading={Boolean(setup.cleanUp.data?.reading)}
              items={of.items}
              setup={setup}
            />
          ) : null}
          {of.ofPlugins?.length ? <PluginSkills skills={of.ofPlugins} /> : null}
        </>
      );
  }
}

/** How many letters of a suggestion a choice shows. The whole text is below it. */
const LONG_OPTION = 70;
const SHORT_OPTION = 40;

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
  const optionOf = (one: Suggestion) => {
    const place = placeOf(one.claim);
    if (!arePlaces) return shortText(plainSentence(one.title), LONG_OPTION);
    const own = suggestions.filter(({ claim }) => placeOf(claim) === place);
    if (own.length === 1) return place;
    const title = shortText(plainSentence(one.title), SHORT_OPTION);
    return `${place}, ${own.indexOf(one) + 1} of ${own.length}: ${title}`;
  };
  const arePlaces = new Set(suggestions.map(({ claim }) => placeOf(claim))).size > 1;
  return (
    <>
      {suggestions.length > 1 ? (
        <div className="mt-4">
          <label htmlFor={id} className="block text-xs font-medium text-fg-3">
            {arePlaces
              ? 'Each project needs its own change. This is for'
              : `There are ${suggestions.length} changes to decide about. This one is about`}
          </label>
          <select
            id={id}
            value={shown.id}
            onChange={(event) => onPick(event.target.value)}
            className="mt-1 h-8 w-full max-w-[440px] rounded-[8px] border border-line-strong bg-raised px-2 text-fg max-md:h-10"
          >
            {suggestions.map((one) => (
              <option key={one.id} value={one.id}>
                {optionOf(one)}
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
  applied: 'Saved. You find it under “Done”.',
  rejected: 'Saved. You find it under “Done”.',
  open: 'Taken back. It is under “To do” again.',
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
