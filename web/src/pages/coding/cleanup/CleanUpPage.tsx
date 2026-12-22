import { useEffect, useRef, useState, type ReactNode } from 'react';
import type { CodingSetupItem, CodingSetupRequest, CodingSetupResult } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  Action,
  Chip,
  LoadError,
  PAGE,
  PageTitle,
  QUIET_ACTION,
  SectionTitle,
  Sentence,
  WaitingRows,
} from '../kit';
import { useChangeCodingSetup, useCodingCleanUp } from '../queries';
import { useAllTime } from '../view';
import { AGENT_NAMES, plural, serverName } from '../words';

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
  /** What the person ticked or not. The others are ticked when their reason is a clear one. */
  const [ticks, setTicks] = useState<Record<string, boolean>>({});
  const [done, setDone] = useState<{
    action: CodingSetupRequest['action'];
    results: CodingSetupResult[];
  }>();
  const { data } = cleanUp;
  const items = data?.items ?? [];
  const canGo = items.filter((item) => item.change);
  const isTicked = ({ id, reason }: CodingSetupItem) => ticks[id] ?? reason !== 'old_rule';
  const ticked = canGo.filter(isTicked).map(({ id }) => id);
  const save = (action: CodingSetupRequest['action'], ids: string[]) => {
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
    <div className={PAGE}>
      <PageTitle lead="Skills, MCP servers and rules that your agents do not need. Switching one off changes a setting of your agent, or takes a rule out of its file. Nothing is deleted, and you can bring back each one below.">
        Clean up
      </PageTitle>
      {!data ? (
        cleanUp.isError ? (
          <LoadError
            title="Could not look at your setup."
            error={cleanUp.error}
            onRetry={() => void cleanUp.refetch()}
          />
        ) : (
          <WaitingRows rows={4} />
        )
      ) : (
        <>
          {data.reading ? (
            <p role="status" className="mt-7 max-w-[72ch] leading-[1.5] text-fg-2">
              Continua is still reading your sessions. What no session used shows up here after
              that.
            </p>
          ) : items.length === 0 ? (
            <p className="mt-7 max-w-[72ch] leading-[1.5] text-fg-2">
              Nothing has to go right now. Something shows up here when no session used it for some
              weeks, when it is there two times, or when it does not work any more.
            </p>
          ) : null}
          {GROUPS.map(({ lead, reason, title }) => {
            const group = canGo.filter((item) => item.reason === reason);
            return group.length > 0 ? (
              <section key={reason} aria-labelledby={reason} className="mt-8">
                <SectionTitle id={reason}>{title}</SectionTitle>
                <p className="m-0 mt-1 max-w-[72ch] text-[13px] leading-[1.5] text-fg-2">{lead}</p>
                <ul className="m-0 mt-2.5 list-none border-t border-line-strong p-0">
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
              </section>
            ) : null;
          })}
          {canGo.length > 0 ? (
            <div className="sticky bottom-0 z-10 mt-4 flex flex-wrap items-center gap-x-4 gap-y-2 border-t border-line bg-ground py-3">
              <Action
                main
                busy={change.isPending}
                disabled={ticked.length === 0}
                onClick={() => save('switch_off', ticked)}
              >
                {ticked.length > 0 ? `Switch off ${ticked.length}` : 'Switch off'}
              </Action>
              <span className="min-w-0 flex-1 text-[13px] leading-[1.45] text-fg-2">
                {ticked.length === 0
                  ? 'Tick what you no longer need.'
                  : 'It counts for new sessions. Those that are open now keep what they have.'}
              </span>
            </div>
          ) : null}
          {change.isError ? (
            <p role="alert" className="m-0 mt-2 text-[13px] text-err">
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

function Where({ item: { agent, kind, repository } }: { item: CodingSetupItem }) {
  return (
    <span className="mt-1 flex flex-wrap gap-1.5">
      <Chip>{KINDS[kind]}</Chip>
      {repository ? (
        <Chip>Only {repository.name}</Chip>
      ) : (
        <Chip tone="accent">Your whole setup</Chip>
      )}
      <Chip>{AGENT_NAMES[agent]}</Chip>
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
    <li className="flex items-start gap-3 border-b border-line py-3.5">
      <input
        type="checkbox"
        id={item.id}
        checked={isTicked}
        onChange={({ target }) => onTick(target.checked)}
        className="mt-1 h-[18px] w-[18px] shrink-0 accent-[var(--accent)]"
      />
      <div className="min-w-0 flex-1">
        <label htmlFor={item.id} className="block break-words font-bold leading-[1.4]">
          <Sentence>{name}</Sentence>
        </label>
        <Where item={item} />
        <p className="m-0 mt-1.5 max-w-[72ch] break-words leading-[1.5] text-fg-2">
          <Sentence>{item.says}</Sentence>
        </p>
        <details className="mt-1 max-w-[72ch] text-[13px] leading-[1.5]">
          <summary className="w-fit cursor-pointer font-semibold text-accent max-md:py-1.5">
            What Continua changes
          </summary>
          <p className="m-0 mt-1 break-words text-fg-2">
            <Sentence>{item.change ?? ''}</Sentence>
          </p>
        </details>
      </div>
      <button
        type="button"
        aria-label={`Keep ${name}`}
        aria-disabled={busy || undefined}
        className={`-mt-1.5 ${QUIET_ACTION}`}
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
    <section aria-labelledby="by-hand" className="mt-9">
      <SectionTitle id="by-hand">Only you can switch these off</SectionTitle>
      <ul className="m-0 mt-2.5 list-none border-t border-line-strong p-0">
        {[...ways].map(([way, group]) => (
          <li key={way} className="flex items-start gap-3 border-b border-line py-3">
            <div className="min-w-0 flex-1 leading-[1.5]">
              <Sentence>{way}</Sentence>
              <span className="mt-0.5 block font-mono text-[12.5px] text-fg-2 [overflow-wrap:anywhere]">
                {group.map(nameOf).sort().join(', ')}
              </span>
            </div>
            <button
              type="button"
              aria-label={`Keep ${plural(group.length, 'thing')}: ${way}`}
              aria-disabled={busy || undefined}
              className={`-mt-1.5 ${QUIET_ACTION}`}
              onClick={() => {
                if (!busy) onKeep(group.map(({ id }) => id));
              }}
            >
              Keep
            </button>
          </li>
        ))}
      </ul>
    </section>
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
    <section aria-label={title} className="mt-9">
      <SectionTitle>{title}</SectionTitle>
      <ul className="m-0 mt-2.5 list-none border-t border-line-strong p-0">
        {items.map((item) => (
          <li key={item.id} className="flex items-start gap-3 border-b border-line py-3">
            <div className="min-w-0 flex-1 leading-[1.5]">
              <span className="block break-words font-semibold">
                <Sentence>{nameOf(item)}</Sentence>
              </span>
              <span className="block break-words text-[13px] text-fg-2">
                <Sentence>{item.says}</Sentence>
              </span>
              <span className="block text-[13px] text-fg-3">
                {KINDS[item.kind]}, {item.repository?.name ?? 'your whole setup'},{' '}
                <DateTime relative value={item.at} />
              </span>
            </div>
            <button
              type="button"
              aria-label={`${action}: ${nameOf(item)}`}
              aria-disabled={busy || undefined}
              className={`-mt-1.5 ${QUIET_ACTION}`}
              onClick={() => {
                if (!busy) onUndo(item.id);
              }}
            >
              {action}
            </button>
          </li>
        ))}
      </ul>
    </section>
  ) : null;
}

const RESULTS: Record<CodingSetupRequest['action'], (count: number) => ReactNode> = {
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
  action: CodingSetupRequest['action'];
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
      className="sticky bottom-4 z-20 mt-6 w-fit max-w-full rounded-[10px] bg-tip px-4 py-2.5 text-tip-on shadow-lg focus-visible:!outline-none"
    >
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 font-semibold">
        <span>{worked.length > 0 ? RESULTS[action](worked.length) : 'Nothing is changed.'}</span>
        {changes.length > 0 ? (
          <button
            type="button"
            className="underline max-md:min-h-[40px]"
            onClick={() => {
              if (!busy) onUndo(changes);
            }}
          >
            Undo
          </button>
        ) : null}
        <button type="button" className="underline max-md:min-h-[40px]" onClick={onClose}>
          Close
        </button>
      </div>
      {failed.length > 0 ? (
        <ul className="m-0 mt-1.5 list-none space-y-1 p-0 text-[13px] leading-[1.45]">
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
