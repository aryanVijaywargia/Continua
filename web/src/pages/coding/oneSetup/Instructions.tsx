/** One file with the rules of a project, for all agents: who follows which rule, and the files after it. */

import { useEffect, useState, type ReactNode } from 'react';
import { Check } from 'lucide-react';
import { Action, Card, CardHead, SECOND_ACTION, Segmented, Sentence } from '../kit';
import { Fold } from '../simple';
import { AGENT_NAMES, plural } from '../words';
import { FileChanges } from '../work/FileChanges';
import {
  CLAUDE_FILE,
  filesAfter,
  filesNow,
  IMPORT,
  openPairs,
  pickOf,
  placeOf,
  rulesAfter,
  SHARED_FILE,
  type Files,
  type Place,
} from './files';
import { FileText, Group, SaveDialog, TWO } from './parts';
import { AGENTS, type Agent, type Pair, type Rule, type SetupProject } from './sample';
import { change, type ProjectState } from './store';

const COMPARE_MS = 1600;

/** For rules that somebody wrote into the wrong one of two files. */
const driftLabel = (moved: number) =>
  moved > 0 ? `Share ${plural(moved, 'rule')}` : 'Keep it as it is';

export function Instructions({
  onSaved,
  onSkills,
  onUndo,
  project,
  state,
}: {
  onSaved: () => void;
  /** Opens the next part, when there is something to share in it. */
  onSkills?: () => void;
  onUndo: () => void;
  project: SetupProject;
  state: ProjectState;
}) {
  const [isAsking, setIsAsking] = useState(false);
  const after = filesAfter(project, state);
  const open = openPairs(project, state);
  if (state.isSaved) {
    return (
      <div className={TWO}>
        <Card label="What is saved">
          <CardHead title="Both agents follow the same rules now" />
          <ul className="m-0 flex list-none flex-col gap-2.5 p-0 leading-[1.5] text-fg-2">
            <Point>
              Write each new rule into <b className="font-medium text-fg">{SHARED_FILE}</b>. Both
              agents read it at the start of a session. Sessions that are open now keep the old
              rules.
            </Point>
            <Point>
              Continua looks at the files from time to time. When a rule reaches only one agent
              again, you see it here and under Suggestions.
            </Point>
            <Point>Your files are in Git. Continua saved the change, but did not commit it.</Point>
          </ul>
          <div className="mt-4 flex flex-wrap gap-2">
            {onSkills ? (
              <Action main onClick={onSkills}>
                Next: share your skills
              </Action>
            ) : null}
            <button type="button" className={SECOND_ACTION} onClick={onUndo}>
              Undo
            </button>
          </div>
        </Card>
        <Preview files={after} title="Your files now" />
      </div>
    );
  }
  const compared = state.isCompared ? project.pairs : [];
  const inPair = new Set(compared.flatMap((pair) => AGENTS.map((agent) => pair[agent])));
  const single = project.rules.filter(({ id }) => !inPair.has(id));
  const onlyOf = (agent: Agent) =>
    single.filter(({ gets }) => gets.length === 1 && gets[0] === agent);
  const shared = single.filter(({ gets }) => gets.length === AGENTS.length);
  const contradict = compared.filter(({ kind }) => kind === 'contradict');
  const same = compared.filter(({ kind }) => kind === 'same');
  const moved = rulesAfter(project, state).filter(
    ({ place, rule }) => place === 'both' && rule.gets.length === 1
  ).length;
  const hasOwn = rulesAfter(project, state).some(({ place }) => place === 'claude_code');
  return (
    <div className={TWO}>
      <Card label="Who follows which rule">
        {project.pairs.length > 0 ? <Compare project={project} state={state} /> : null}
        {contradict.length > 0 ? (
          <Group title="These contradict each other" note="Pick the one that both agents follow.">
            {contradict.map((pair) => (
              <PairRow key={pair.id} pair={pair} project={project} state={state} />
            ))}
          </Group>
        ) : null}
        {AGENTS.map((agent) => {
          const rules = onlyOf(agent);
          return rules.length > 0 ? (
            <Group
              key={agent}
              title={`Only ${AGENT_NAMES[agent]} gets ${rules.length === 1 ? 'this' : `these ${rules.length}`} now`}
              note="Choose who follows each of them from now on."
            >
              {rules.map((rule) => (
                <RuleRow key={rule.id} project={project} rule={rule} state={state} />
              ))}
            </Group>
          ) : null;
        })}
        {same.length > 0 ? (
          <Group
            title="These say the same in other words"
            note="Only one of them stays, so you can pick the words."
          >
            {same.map((pair) => (
              <PairRow key={pair.id} pair={pair} project={project} state={state} />
            ))}
          </Group>
        ) : null}
        {shared.length > 0 ? (
          <div className="mt-3">
            <Fold isPlain title={`Both agents get ${plural(shared.length, 'rule')} already`}>
              <ul className="m-0 list-none space-y-1.5 p-0 pl-[22px] text-fg-2">
                {shared.map(({ id, text }) => (
                  <li key={id}>
                    <Sentence>{text}</Sentence>
                  </li>
                ))}
              </ul>
            </Fold>
          </div>
        ) : null}
      </Card>
      <Preview files={after} title="Your files after it">
        {open.length > 0 ? (
          <p className="m-0 mt-2.5 text-xs text-fg-3">
            {plural(open.length, 'rule')} {open.length === 1 ? 'is' : 'are'} missing here until you
            pick.
          </p>
        ) : null}
        {hasOwn || project.kind === 'drift' ? null : (
          <label className="mt-3 flex gap-2.5 leading-[1.45]">
            <input
              type="checkbox"
              checked={state.dropsClaudeFile}
              onChange={({ target }) => change(project.id, { dropsClaudeFile: target.checked })}
              className="mt-0.5 h-4 w-4 shrink-0 accent-[var(--accent)] max-md:h-6 max-md:w-6"
            />
            <span>
              Also remove {CLAUDE_FILE}
              <span className="block text-xs leading-[1.5] text-fg-3">
                Claude Code reads {SHARED_FILE} by itself from version 2.1.277 on. Keep the file if
                somebody in your team has an older version.
              </span>
            </span>
          </label>
        )}
        <div className="mt-3.5 flex flex-wrap items-center gap-x-3 gap-y-2">
          <Action
            main
            disabled={open.length > 0 || state.isComparing}
            onClick={() => setIsAsking(true)}
          >
            {project.kind === 'drift' ? driftLabel(moved) : 'Use one file'}
          </Action>
          <span className="text-xs text-fg-3">
            {open.length > 0
              ? `First pick ${open.length === 1 ? 'one of the two rules' : `for ${open.length} rules`} that contradict.`
              : 'You see the exact change before it is saved.'}
          </span>
        </div>
      </Preview>
      {isAsking ? (
        <SaveDialog
          title={`Save this change in ${project.name}?`}
          action="Save"
          onClose={() => setIsAsking(false)}
          onSave={() => {
            setIsAsking(false);
            change(project.id, { isSaved: true });
            onSaved();
          }}
        >
          {project.pairs.length > 0 && !state.isCompared ? (
            <p className="m-0 mb-1 max-w-[76ch] rounded-[8px] bg-warn-bg px-3 py-2 text-fg">
              Nobody looked yet if some rules contradict each other. You can go back and let Claude
              Code compare them first.
            </p>
          ) : null}
          <p className="m-0 max-w-[76ch]">
            {after.claude ? (
              <>
                {CLAUDE_FILE} loads the shared file with the line{' '}
                <Sentence>{`\`${IMPORT}\``}</Sentence>.{' '}
              </>
            ) : null}
            You can undo this at any time.
          </p>
          {changesOf(filesNow(project), after).map((file) => (
            // Each on its own, because a file that stands alone is open.
            <FileChanges key={file.path} files={[file]} />
          ))}
        </SaveDialog>
      ) : null}
    </div>
  );
}

const Point = ({ children }: { children: ReactNode }) => (
  <li className="flex gap-2.5">
    <Check aria-hidden="true" className="mt-[3px] h-3.5 w-3.5 shrink-0 text-ok" />
    <span className="max-w-[70ch]">{children}</span>
  </li>
);

const changesOf = (before: Files, after: Files) =>
  [
    { path: SHARED_FILE, before: before.shared, after: after.shared },
    { path: CLAUDE_FILE, before: before.claude, after: after.claude },
  ]
    .filter((file) => file.before !== file.after)
    .map((file) => ({ ...file, skill: '', saved: false, after: file.after ?? '' }));

/** Equal lines need no agent. What two rules mean, only somebody who reads them can say. */
function Compare({
  project: { id, pairs },
  state,
}: {
  project: SetupProject;
  state: ProjectState;
}) {
  const { isCompared, isComparing } = state;
  useEffect(() => {
    if (!isComparing) return;
    const timer = setTimeout(
      () => change(id, { isComparing: false, isCompared: true }),
      COMPARE_MS
    );
    return () => clearTimeout(timer);
  }, [id, isComparing]);
  const contradict = pairs.filter(({ kind }) => kind === 'contradict').length;
  return (
    <div className="mb-3.5 flex flex-wrap items-center gap-x-4 gap-y-2 rounded-[8px] bg-soft px-3 py-2.5">
      <p role="status" className="m-0 min-w-0 flex-[1_1_260px] leading-[1.45] text-fg-2">
        {isCompared
          ? `Claude Code compared the rules. ${contradict} contradict each other, and ${pairs.length - contradict} is there twice in other words.`
          : isComparing
            ? 'Claude Code reads both files…'
            : 'Some of these rules may contradict each other. Claude Code can read both files and tell you.'}
      </p>
      {isCompared ? null : (
        <Action busy={isComparing} onClick={() => change(id, { isComparing: true })}>
          {isComparing ? 'Comparing' : 'Let Claude Code compare them'}
        </Action>
      )}
      {isCompared || isComparing ? null : (
        <span className="basis-full text-xs text-fg-3">
          It changes nothing, and uses a small part of your plan’s limit.
        </span>
      )}
    </div>
  );
}

function RuleRow({
  project: { id },
  rule,
  state,
}: {
  project: SetupProject;
  rule: Rule;
  state: ProjectState;
}) {
  const [owner] = rule.gets;
  const place = placeOf(rule, state);
  return (
    <li className="flex flex-wrap items-center gap-x-4 gap-y-1.5 py-2.5">
      <div className="min-w-0 flex-[1_1_220px] leading-[1.45]">
        <Sentence>{rule.text}</Sentence>
        {rule.only || rule.note ? (
          <span className="block text-xs leading-[1.5] text-fg-3">{rule.only ?? rule.note}</span>
        ) : null}
      </div>
      <Segmented<Place>
        label={`Who follows: ${rule.text}`}
        value={place}
        onChange={(next) => change(id, { places: { ...state.places, [rule.id]: next } })}
        options={[
          { value: 'both', label: 'Both' },
          { value: owner, label: `Only ${AGENT_NAMES[owner]}` },
        ]}
      />
    </li>
  );
}

function PairRow({
  pair,
  project,
  state,
}: {
  pair: Pair;
  project: SetupProject;
  state: ProjectState;
}) {
  const picked = pickOf(pair, state);
  return (
    <li className="py-2.5">
      <fieldset className="m-0 min-w-0 border-0 p-0">
        <legend className="p-0 text-xs font-medium text-fg-3">{pair.about}</legend>
        <div className="mt-1.5 grid gap-1.5 md:grid-cols-2">
          {AGENTS.map((agent) => (
            <label
              key={agent}
              className={`flex cursor-pointer gap-2.5 rounded-[8px] border px-3 py-2 leading-[1.45] ${
                picked === agent ? 'border-fg-3 bg-sel' : 'border-line hover:bg-hover'
              }`}
            >
              <input
                type="radio"
                name={`${project.id}-${pair.id}`}
                checked={picked === agent}
                onChange={() => change(project.id, { picks: { ...state.picks, [pair.id]: agent } })}
                className="mt-0.5 h-4 w-4 shrink-0 accent-[var(--accent)]"
              />
              <span className="min-w-0">
                <Sentence>
                  {project.rules.find(({ id }) => id === pair[agent])?.text ?? ''}
                </Sentence>
                <span className="block text-xs text-fg-3">{AGENT_NAMES[agent]} has this one</span>
              </span>
            </label>
          ))}
        </div>
      </fieldset>
    </li>
  );
}

function Preview({
  children,
  files,
  title,
}: {
  children?: ReactNode;
  files: Files;
  title: string;
}) {
  const [shown, setShown] = useState<'shared' | 'claude'>('shared');
  const text = files[shown];
  return (
    <Card label={title} className="min-[1240px]:sticky min-[1240px]:top-[calc(var(--top)+12px)]">
      <CardHead title={title}>
        <Segmented
          label="File"
          value={shown}
          onChange={setShown}
          options={[
            { value: 'shared', label: SHARED_FILE },
            { value: 'claude', label: CLAUDE_FILE },
          ]}
        />
      </CardHead>
      <p className="m-0 text-xs leading-[1.5] text-fg-3">
        {shown === 'shared'
          ? 'Both agents read this file.'
          : text === undefined
            ? `This file is gone. Claude Code reads ${SHARED_FILE} by itself.`
            : `Only Claude Code reads this file. The first line loads ${SHARED_FILE}.`}
      </p>
      {text === undefined ? null : (
        <FileText label={shown === 'shared' ? SHARED_FILE : CLAUDE_FILE}>{text.trimEnd()}</FileText>
      )}
      {shown === 'shared' && text?.includes('## Only for Codex') ? (
        <p className="m-0 mt-2 text-xs leading-[1.5] text-fg-3">
          Codex has no file of its own beside this one. So Claude Code sees the last part too, with
          a heading that says it is only for Codex.
        </p>
      ) : null}
      {children}
    </Card>
  );
}
