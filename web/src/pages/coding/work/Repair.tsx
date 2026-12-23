/** The repair of skills by an agent: the button, what the agent does, and the yes of the person. */

import { useEffect, useState, type ReactNode } from 'react';
import type { CodingRepair, CodingRepairRequest } from '../../../api/coding';
import { Action, QUIET_ACTION } from '../kit';
import { useChangeRepair, useCodingRepair, useCodingRepairs, useStartRepair } from '../queries';
import { AGENT_NAMES, plural } from '../words';
import { FileChanges } from './FileChanges';
import { useNotice } from './notice';

type RepairKind = CodingRepairRequest['kind'];
const KINDS: readonly string[] = [
  'gone',
  'command_fails',
  'no_description',
] satisfies readonly RepairKind[];

/** Can an agent do this one here? The others need more than the files of the skill. */
export const canRepair = (kind: string): kind is RepairKind => KINDS.includes(kind);

/** What goes on with these skills now. A repair that the person has decided about is over. */
export function useRepairOf(skills: readonly string[]): CodingRepair | undefined {
  const newest = useCodingRepairs().data?.repairs.find((repair) =>
    repair.skills.some((skill) => skills.includes(skill))
  );
  return newest && ['working', 'ready', 'failed'].includes(newest.state) ? newest : undefined;
}

export function RepairButton({
  kind,
  label,
  main = false,
  skills,
  what,
}: {
  kind: RepairKind;
  label: string;
  main?: boolean;
  skills: readonly string[];
  what?: string;
}) {
  const start = useStartRepair();
  return (
    <>
      <Action
        busy={start.isPending}
        main={main}
        onClick={() => start.mutate({ kind, skills: [...skills] })}
      >
        {label}
        {what ? <span className="sr-only">: {what}</span> : null}
      </Action>
      {start.isError ? (
        <p role="alert" className="m-0 basis-full text-xs text-err">
          {start.error.message}
        </p>
      ) : null}
    </>
  );
}

const BOX = 'mt-3 rounded-[8px] border border-line bg-soft px-3 py-3 leading-[1.5]';
const BUTTONS = 'mt-3 flex flex-wrap items-center gap-2';

/** From the start of the agent to the yes or no of the person. */
export function RepairPanel({ children, repair }: { children?: ReactNode; repair: CodingRepair }) {
  const { state } = repair;
  if (state === 'working') return <Working repair={repair} />;
  if (state === 'ready') return <Ready repair={repair} />;
  return (
    <div className={BOX} role="status">
      <p className="m-0 font-medium">
        {repair.problem ?? `${AGENT_NAMES[repair.agent]} changed nothing.`}
      </p>
      {repair.says ? (
        <p className="m-0 mt-1 max-w-[76ch] whitespace-pre-line text-fg-2 [overflow-wrap:anywhere]">
          {repair.says}
        </p>
      ) : null}
      <div className={BUTTONS}>
        <RepairButton kind={repair.kind} label="Try again" skills={repair.skills} />
        {children}
      </div>
    </div>
  );
}

function Working({ repair }: { repair: CodingRepair }) {
  const { agent, id, skills, started_at } = repair;
  const change = useChangeRepair(id);
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  const seconds = Math.max(0, Math.round((now - Date.parse(started_at)) / 1000));
  return (
    <div className={`${BOX} flex flex-wrap items-center gap-x-3 gap-y-2`}>
      <span
        aria-hidden="true"
        className="h-3.5 w-3.5 animate-spin rounded-full border-2 border-line-strong border-t-fg motion-reduce:animate-none"
      />
      <span role="status">
        {AGENT_NAMES[agent]} works on {skills.length === 1 ? 'it' : `${skills.length} skills`}
      </span>
      <span className="tabular-nums text-fg-3">
        {Math.floor(seconds / 60)}:{String(seconds % 60).padStart(2, '0')}
      </span>
      <span className="ml-auto">
        <Action busy={change.isPending} onClick={() => change.mutate({ action: 'stop' })}>
          Stop
        </Action>
      </span>
      {change.isError ? (
        <p role="alert" className="m-0 basis-full text-xs text-err">
          {change.error.message}
        </p>
      ) : null}
    </div>
  );
}

function Ready({ repair }: { repair: CodingRepair }) {
  const { agent, id, says } = repair;
  const { data } = useCodingRepair(id, true);
  const change = useChangeRepair(id);
  const notify = useNotice();
  const [left, setLeft] = useState<readonly string[]>([]);
  const files = data?.files ?? [];
  const skills = [...new Set(files.map(({ skill }) => skill))];
  const chosen = skills.filter((skill) => !left.includes(skill));
  return (
    <div className={BOX}>
      <p role="status" className="m-0 font-medium">
        {AGENT_NAMES[agent]} is done. Nothing is changed before you save it.
      </p>
      {says ? (
        <p className="m-0 mt-1 max-w-[76ch] whitespace-pre-line text-fg-2 [overflow-wrap:anywhere]">
          {says}
        </p>
      ) : null}
      <FileChanges
        files={files}
        left={left}
        onLeave={
          skills.length > 1
            ? (skill) =>
                setLeft(
                  left.includes(skill) ? left.filter((name) => name !== skill) : [...left, skill]
                )
            : undefined
        }
      />
      <div className={BUTTONS}>
        <Action
          main
          busy={change.isPending || chosen.length === 0}
          onClick={() =>
            change.mutate(
              {
                action: 'save',
                ...(chosen.length < skills.length ? { skills: chosen } : {}),
              },
              { onSuccess: () => notify({ text: 'Saved. New sessions use it.', repair: id }) }
            )
          }
        >
          {skills.length > 1 ? `Save ${plural(chosen.length, 'repair')}` : 'Save the repair'}
        </Action>
        <button
          type="button"
          className={QUIET_ACTION}
          onClick={() => change.mutate({ action: 'discard' })}
        >
          Discard
        </button>
      </div>
      {change.isError ? (
        <p role="alert" className="m-0 mt-2 text-xs text-err">
          {change.error.message}
        </p>
      ) : null}
    </div>
  );
}
