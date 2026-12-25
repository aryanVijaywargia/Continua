/** The work of an agent, such as the repair of skills: the button, what the agent does, and the yes of the person. */

import { useEffect, useState, type ReactNode } from 'react';
import type { CodingRepair } from '../../../api/coding';
import { Action, QUIET_ACTION } from '../kit';
import { useChangeRepair, useCodingRepair, useRepairFiles, useStartRepair } from '../queries';
import { AGENT_NAMES, changedText, plural } from '../words';
import { ConnectLink } from './ConnectHelper';
import { FileChanges } from './FileChanges';
import { priceOf, useHelper } from './helper';
import type { RepairKind } from './repairs';
import { useNotice } from './useNotice';

export function RepairButton({
  claim,
  kind,
  label,
  main = false,
  onStarted,
  project,
  skills = [],
  what,
}: {
  /** What asks for a line, for that kind. The others have a project or skills. */
  claim?: string;
  kind: RepairKind;
  label: string;
  main?: boolean;
  onStarted?: () => void;
  /** Whose rules an agent compares, for that kind. */
  project?: string;
  skills?: readonly string[];
  what?: string;
}) {
  const start = useStartRepair();
  return (
    <>
      <Action
        busy={start.isPending}
        main={main}
        onClick={() =>
          start.mutate(
            claim ? { kind, claim } : project ? { kind, project } : { kind, skills: [...skills] },
            { onSuccess: onStarted }
          )
        }
      >
        {start.isPending ? 'Starting…' : label}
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

/** Which files the agent will work on, before the person starts it for several skills. */
export function RepairPreview({
  kind,
  onClose,
  skills,
}: {
  kind: RepairKind;
  onClose: () => void;
  skills: readonly string[];
}) {
  const { helper, name } = useHelper();
  const { data, error, refetch } = useRepairFiles(skills);
  const close = (
    <button type="button" className={QUIET_ACTION} onClick={onClose}>
      Cancel
    </button>
  );
  if (!data) {
    return (
      <div className={BOX} role={error ? 'alert' : 'status'}>
        {error ? error.message : 'Looking for the files…'}
        <div className={BUTTONS}>
          {error ? <Action onClick={() => void refetch()}>Try again</Action> : null}
          {close}
        </div>
      </div>
    );
  }
  const { files, linked } = data;
  return (
    <div className={BOX}>
      <p role="status" className="m-0 font-medium">
        {files.length === 0
          ? linked.length > 0
            ? 'Continua can’t repair these. Copy the prompt for your agent.'
            : 'There is nothing to repair any more.'
          : `${name} will work on a copy of ${files.length === 1 ? 'this file' : `these ${files.length} files`}.`}
      </p>
      {files.length > 0 ? (
        <ul className="m-0 mt-2 max-h-[280px] list-none overflow-y-auto rounded-[8px] border border-line bg-panel px-3 py-2 font-mono text-xs leading-[1.7] text-fg-2">
          {files.map(({ path }) => (
            <li key={path} className="[overflow-wrap:anywhere]">
              {path}
            </li>
          ))}
        </ul>
      ) : null}
      {linked.length > 0 ? (
        <p className="m-0 mt-2 max-w-[76ch] text-fg-2">
          Continua leaves out {linked.join(', ')}, because the file is a link to a place outside its
          project.
        </p>
      ) : null}
      <NotInGit files={files} />
      {helper && files.length > 0 ? (
        <p className="m-0 mt-2 max-w-[76ch] text-fg-2">
          You see each change before it is saved. {priceOf(helper)}
        </p>
      ) : null}
      <div className={BUTTONS}>
        {files.length > 0 ? <RepairButton main kind={kind} label="Start" skills={skills} /> : null}
        {close}
      </div>
    </div>
  );
}

type InGit = ReadonlyArray<{ in_git?: boolean }>;

/** Git brings a text back that it has. For the others, there is only the undo of Continua. */
function notInGit(files: InGit, whose: 'these' | 'its'): string | undefined {
  const known = files.filter(({ in_git }) => in_git !== undefined).length;
  const count = files.filter(({ in_git }) => in_git === false).length;
  if (count === 0) return undefined;
  const which =
    count < known
      ? `${count} of ${whose} ${known} files`
      : count === 1
        ? 'the file'
        : `${whose} files`;
  return `Git does not have the present text of ${which}. Only Undo in Continua brings it back.`;
}

function NotInGit({ files }: { files: InGit }) {
  const text = notInGit(files, 'these');
  return text ? <p className="m-0 mt-2 max-w-[76ch] text-fg-2">{text}</p> : null;
}

/** The same for one skill, inside the text below its button. */
export function SkillNotInGit({ name }: { name: string }) {
  const { data, isError } = useRepairFiles([name]);
  if (data) {
    const text = notInGit(data.files, 'its');
    return text ? ` ${text}` : null;
  }
  // The button is there before the answer, so a missing line must not look like good news.
  return isError
    ? ' Continua could not find out if Git has the present text of the file.'
    : ' Looking at the file…';
}

/** From the start of the agent to the yes or no of the person. */
export function RepairPanel({
  canRetry = true,
  children,
  repair,
}: {
  /** False when there is nothing to do for the agent any more. */
  canRetry?: boolean;
  children?: ReactNode;
  repair: CodingRepair;
}) {
  const { helper, isReady } = useHelper();
  const { state } = repair;
  if (state === 'working') return <Working repair={repair} />;
  if (state === 'ready') return <Ready repair={repair} />;
  return (
    <div className={BOX} role="status">
      <p className="m-0 font-medium">
        {repair.problem ??
          `${AGENT_NAMES[repair.agent]} ${repair.claim ? 'wrote nothing' : repair.project ? 'gave no answer' : 'changed nothing'}.`}
      </p>
      {repair.says ? (
        <p className="m-0 mt-1 max-w-[76ch] whitespace-pre-line text-fg-2 [overflow-wrap:anywhere]">
          {repair.says}
        </p>
      ) : null}
      <div className={BUTTONS}>
        {canRetry && isReady ? (
          <RepairButton
            claim={repair.claim}
            kind={repair.kind}
            label="Try again"
            project={repair.project}
            skills={repair.skills}
          />
        ) : null}
        {children}
        {canRetry && helper && !isReady ? <ConnectLink helper={helper} /> : null}
      </div>
      {canRetry && isReady && helper ? (
        <p className="m-0 mt-2 max-w-[76ch] text-xs text-fg-3">{priceOf(helper)}</p>
      ) : null}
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
        {AGENT_NAMES[agent]} works on {skills.length > 1 ? `${skills.length} skills` : 'it'}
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
  const { agent, id, kind, says } = repair;
  const isNew = kind === 'new_skill';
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
        {AGENT_NAMES[agent]} is done.{' '}
        {isNew
          ? 'The skill is not in your project before you save it.'
          : 'Nothing is changed before you save it.'}
      </p>
      {says ? (
        <p className="m-0 mt-1 max-w-[76ch] whitespace-pre-line text-fg-2 [overflow-wrap:anywhere]">
          {says}
        </p>
      ) : null}
      {isNew ? (
        <p className="m-0 mt-1 max-w-[76ch] text-fg-2">
          Read it before you save it. Your agent will follow it, and nobody has tried it yet.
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
      <NotInGit files={files} />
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
              {
                onSuccess: ({ files: after }) =>
                  notify({
                    text:
                      (isNew
                        ? 'Saved. New sessions can use the skill.'
                        : 'Saved. New sessions use it.') +
                      changedText(
                        after.filter(({ saved }) => saved).map(({ path }) => ({ file: path }))
                      ),
                    repair: id,
                  }),
              }
            )
          }
        >
          {skills.length > 1
            ? `Save ${plural(chosen.length, 'repair')}`
            : isNew
              ? 'Save the skill'
              : 'Save the repair'}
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
