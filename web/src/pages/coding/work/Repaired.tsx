import { useState } from 'react';
import type { CodingRepair } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { Action, QUIET_ACTION } from '../kit';
import { useChangeRepair, useCodingRepair, useCodingRepairs } from '../queries';
import { Fold } from '../simple';
import { plural } from '../words';
import { FileChanges } from './FileChanges';

/** What an agent repaired here, with the way back. */
export function Repaired() {
  const saved = (useCodingRepairs().data?.repairs ?? []).filter(({ state }) => state === 'saved');
  if (saved.length === 0) return null;
  return (
    <Fold isPlain title="Repaired here" note={plural(saved.length, 'repair')}>
      <ul className="m-0 list-none divide-y divide-line p-0">
        {saved.map((repair) => (
          <One key={repair.id} repair={repair} />
        ))}
      </ul>
    </Fold>
  );
}

function One({ repair: { decided_at, id, skills } }: { repair: CodingRepair }) {
  const [isOpen, setIsOpen] = useState(false);
  const { data } = useCodingRepair(id, isOpen);
  const change = useChangeRepair(id);
  return (
    <li className="py-2.5">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <span className="min-w-0 flex-[1_1_260px]">
          <span className="block font-mono text-[12.5px] [overflow-wrap:anywhere]">
            {skills.length > 3
              ? `${skills.slice(0, 2).join(', ')} and ${skills.length - 2} more`
              : skills.join(', ')}
          </span>
          <span className="block text-xs text-fg-3">
            Saved <DateTime relative value={decided_at} />
          </span>
        </span>
        <span className="flex gap-2">
          <button
            type="button"
            aria-expanded={isOpen}
            className={QUIET_ACTION}
            onClick={() => setIsOpen(!isOpen)}
          >
            {isOpen ? 'Hide the change' : 'See the change'}
          </button>
          <Action busy={change.isPending} onClick={() => change.mutate({ action: 'undo' })}>
            Undo
          </Action>
        </span>
      </div>
      {change.isError ? (
        <p role="alert" className="m-0 mt-2 text-xs text-err">
          {change.error.message}
        </p>
      ) : null}
      {isOpen && data ? <FileChanges files={data.files.filter(({ saved }) => saved)} /> : null}
    </li>
  );
}
