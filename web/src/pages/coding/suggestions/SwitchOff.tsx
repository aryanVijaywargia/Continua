import { useState } from 'react';
import type { CodingSetupItem } from '../../../api/coding';
import { Action, Label, QUIET_ACTION, Sentence, TEXT_LINK } from '../kit';
import { Fold } from '../simple';
import { AGENT_NAMES, plainSentence, plural } from '../words';
import { WritesInto } from '../work/WritesInto';
import { setupName, setupPlace, type SetupChange } from './useSetupChange';

type Reason = NonNullable<CodingSetupItem['reason']>;

/** What broke or is there twice first, and last the rules, which can be better to correct. */
const REASONS: ReadonlyArray<{ reason: Reason; why: (item: CodingSetupItem) => string }> = [
  { reason: 'missing', why: () => 'It cannot start any more.' },
  { reason: 'double', why: () => 'It is there two times.' },
  { reason: 'unused', why: ({ agent }) => `No ${AGENT_NAMES[agent]} session used it.` },
  {
    reason: 'old_rule',
    why: () => 'It names something that is gone. It can be better to correct it.',
  },
];

const STILL_READING =
  'Continua is still reading your sessions. What no session used shows up here after that.';

/** What the person can switch off in their setup with one click. */
export function SwitchOffList({
  items,
  isReading,
  setup: { busy, save },
}: {
  items: readonly CodingSetupItem[];
  isReading: boolean;
  setup: SetupChange;
}) {
  /** What the person ticked or not. The others are ticked when their reason is a clear one. */
  const [ticks, setTicks] = useState<Record<string, boolean>>({});
  const canGo = REASONS.flatMap(({ reason, why }) =>
    items
      .filter((item) => item.change && item.reason === reason)
      .map((item) => ({ item, why: why(item) }))
  );
  /** What no file of Continua's reach has, together with the way to switch it off. */
  const ways = new Map<string, CodingSetupItem[]>();
  for (const item of items.filter(({ change }) => !change)) {
    const way = item.by_hand ?? '';
    ways.set(way, [...(ways.get(way) ?? []), item]);
  }
  const isTicked = ({ id, reason }: CodingSetupItem) => ticks[id] ?? reason !== 'old_rule';
  const ticked = canGo.filter(({ item }) => isTicked(item)).map(({ item }) => item.id);
  return (
    <div className="mt-3">
      {isReading ? (
        <p role="status" className="m-0 max-w-[76ch] pb-2 text-fg-2">
          {STILL_READING}
        </p>
      ) : null}
      {canGo.length > 0 ? (
        <>
          <ul className="m-0 list-none divide-y divide-line p-0">
            {canGo.map(({ item, why }) => (
              <Row
                key={item.id}
                item={item}
                isTicked={isTicked(item)}
                onTick={(tick) => setTicks({ ...ticks, [item.id]: tick })}
                why={why}
                onKeep={() => save('keep', [item.id])}
              />
            ))}
          </ul>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2 border-t border-line pt-3.5">
            <Action
              main
              busy={busy}
              disabled={ticked.length === 0}
              onClick={() => save('switch_off', ticked)}
            >
              {ticked.length > 0 ? `Switch off ${ticked.length}` : 'Switch off'}
            </Action>
            <span className="min-w-0 max-w-[76ch] flex-[1_1_240px] text-xs text-fg-3">
              Nothing is deleted. You can bring each one back under “Done”. Sessions that are open
              now keep what they have.{' '}
              <WritesInto
                files={canGo.flatMap(({ item }) => (isTicked(item) && item.file ? item.file : []))}
              />
            </span>
          </div>
        </>
      ) : null}
      {ways.size > 0 ? (
        <section
          aria-label="Only you can switch these off"
          className={canGo.length > 0 ? 'mt-6' : ''}
        >
          <Label as="h3">Only you can switch these off</Label>
          <ul className="m-0 mt-1 list-none divide-y divide-line p-0">
            {[...ways].map(([way, group]) => (
              <li key={way} className="flex items-start gap-3 py-2.5">
                <div className="min-w-0 flex-1 leading-[1.45]">
                  <span className="block font-medium [overflow-wrap:anywhere]">
                    {group.map(setupName).sort().join(', ')}
                  </span>
                  <span className="block max-w-[76ch] text-fg-2">
                    <Sentence>{way}</Sentence>
                  </span>
                </div>
                <Keep
                  what={`${plural(group.length, 'thing')}: ${plainSentence(way)}`}
                  onClick={() =>
                    save(
                      'keep',
                      group.map(({ id }) => id)
                    )
                  }
                />
              </li>
            ))}
          </ul>
        </section>
      ) : null}
    </div>
  );
}

/** For a link that leads here when there is nothing. */
export const NothingToSwitchOff = ({ isReading }: { isReading: boolean }) => (
  <Fold isOpen isPlain title="Nothing to switch off right now">
    <p role={isReading ? 'status' : undefined} className="m-0 max-w-[76ch] text-fg-2">
      {isReading
        ? STILL_READING
        : 'Something shows up here when no session used it for some weeks, when it is there two times, or when it does not work any more.'}
    </p>
  </Fold>
);

function Row({
  item,
  onKeep,
  onTick,
  isTicked,
  why,
}: {
  item: CodingSetupItem;
  onKeep: () => void;
  onTick: (tick: boolean) => void;
  isTicked: boolean;
  why: string;
}) {
  const name = setupName(item);
  return (
    <li className="flex items-start gap-3 py-2.5">
      <input
        type="checkbox"
        id={item.id}
        checked={isTicked}
        onChange={({ target }) => onTick(target.checked)}
        className="mt-0.5 h-4 w-4 shrink-0 accent-[var(--accent)] max-md:h-6 max-md:w-6"
      />
      <div className="min-w-0 flex-1 leading-[1.45]">
        <label htmlFor={item.id} className="block font-medium [overflow-wrap:anywhere]">
          <Sentence>{name}</Sentence>
        </label>
        <span className="block text-fg-2">{why}</span>
        <details className="max-w-[76ch] text-xs leading-[1.5] text-fg-3">
          <summary className="w-fit cursor-pointer max-md:py-1.5">
            {setupPlace(item)}. <span className={TEXT_LINK}>Details</span>
          </summary>
          <p className="m-0 mt-1 break-words text-fg-2">
            <Sentence>{item.says}</Sentence> <Sentence>{item.change ?? ''}</Sentence>
          </p>
        </details>
      </div>
      <Keep what={name} onClick={onKeep} />
    </li>
  );
}

const Keep = ({ onClick, what }: { onClick: () => void; what: string }) => (
  <button
    type="button"
    aria-label={`Keep ${what}`}
    className={`-my-1 ${QUIET_ACTION}`}
    onClick={onClick}
  >
    Keep
  </button>
);
