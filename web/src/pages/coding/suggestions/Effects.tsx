import { useEffect, useRef, useState, type ReactNode } from 'react';
import type { CodingEffect, CodingEffectNumber } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { Action, Bar, QUIET_ACTION, Sentence } from '../kit';
import { fullName } from '../projectLook';
import { Block, Fold, Item, type Mark } from '../simple';
import { AGENT_NAMES, plural } from '../words';

const MARKS: Record<CodingEffect['verdict'], Mark> = {
  better: 'good',
  worse: 'repair',
  mixed: 'decide',
  same: 'plain',
  unknown: 'unknown',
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

/** What came after each change of the setup. Those without an answer wait behind one line. */
export function Effects({ changes }: { changes: readonly CodingEffect[] }) {
  const known = changes.filter(({ verdict }) => verdict !== 'unknown');
  const unclear = changes.filter(({ verdict }) => verdict === 'unknown');
  return (
    <>
      {known.length > 0 ? (
        <Changes changes={known}>
          {(rows) => (
            <Block
              isPlain
              title="Did it help?"
              note="Your sessions after each change, compared with those before. Other work can be a reason too."
            >
              {rows}
            </Block>
          )}
        </Changes>
      ) : null}
      {unclear.length > 0 ? (
        <Fold
          isPlain
          title={`${plural(unclear.length, 'change')} without a clear answer`}
          note="Too few sessions so far, or too much changed at once"
        >
          <Changes changes={unclear}>
            {(rows) => <ul className="m-0 list-none divide-y divide-line p-0">{rows}</ul>}
          </Changes>
        </Fold>
      ) : null}
    </>
  );
}

/** How many show at first, and how many more with each click. */
const STEP = 10;

function Changes({
  changes,
  children,
}: {
  changes: readonly CodingEffect[];
  children: (rows: ReactNode) => ReactNode;
}) {
  const [shown, setShown] = useState(STEP);
  const box = useRef<HTMLDivElement>(null);
  // The button can be gone after its click, so the first new one takes the focus.
  useEffect(() => {
    if (shown > STEP) {
      box.current?.querySelectorAll('h3')[shown - STEP]?.focus({ preventScroll: true });
    }
  }, [shown]);
  const left = changes.length - shown;
  return (
    <div ref={box}>
      {children(
        changes.slice(0, shown).map((change) => <Change key={change.id} change={change} />)
      )}
      {left > 0 ? (
        <Action className="mt-2" onClick={() => setShown(shown + STEP)}>
          Show {Math.min(STEP, left)} more
        </Action>
      ) : null}
    </div>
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
  const [isOpen, setIsOpen] = useState(false);
  const hasMore = numbers.length + parts.length > 0 || Boolean(beside);
  return (
    <Item
      mark={MARKS[verdict]}
      title={
        <h3 tabIndex={-1} className="m-0 text-[length:inherit] font-medium">
          <Sentence>{title}</Sentence>
        </h3>
      }
      why={
        <>
          {says}
          <span className="block text-xs text-fg-3">
            <span>{repository ? fullName(repository) : SCOPES[scope]}</span> · {AGENT_NAMES[agent]}{' '}
            · <DateTime relative value={at} />
            {until ? (
              <>
                , taken back <DateTime relative value={until} />
              </>
            ) : null}
          </span>
        </>
      }
      action={
        hasMore ? (
          <button
            type="button"
            aria-expanded={isOpen}
            onClick={() => setIsOpen(!isOpen)}
            className={`-mx-2 ${QUIET_ACTION}`}
          >
            {isOpen ? 'Hide the numbers' : 'Show the numbers'}
          </button>
        ) : null
      }
    >
      {isOpen ? (
        <div className="mt-2 max-w-[76ch] space-y-3 leading-[1.5] text-fg-2">
          {numbers.length > 0 ? (
            <ul className="m-0 list-none space-y-2 p-0">
              {numbers.map((number) => (
                <NumberRow key={number.says} isClear={verdict !== 'unknown'} number={number} />
              ))}
            </ul>
          ) : null}
          {parts.length > 0 ? (
            <ul className="m-0 list-disc space-y-0.5 pl-4 [overflow-wrap:anywhere]">
              {parts.map((part, index) => (
                <li key={index}>
                  <Sentence>{part}</Sentence>
                </li>
              ))}
            </ul>
          ) : null}
          {beside ? (
            <p className="m-0 break-words text-xs text-fg-3">
              <Sentence>{beside}</Sentence>
            </p>
          ) : null}
        </div>
      ) : null}
    </Item>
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
      <span className="mt-1.5 w-[72px] shrink-0 space-y-[3px] md:w-[120px]" title={word}>
        <Bar share={before / most} color="var(--bar)" />
        <Bar share={after / most} color={bar} />
      </span>
      <span className="min-w-0 break-words text-fg">
        <span className="sr-only">{word}: </span>
        <Sentence>{says}</Sentence>
      </span>
    </li>
  );
}
