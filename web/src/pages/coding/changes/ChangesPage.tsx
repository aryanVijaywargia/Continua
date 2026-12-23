import { useEffect, useRef, useState } from 'react';
import { ChevronRight } from 'lucide-react';
import type { CodingEffect, CodingEffectNumber } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { NumberCard, NumberCards, PartsBar } from '../charts/NumberCard';
import {
  Action,
  Bar,
  Card,
  CardHead,
  Chip,
  type ChipTone,
  LoadError,
  PAGE,
  PageTitle,
  Sentence,
  STACK,
  Waiting,
} from '../kit';
import { fullName } from '../projectLook';
import { useCodingEffects } from '../queries';
import { useAllTime } from '../view';
import { AGENT_NAMES, plural } from '../words';

/** The verdict `unknown` has no chip. Each but `same` has a sentence that says why it is so. */
const VERDICTS: Record<
  Exclude<CodingEffect['verdict'], 'unknown'>,
  { tone: ChipTone; word: string }
> = {
  better: { tone: 'good', word: 'Better' },
  worse: { tone: 'bad', word: 'Worse' },
  mixed: { tone: 'look', word: 'Better and worse' },
  same: { tone: 'plain', word: 'No big difference' },
};

const TRENDS: Record<CodingEffectNumber['trend'], { bar: string; word: string }> = {
  lower: { bar: 'var(--ok)', word: 'Less than before' },
  higher: { bar: 'var(--alarm)', word: 'More than before' },
  same: { bar: 'var(--fg-2)', word: 'About the same' },
  // The two can be far apart: only what it is from is not clear.
  unknown: { bar: 'var(--fg-2)', word: 'No clear answer' },
};

/** Of which projects the sessions count, when it is not one with a name. */
const SCOPES: Record<CodingEffect['scope'], string> = {
  project: 'One project',
  some_projects: 'Some projects',
  all_projects: 'All projects',
  no_project: 'No project',
};

/** What came after each change of the setup: better, worse, or nothing that shows. */
export function ChangesPage() {
  useDocumentTitle('Did it help?');
  const effects = useCodingEffects(useAllTime());
  const { data } = effects;
  const known = data?.changes.filter(({ verdict }) => verdict !== 'unknown') ?? [];
  const open = data?.changes.filter(({ verdict }) => verdict === 'unknown') ?? [];

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle lead="After each change of your setup, Continua compares the sessions of before with those since then. A difference can also have another reason, such as other work.">
        Did it help?
      </PageTitle>
      {!data ? (
        effects.isError ? (
          <LoadError
            title="Could not compare your sessions."
            error={effects.error}
            onRetry={() => void effects.refetch()}
          />
        ) : (
          <Waiting className="h-[430px]" />
        )
      ) : data.changes.length === 0 ? (
        <Card label="Changes">
          <p className="m-0 max-w-[76ch] leading-[1.5] text-fg-2">
            Continua knows of no change yet. One shows up here when you take a suggestion, switch
            something off, or use another main model or a new skill, and when an agent changes your
            CLAUDE.md or AGENTS.md. What you change in an editor yourself is not in the sessions, so
            it is not here.
          </p>
        </Card>
      ) : (
        <>
          <Numbers changes={data.changes} />
          {data.advice ? (
            <Card label="What you can do">
              <p className="m-0 max-w-[76ch] leading-[1.5] text-fg-2">
                <Sentence>{data.advice}</Sentence>
              </p>
            </Card>
          ) : null}
          <Changes changes={known} title="What your sessions show" />
          <Changes changes={open} folds title="Too early or not clear" />
        </>
      )}
    </div>
  );
}

function Numbers({ changes }: { changes: readonly CodingEffect[] }) {
  const count = (...wanted: Array<CodingEffect['verdict']>) =>
    changes.filter(({ verdict }) => wanted.includes(verdict)).length;
  const better = count('better');
  const worse = count('worse', 'mixed');
  const same = count('same');
  const open = count('unknown');
  const hasGroup = changes.some(({ parts }) => parts?.length);
  return (
    <NumberCards label="Your changes in numbers">
      <NumberCard
        name="Changes that Continua saw"
        value={`${changes.length}`}
        note={
          hasGroup ? 'those that came close together are one' : 'over all the time that it knows'
        }
      >
        <PartsBar
          colors={['var(--ok)', 'var(--alarm)', 'var(--fg-3)', 'var(--bar)']}
          parts={[better, worse, same, open]}
        />
      </NumberCard>
      <NumberCard
        name="Better since then"
        value={`${better}`}
        note="less went wrong, or less cost"
      />
      <NumberCard
        name="Worse, or worse in part"
        value={`${worse}`}
        note={worse > 0 ? 'have a look at these first' : 'no change looks worse'}
      />
      <NumberCard
        name="No difference, or not clear"
        value={`${same + open}`}
        note={`${same} the same, ${open} too early or not clear`}
      />
    </NumberCards>
  );
}

/** How many show at first, and how many more with each click. */
const STEP = 10;
/** So few of the folded ones need no fold. */
const FEW = 5;

function Changes({
  changes,
  folds = false,
  title,
}: {
  changes: readonly CodingEffect[];
  /** Whether many of them wait behind one line. */
  folds?: boolean;
  title: string;
}) {
  const [shown, setShown] = useState(STEP);
  const [isOpen, setIsOpen] = useState(false);
  const list = useRef<HTMLUListElement>(null);
  // The button can be gone after its click, so the first new one takes the focus.
  useEffect(() => {
    if (shown > STEP) {
      list.current?.children[shown - STEP]?.querySelector('h3')?.focus({ preventScroll: true });
    }
  }, [shown]);
  const isFolded = folds && changes.length > FEW;
  const left = changes.length - shown;
  if (changes.length === 0) return null;
  return (
    <Card label={title} className={isFolded ? '!py-2' : ''}>
      {isFolded ? (
        <h2 className="m-0 text-[length:inherit] font-[inherit]">
          <button
            type="button"
            aria-expanded={isOpen}
            onClick={() => setIsOpen(!isOpen)}
            className="-mx-1.5 flex min-h-9 w-[calc(100%+12px)] items-center gap-2 rounded-[6px] px-1.5 text-left hover:bg-hover max-md:min-h-[40px]"
          >
            <ChevronRight
              aria-hidden="true"
              className={`h-3.5 w-3.5 shrink-0 text-fg-3 transition-transform ${isOpen ? 'rotate-90' : ''}`}
            />
            <span className="font-medium">{title}</span>
            <span className="text-xs text-fg-3">{plural(changes.length, 'change')}</span>
          </button>
        </h2>
      ) : (
        <CardHead title={title} note={left > 0 ? plural(changes.length, 'change') : undefined} />
      )}
      {isFolded && !isOpen ? null : (
        <>
          <ul ref={list} className={`m-0 list-none p-0 ${isFolded ? 'pt-2' : ''}`}>
            {changes.slice(0, shown).map((change) => (
              <Change key={change.id} change={change} />
            ))}
          </ul>
          {left > 0 ? (
            <Action className="mt-1" onClick={() => setShown(shown + STEP)}>
              Show {Math.min(STEP, left)} more
            </Action>
          ) : null}
        </>
      )}
    </Card>
  );
}

function Change({ change }: { change: CodingEffect }) {
  const {
    agent,
    at,
    beside,
    numbers,
    parts = [],
    repository,
    says,
    scope,
    title,
    until,
    verdict,
  } = change;
  return (
    <li className="grid gap-x-8 gap-y-3 border-t border-line py-3.5 first:border-t-0 first:pt-1 min-[1181px]:grid-cols-2">
      <div className="min-w-0">
        <h3
          tabIndex={-1}
          className="m-0 text-[length:inherit] font-medium leading-[1.4] [overflow-wrap:anywhere]"
        >
          <Sentence>{title}</Sentence>
        </h3>
        <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-3">
          {verdict === 'unknown' ? null : (
            <Chip tone={VERDICTS[verdict].tone}>{VERDICTS[verdict].word}</Chip>
          )}
          <span>
            <span>{repository ? fullName(repository) : SCOPES[scope]}</span> · {AGENT_NAMES[agent]}{' '}
            · <DateTime relative value={at} />
            {until ? (
              <>
                , taken back <DateTime relative value={until} />
              </>
            ) : null}
          </span>
        </div>
        <Parts parts={parts} />
        {verdict !== 'same' ? (
          <p className="m-0 mt-2 max-w-[76ch] leading-[1.5] text-fg-2">{says}</p>
        ) : null}
        {beside ? (
          <p className="m-0 mt-2 max-w-[76ch] break-words text-xs leading-[1.5] text-fg-3">
            <Sentence>{beside}</Sentence>
          </p>
        ) : null}
      </div>
      {numbers.length > 0 ? (
        <ul className="m-0 list-none space-y-2 rounded-[8px] border border-line bg-raised px-3.5 py-3 min-[1181px]:self-start">
          {numbers.map((number) => (
            <NumberRow key={number.says} isClear={verdict !== 'unknown'} number={number} />
          ))}
        </ul>
      ) : null}
    </li>
  );
}

/** So many of the things that changed together show at first. */
const SHOWN_PARTS = 5;

/** What each of several changes was. */
function Parts({ parts }: { parts: readonly string[] }) {
  const isLong = parts.length > SHOWN_PARTS + 1;
  const list = (some: readonly string[]) => (
    <ul className="m-0 list-disc space-y-0.5 pl-4 [overflow-wrap:anywhere]">
      {some.map((part, index) => (
        <li key={index}>
          <Sentence>{part}</Sentence>
        </li>
      ))}
    </ul>
  );
  if (parts.length === 0) return null;
  return (
    <div className="mt-2 max-w-[76ch] leading-[1.5] text-fg-2">
      {list(isLong ? parts.slice(0, SHOWN_PARTS) : parts)}
      {isLong ? (
        <details className="mt-0.5">
          <summary className="cursor-pointer text-xs text-fg-3">
            {parts.length - SHOWN_PARTS} more
          </summary>
          {list(parts.slice(SHOWN_PARTS))}
        </details>
      ) : null}
    </div>
  );
}

/** Two bars, before over since, with the sentence that has the numbers. */
function NumberRow({
  isClear,
  number: { after, before, says, trend },
}: {
  /** Without a verdict on the change, a green or red bar would look like one. */
  isClear: boolean;
  number: CodingEffectNumber;
}) {
  const { word } = TRENDS[trend];
  const { bar } = TRENDS[isClear ? trend : 'unknown'];
  const most = Math.max(before, after) || 1;
  return (
    <li className="flex items-start gap-3">
      <span className="mt-1 w-[72px] shrink-0 space-y-[3px] md:w-[120px]" title={word}>
        <Bar share={before / most} color="var(--bar)" />
        <Bar share={after / most} color={bar} />
      </span>
      <span className="min-w-0 max-w-[76ch] break-words leading-[1.45] text-fg">
        <span className="sr-only">{word}: </span>
        <Sentence>{says}</Sentence>
      </span>
    </li>
  );
}
