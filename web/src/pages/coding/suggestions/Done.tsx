import { useState, type ReactNode } from 'react';
import { useLocation } from 'react-router-dom';
import type { CodingEffect, CodingFinding, CodingSetupItem } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { Label, LoadError, QUIET_ACTION, Sentence, Waiting } from '../kit';
import { useCodingClaims, useCodingEffects, type useCodingFindings } from '../queries';
import { Answer, Fold } from '../simple';
import { useAllTime } from '../view';
import { plural } from '../words';
import { Repaired } from '../work/Repaired';
import { DecidedGroups, NotSeenAgain } from './Decided';
import { useDecidedGroups } from './decidedGroups';
import { Effects } from './Effects';
import { BELOW_BAR, Linked } from './parts';
import { TestChange } from './TestChange';
import { setupName, setupPlace, type SetupChange } from './useSetupChange';

function headlineOf(changes: readonly CodingEffect[]): string {
  const count = (...wanted: Array<CodingEffect['verdict']>) =>
    changes.filter(({ verdict }) => wanted.includes(verdict)).length;
  const better = count('better');
  const worse = count('worse', 'mixed');
  if (count('unknown') === changes.length)
    return 'Your sessions can’t say yet if your changes helped';
  if (better + worse === 0) return 'No change made a big difference so far';
  const looks = (number: number, how: string) =>
    `${number} of ${plural(changes.length, 'change')} ${number === 1 ? 'looks' : 'look'} ${how}`;
  const inPart = count('worse') === 0 ? 'worse in part' : 'worse';
  if (better === 0) return looks(worse, inPart);
  return `${looks(better, 'better')}${worse > 0 ? `, and ${worse} ${inPart}` : ''}`;
}

/** What came of the changes, and the way to take each decision back. */
export function Done({
  findingsQuery,
  setup,
}: {
  findingsQuery: ReturnType<typeof useCodingFindings>;
  setup: SetupChange;
}) {
  const scope = useAllTime();
  const effects = useCodingEffects(scope);
  const claimsQuery = useCodingClaims(scope, true);
  const decided = [findingsQuery, claimsQuery, setup.cleanUp];
  const failed = decided.filter(({ data, isError }) => isError && !data);
  const findings = findingsQuery.data?.findings ?? [];
  const changes = effects.data?.changes ?? [];
  return (
    <>
      {!effects.data ? (
        effects.isError ? (
          <LoadError
            title="Could not compare your sessions."
            error={effects.error}
            onRetry={() => void effects.refetch()}
          />
        ) : (
          <Waiting className="h-[360px]" />
        )
      ) : changes.length === 0 ? (
        <Answer more="One shows up here when you take a suggestion, switch something off, or use another main model or a new skill, and when an agent changes your CLAUDE.md or AGENTS.md. What you change in an editor yourself is not in the sessions, so it is not here.">
          Continua knows of no change yet
        </Answer>
      ) : (
        <>
          <Answer
            more={effects.data.advice ? <Sentence>{effects.data.advice}</Sentence> : undefined}
          >
            {headlineOf(changes)}
          </Answer>
          <Effects changes={changes} />
        </>
      )}
      <Repaired />
      <NotSeenAgain findings={findings} />
      {failed[0]?.error ? (
        <LoadError
          title="Could not load all that you decided."
          error={failed[0].error}
          onRetry={() => failed.forEach((query) => void query.refetch())}
        />
      ) : null}
      {decided.some(({ isPending }) => isPending) ? (
        <Waiting className="h-[42px]" />
      ) : (
        <TakeBack findings={findings} setup={setup} />
      )}
    </>
  );
}

function TakeBack({
  findings,
  setup: { cleanUp, save },
}: {
  findings: readonly CodingFinding[];
  setup: SetupChange;
}) {
  const items = cleanUp.data?.done ?? [];
  const groups = useDecidedGroups(
    findings,
    items.flatMap(({ answers = [], state }) => (state === 'off' ? answers : []))
  );
  const { hash } = useLocation();
  const added = items.filter(({ kind }) => kind === 'advice');
  const found = added.find(({ id }) => `#${id}` === hash)?.id;
  // It stays after an undo, so that what is open does not close.
  const [linked, setLinked] = useState(found);
  if (found && found !== linked) setLinked(found);
  const off = items.filter(
    (item) => item.state === 'off' && item.kind !== 'advice' && !isShared(item)
  );
  const shared = items.filter((item) => item.state === 'off' && isShared(item));
  const kept = items.filter(({ state }) => state === 'kept');
  if (groups.length + items.length === 0) return null;
  const bringBack = (id: string) => save('bring_back', [id]);
  return (
    <Fold
      isPlain
      // A link can be known only after the list is there.
      key={linked}
      isOpen={linked !== undefined}
      title="What you decided"
      note="Take something back, or bring it back"
    >
      <div className="space-y-5">
        <Items action="Undo" items={added} title="Added to your instructions" onUndo={bringBack}>
          {(item) => (
            <Linked isHere={item.id === linked}>
              <TestChange isLinked={item.id === linked} item={item} />
            </Linked>
          )}
        </Items>
        <Items action="Undo" items={shared} title="Shared between your agents" onUndo={bringBack} />
        <Items action="Bring back" items={off} title="Switched off" onUndo={bringBack} />
        <Items action="Suggest it again" items={kept} title="You keep these" onUndo={bringBack} />
        <DecidedGroups groups={groups} />
      </div>
    </Fold>
  );
}

const isShared = ({ kind }: CodingSetupItem) => kind === 'shared_rules' || kind === 'shared_skills';

function Items({
  action,
  children,
  items,
  onUndo,
  title,
}: {
  action: string;
  /** What stands below each of them. */
  children?: (item: CodingSetupItem) => ReactNode;
  items: readonly CodingSetupItem[];
  onUndo: (id: string) => void;
  title: string;
}) {
  return items.length > 0 ? (
    <section aria-label={title}>
      <Label as="h3">{title}</Label>
      <ul className="m-0 mt-1.5 list-none p-0">
        {items.map((item) => (
          <li
            key={item.id}
            className={`flex flex-wrap items-start gap-x-4 gap-y-0.5 border-t border-line py-2 ${BELOW_BAR}`}
          >
            <div className="min-w-0 flex-[1_1_280px] leading-[1.45]">
              <span className="block font-medium [overflow-wrap:anywhere]">
                <Sentence>{setupName(item)}</Sentence>
              </span>
              <span className="block max-w-[76ch] break-words text-fg-2">
                <Sentence>{item.says}</Sentence>
              </span>
              <span className="block text-xs text-fg-3">
                {setupPlace(item)} · <DateTime relative value={item.at} />
              </span>
              {children?.(item)}
            </div>
            <button
              type="button"
              aria-label={`${action}: ${setupName(item)}`}
              className={`-mx-2 ${QUIET_ACTION}`}
              onClick={() => onUndo(item.id)}
            >
              {action}
            </button>
          </li>
        ))}
      </ul>
    </section>
  ) : null;
}
