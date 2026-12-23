import { useEffect, useRef, useState, type ReactNode } from 'react';
import type { CodingSetupItem, CodingSetupRequest, CodingSetupResult } from '../../../api/coding';
import { Check } from 'lucide-react';
import { DateTime } from '../../../components/ui/DateTime';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { NumberCard, NumberCards, PartsBar } from '../charts/NumberCard';
import {
  Action,
  Card,
  CardHead,
  Dot,
  Label,
  LoadError,
  PAGE,
  PageTitle,
  QUIET_ACTION,
  Sentence,
  STACK,
  TEXT_LINK,
  Waiting,
} from '../kit';
import { fullName } from '../projectLook';
import { useChangeCodingSetup, useCodingCleanUp } from '../queries';
import { WHOLE_SETUP } from '../suggestions/useSuggestions';
import { useAllTime } from '../view';
import { AGENT_NAMES, plural, serverName } from '../words';

/** The other actions are for the pages of skills and suggestions. */
type CleanUpAction = Extract<CodingSetupRequest['action'], 'switch_off' | 'keep' | 'bring_back'>;

type Reason = NonNullable<CodingSetupItem['reason']>;

const GROUPS: ReadonlyArray<{ reason: Reason; title: string; lead: string }> = [
  {
    reason: 'missing',
    title: 'Does not work any more',
    lead: 'These cannot start.',
  },
  {
    reason: 'double',
    title: 'There two times',
    lead: 'Your agent reads or loads the same thing twice.',
  },
  {
    reason: 'unused',
    title: 'No session used it',
    lead: 'Agents can also miss a skill that would help them. Take away the tick when you still want one.',
  },
  {
    reason: 'old_rule',
    title: 'Rules about something that is gone',
    lead: 'It can be better to correct such a rule than to take it out, so none of them is ticked.',
  },
];

const KINDS: Record<CodingSetupItem['kind'], string> = {
  mcp_server: 'MCP server',
  plugin: 'Plugin',
  rule: 'Rule',
  skill: 'Skill',
};

const nameOf = ({ kind, name }: CodingSetupItem) =>
  kind === 'mcp_server' ? serverName(name) : name;

/** What the person can switch off in their setup, with one yes, and bring back. */
export function CleanUpPage() {
  useDocumentTitle('Clean up');
  const cleanUp = useCodingCleanUp(useAllTime());
  const change = useChangeCodingSetup();
  const isWide = useMediaQuery('(min-width: 1417px)');
  /** What the person ticked or not. The others are ticked when their reason is a clear one. */
  const [ticks, setTicks] = useState<Record<string, boolean>>({});
  const [done, setDone] = useState<{
    action: CleanUpAction;
    results: CodingSetupResult[];
  }>();
  const { data } = cleanUp;
  const items = data?.items ?? [];
  const canGo = items.filter((item) => item.change);
  const isTicked = ({ id, reason }: CodingSetupItem) => ticks[id] ?? reason !== 'old_rule';
  const ticked = canGo.filter(isTicked).map(({ id }) => id);
  const save = (action: CleanUpAction, ids: string[]) => {
    setDone(undefined);
    change.mutate(
      { action, ids },
      {
        onSuccess: ({ results }) => setDone({ action, results }),
        // A part of it can be done.
        onError: () => void cleanUp.refetch(),
      }
    );
  };
  const switchedOff = data?.done.filter(({ state }) => state === 'off') ?? [];
  const kept = data?.done.filter(({ state }) => state === 'kept') ?? [];

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Clean up</PageTitle>
      {!data ? (
        cleanUp.isError ? (
          <LoadError
            title="Could not look at your setup."
            error={cleanUp.error}
            onRetry={() => void cleanUp.refetch()}
          />
        ) : (
          <Waiting className="h-[360px]" />
        )
      ) : (
        <>
          <Numbers done={switchedOff.length} items={items} />
          <div className="grid items-start gap-3 min-[1417px]:grid-cols-[minmax(0,2.4fr)_minmax(320px,1fr)]">
            <div className={STACK}>
              {data.reading ? (
                <Card label="To switch off">
                  <p role="status" className="m-0 text-fg-2">
                    Continua is still reading your sessions. What no session used shows up here
                    after that.
                  </p>
                </Card>
              ) : items.length === 0 ? (
                <Card label="To switch off">
                  <p className="m-0 text-fg-2">
                    Nothing has to go right now. Something shows up here when no session used it for
                    some weeks, when it is there two times, or when it does not work any more.
                  </p>
                </Card>
              ) : null}
              {GROUPS.map(({ lead, reason, title }) => {
                const group = canGo.filter((item) => item.reason === reason);
                return group.length > 0 ? (
                  <Card key={reason} labelledBy={reason}>
                    <CardHead
                      id={reason}
                      title={
                        <span className="inline-flex items-center gap-2">
                          <Dot color={COLORS[reason]} />
                          {title}
                        </span>
                      }
                      note={lead}
                    >
                      <span className="text-xs font-medium text-fg-2">{group.length}</span>
                    </CardHead>
                    <ul className="m-0 list-none p-0">
                      {group.map((item) => (
                        <Row
                          key={item.id}
                          busy={change.isPending}
                          isTicked={isTicked(item)}
                          item={item}
                          onKeep={() => save('keep', [item.id])}
                          onTick={(tick) => setTicks({ ...ticks, [item.id]: tick })}
                        />
                      ))}
                    </ul>
                  </Card>
                ) : null;
              })}
              {change.isError ? (
                <p role="alert" className="m-0 text-err">
                  {change.error.message}
                </p>
              ) : null}
              <ByHand
                busy={change.isPending}
                items={items.filter((item) => !item.change)}
                onKeep={(ids) => save('keep', ids)}
              />
              <DoneList
                action="Bring back"
                busy={change.isPending}
                items={switchedOff}
                onUndo={(id) => save('bring_back', [id])}
                title="Switched off"
              />
              <DoneList
                action="Suggest it again"
                busy={change.isPending}
                items={kept}
                onUndo={(id) => save('bring_back', [id])}
                title="You keep these"
              />
            </div>
            {isWide ? (
              <Summary
                busy={change.isPending}
                items={canGo.filter(isTicked)}
                total={canGo.length}
                onGo={() => save('switch_off', ticked)}
              />
            ) : null}
          </div>
          {canGo.length > 0 && !isWide ? (
            <div className="sticky bottom-0 z-10 flex flex-wrap items-center gap-x-4 gap-y-2 border-t border-line bg-ground py-3">
              <Action
                main
                busy={change.isPending}
                disabled={ticked.length === 0}
                onClick={() => save('switch_off', ticked)}
              >
                {ticked.length > 0 ? `Switch off ${ticked.length}` : 'Switch off'}
              </Action>
              <span className="min-w-0 flex-1 text-xs text-fg-3">
                {ticked.length === 0
                  ? 'Tick what you no longer need.'
                  : 'It counts for new sessions. Those that are open now keep what they have.'}
              </span>
            </div>
          ) : null}
          {done ? (
            <Result
              key={done.results.map(({ id }) => id).join() + done.action}
              action={done.action}
              busy={change.isPending}
              results={done.results}
              onClose={() => setDone(undefined)}
              onUndo={(ids) => save('bring_back', ids)}
            />
          ) : null}
        </>
      )}
    </div>
  );
}

const COLORS: Record<Reason, string> = {
  missing: 'var(--alarm)',
  double: 'var(--series-2)',
  unused: 'var(--series-1)',
  old_rule: 'var(--series-4)',
};

function Numbers({ done, items }: { done: number; items: readonly CodingSetupItem[] }) {
  const of = (kind: CodingSetupItem['kind']) => items.filter((item) => item.kind === kind);
  const why = (group: readonly CodingSetupItem[]) =>
    GROUPS.map(({ reason }) => group.filter((item) => item.reason === reason).length);
  const card = (name: string, group: readonly CodingSetupItem[], note: string) => (
    <NumberCard name={name} value={group.length.toLocaleString('en-US')} note={note}>
      <PartsBar colors={GROUPS.map(({ reason }) => COLORS[reason])} parts={why(group)} />
    </NumberCard>
  );
  return (
    <NumberCards label="Your setup in numbers">
      {card('Could go', items, 'Nothing is deleted, each one can come back')}
      {card('Skills', of('skill'), 'their names take room in each session')}
      {card('MCP servers', of('mcp_server'), 'their instructions take room in each session')}
      <NumberCard
        name="Switched off already"
        value={done.toLocaleString('en-US')}
        note="bring one back below"
      />
    </NumberCards>
  );
}

/** With more names than this, the card is higher than the window. */
const NAMES = 8;

/** What the one click does, beside the list. */
function Summary({
  busy,
  items,
  onGo,
  total,
}: {
  busy: boolean;
  items: readonly CodingSetupItem[];
  onGo: () => void;
  total: number;
}) {
  const kinds = (['skill', 'mcp_server', 'rule'] as const)
    .map((kind) => ({ kind, group: items.filter((item) => item.kind === kind) }))
    .filter(({ group }) => group.length > 0);
  return (
    <Card
      label="What you switch off"
      className="!px-5 !pb-5 !pt-4 min-[1417px]:sticky min-[1417px]:top-[calc(var(--top)+16px)]"
    >
      <p className="m-0 text-xs font-medium text-fg-3">You ticked</p>
      <p className="m-0 text-[28px] font-semibold leading-9 tracking-[-0.025em]">
        {items.length} <span className="text-lg text-fg-3">of {total}</span>
      </p>
      <div className="mt-3">
        <Action main busy={busy} disabled={items.length === 0} onClick={onGo}>
          {items.length > 0 ? `Switch off ${items.length}` : 'Switch off'}
        </Action>
      </div>
      {kinds.map(({ group, kind }) => (
        <section key={kind} aria-label={KINDS[kind]} className="mt-3">
          <Label as="h3">
            {plural(group.length, KINDS[kind] === 'MCP server' ? 'MCP server' : kind)}
          </Label>
          <ul className="m-0 mt-1 flex list-none flex-wrap gap-1.5 p-0">
            {group.slice(0, NAMES).map((item) => (
              <li
                key={item.id}
                className="max-w-full truncate rounded-[5px] bg-sel px-2 font-mono text-[11px] leading-[22px]"
              >
                {nameOf(item)}
              </li>
            ))}
            {group.length > NAMES ? (
              <li className="text-xs leading-[22px] text-fg-3">and {group.length - NAMES} more</li>
            ) : null}
          </ul>
        </section>
      ))}
      <ul className="m-0 mt-4 list-none space-y-2 border-t border-line p-0 pt-3.5 text-xs leading-[1.5] text-fg-2">
        {[
          'Continua changes a setting of your agent, or takes a rule out of its file.',
          'It counts for new sessions. Those that are open now keep what they have.',
          'Nothing is deleted. You can bring back each one here.',
        ].map((text) => (
          <li key={text} className="flex gap-2">
            <Check aria-hidden="true" className="mt-[2px] h-3.5 w-3.5 shrink-0 text-ok" />
            {text}
          </li>
        ))}
      </ul>
    </Card>
  );
}

/** A row of a card. */
const ROW = 'flex items-start gap-3 border-t border-line py-2.5 first:border-t-0';

/** What it is, for which projects it is there, and whose setup it is in. */
function Where({ item: { agent, kind, repository } }: { item: CodingSetupItem }) {
  return (
    <span className="block text-xs text-fg-3">
      {KINDS[kind]} · <span>{repository ? fullName(repository) : WHOLE_SETUP}</span> ·{' '}
      {AGENT_NAMES[agent]}
    </span>
  );
}

function Row({
  busy,
  isTicked,
  item,
  onKeep,
  onTick,
}: {
  busy: boolean;
  isTicked: boolean;
  item: CodingSetupItem;
  onKeep: () => void;
  onTick: (tick: boolean) => void;
}) {
  const name = nameOf(item);
  return (
    <li className={ROW}>
      <input
        type="checkbox"
        id={item.id}
        checked={isTicked}
        onChange={({ target }) => onTick(target.checked)}
        className="mt-0.5 h-4 w-4 shrink-0 accent-[var(--accent)] max-md:h-6 max-md:w-6"
      />
      <div className="grid min-w-0 flex-1 gap-x-8 min-[1800px]:grid-cols-[minmax(0,1fr)_minmax(0,1.7fr)]">
        <div className="min-w-0">
          <label htmlFor={item.id} className="block font-medium [overflow-wrap:anywhere]">
            <Sentence>{name}</Sentence>
          </label>
          <Where item={item} />
        </div>
        <div className="min-w-0">
          <p className="m-0 max-w-[76ch] max-[1799px]:mt-1 break-words leading-[1.5] text-fg-2">
            <Sentence>{item.says}</Sentence>
          </p>
          <details className="mt-1 max-w-[76ch] text-xs leading-[1.5]">
            <summary className={`w-fit cursor-pointer ${TEXT_LINK} max-md:py-1.5`}>
              What Continua changes
            </summary>
            <p className="m-0 mt-1 break-words text-fg-2">
              <Sentence>{item.change ?? ''}</Sentence>
            </p>
          </details>
        </div>
      </div>
      <button
        type="button"
        aria-label={`Keep ${name}`}
        aria-disabled={busy || undefined}
        className={`-my-1 ${QUIET_ACTION}`}
        onClick={() => {
          if (!busy) onKeep();
        }}
      >
        Keep
      </button>
    </li>
  );
}

/** What no file of Continua's reach has, together with the way to switch it off. */
function ByHand({
  busy,
  items,
  onKeep,
}: {
  busy: boolean;
  items: readonly CodingSetupItem[];
  onKeep: (ids: string[]) => void;
}) {
  const ways = new Map<string, CodingSetupItem[]>();
  for (const item of items) {
    const way = item.by_hand ?? '';
    ways.set(way, [...(ways.get(way) ?? []), item]);
  }
  if (items.length === 0) return null;
  return (
    <Card labelledBy="by-hand">
      <CardHead id="by-hand" title="Only you can switch these off" />
      <ul className="m-0 list-none p-0">
        {[...ways].map(([way, group]) => (
          <li key={way} className={ROW}>
            <div className="min-w-0 flex-1 leading-[1.5]">
              <Sentence>{way}</Sentence>
              <span className="mt-0.5 block font-mono text-xs text-fg-2 [overflow-wrap:anywhere]">
                {group.map(nameOf).sort().join(', ')}
              </span>
            </div>
            <button
              type="button"
              aria-label={`Keep ${plural(group.length, 'thing')}: ${way}`}
              aria-disabled={busy || undefined}
              className={`-my-1 ${QUIET_ACTION}`}
              onClick={() => {
                if (!busy) onKeep(group.map(({ id }) => id));
              }}
            >
              Keep
            </button>
          </li>
        ))}
      </ul>
    </Card>
  );
}

function DoneList({
  action,
  busy,
  items,
  onUndo,
  title,
}: {
  action: string;
  busy: boolean;
  items: readonly CodingSetupItem[];
  onUndo: (id: string) => void;
  title: string;
}) {
  return items.length > 0 ? (
    <Card label={title}>
      <CardHead title={title} />
      <ul className="m-0 list-none p-0">
        {items.map((item) => (
          <li key={item.id} className={ROW}>
            <div className="min-w-0 flex-1 leading-[1.5]">
              <span className="block font-medium [overflow-wrap:anywhere]">
                <Sentence>{nameOf(item)}</Sentence>
              </span>
              <span className="block break-words text-fg-2">
                <Sentence>{item.says}</Sentence>
              </span>
              <span className="block text-xs text-fg-3">
                {KINDS[item.kind]} · {item.repository ? fullName(item.repository) : WHOLE_SETUP} ·{' '}
                <DateTime relative value={item.at} />
              </span>
            </div>
            <button
              type="button"
              aria-label={`${action}: ${nameOf(item)}`}
              aria-disabled={busy || undefined}
              className={`-my-1 ${QUIET_ACTION}`}
              onClick={() => {
                if (!busy) onUndo(item.id);
              }}
            >
              {action}
            </button>
          </li>
        ))}
      </ul>
    </Card>
  ) : null;
}

const RESULTS: Record<CleanUpAction, (count: number) => ReactNode> = {
  switch_off: (count) =>
    `Switched off ${count}. New sessions start without ${count === 1 ? 'it' : 'them'}.`,
  keep: () => 'Saved. It is below now, under “You keep these”.',
  bring_back: (count) => (count === 1 ? 'It is back.' : `${count} are back.`),
};

/** Stays in view while the lists change, and takes the focus from the button that is gone. */
function Result({
  action,
  busy,
  onClose,
  onUndo,
  results,
}: {
  action: CleanUpAction;
  busy: boolean;
  onClose: () => void;
  onUndo: (ids: string[]) => void;
  results: readonly CodingSetupResult[];
}) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => box.current?.focus({ preventScroll: true }), []);
  const worked = results.filter(({ done }) => done);
  const changes = worked.flatMap(({ change }) => change ?? []);
  const failed = results.filter(({ done }) => !done);
  return (
    <div
      ref={box}
      tabIndex={-1}
      role="status"
      className="sticky bottom-4 z-20 w-fit max-w-full rounded-[8px] border border-line-strong bg-tip px-3.5 py-2 text-tip-on shadow-lg focus-visible:!outline-none"
    >
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 font-medium">
        <span>{worked.length > 0 ? RESULTS[action](worked.length) : 'Nothing is changed.'}</span>
        {changes.length > 0 ? (
          <button
            type="button"
            className="underline underline-offset-[3px] max-md:min-h-[40px]"
            onClick={() => {
              if (!busy) onUndo(changes);
            }}
          >
            Undo
          </button>
        ) : null}
        <button
          type="button"
          className="underline underline-offset-[3px] max-md:min-h-[40px]"
          onClick={onClose}
        >
          Close
        </button>
      </div>
      {failed.length > 0 ? (
        <ul className="m-0 mt-1.5 list-none space-y-1 p-0 leading-[1.45]">
          {failed.map(({ id, name, problem }) => (
            <li key={id} className="whitespace-pre-line break-words">
              {name ? `${name}: ` : ''}
              {problem}
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}
