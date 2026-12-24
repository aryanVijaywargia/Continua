/** One folder with the skills of a project, for all agents. */

import { useState } from 'react';
import { Action, Card, CardHead, SECOND_ACTION, Segmented } from '../kit';
import { AGENT_NAMES, plural } from '../words';
import { FileChanges } from '../work/FileChanges';
import { Fold } from '../simple';
import { FileText, Group, Nothing, SaveDialog, TWO } from './parts';
import type { Agent, Skill, SetupProject } from './sample';
import { change, type ProjectState } from './store';

const SHARED = '.agents/skills';
const CLAUDE = '.claude/skills';

/** What is shared after it: the ticked ones, and those of two that the person picked. */
function sharedOf({ skills, twoSkills }: SetupProject, state: ProjectState) {
  const single = skills.filter(({ name, stays }) => !stays && !state.leftSkills.includes(name));
  const picked = twoSkills.filter(({ name }) => isAgent(state.skillPicks[name]));
  return { single, picked, names: [...single, ...picked].map(({ name }) => name).sort() };
}

const isAgent = (pick: Agent | 'keep' | undefined): pick is Agent =>
  pick !== undefined && pick !== 'keep';

function foldersAfter(project: SetupProject, state: ProjectState): string {
  const { names } = sharedOf(project, state);
  const left = project.skills.filter(({ name }) => !names.includes(name));
  const ownOf = (agent: Agent) => [
    ...left.filter(({ has }) => has === agent).map(({ name }) => name),
    ...project.twoSkills.filter(({ name }) => !names.includes(name)).map(({ name }) => name),
  ];
  const claude = [
    ...names.map((name) => ({ name, text: `${name}  → ${SHARED}/${name}` })),
    ...ownOf('claude_code').map((name) => ({ name, text: `${name}/` })),
  ].sort((a, b) => a.name.localeCompare(b.name));
  return [
    `${SHARED}/`,
    ...[...names, ...ownOf('codex')].sort().map((name) => `  ${name}/`),
    '',
    `${CLAUDE}/`,
    ...claude.map(({ text }) => `  ${text}`),
  ].join('\n');
}

export function Skills({
  onSaved,
  onUndo,
  project,
  state,
}: {
  onSaved: (count: number) => void;
  onUndo: () => void;
  project: SetupProject;
  state: ProjectState;
}) {
  const [isAsking, setIsAsking] = useState(false);
  const { skills, twoSkills } = project;
  if (skills.length + twoSkills.length === 0) {
    return (
      <Nothing title="Nothing to share">
        This project has no skills of its own. When one agent gets a skill here, Continua can give
        it to the other one too.
      </Nothing>
    );
  }
  const { names, picked, single } = sharedOf(project, state);
  const canShare = skills.filter(({ stays }) => !stays);
  const stay = skills.filter(({ stays }) => stays);
  const folders = foldersAfter(project, state);
  const isSaved = state.areSkillsSaved;
  return (
    <div className={TWO}>
      <Card label="Which skills both agents get">
        {isSaved ? (
          <Group
            title={`Both agents share ${plural(names.length, 'skill')} now`}
            note="Each is there once. A change of the file counts for both agents."
          >
            {names.map((name) => (
              <li key={name} className="py-2 font-mono text-xs">
                {name}
              </li>
            ))}
          </Group>
        ) : (
          <Group
            title={`${canShare.length} skills that only one agent has`}
            note="Both agents use the same kind of file, so these work in both."
          >
            {canShare.map((skill) => (
              <SkillRow
                key={skill.name}
                skill={skill}
                isLeft={state.leftSkills.includes(skill.name)}
                onLeave={() =>
                  change(project.id, {
                    leftSkills: state.leftSkills.includes(skill.name)
                      ? state.leftSkills.filter((name) => name !== skill.name)
                      : [...state.leftSkills, skill.name],
                  })
                }
              />
            ))}
          </Group>
        )}
        {isSaved
          ? null
          : twoSkills.map(({ changed, name, text }) => (
              <Group key={name} title={`Both have ${name}, but with other steps`}>
                <li className="py-2">
                  <Segmented<Agent | 'keep'>
                    label={`Which ${name} both agents get`}
                    value={state.skillPicks[name] ?? 'keep'}
                    onChange={(pick) =>
                      change(project.id, { skillPicks: { ...state.skillPicks, [name]: pick } })
                    }
                    options={[
                      { value: 'keep', label: 'Keep both' },
                      { value: 'claude_code', label: 'Use Claude Code’s' },
                      { value: 'codex', label: 'Use Codex’s' },
                    ]}
                  />
                  <p className="m-0 mt-1.5 text-xs text-fg-3">
                    Claude Code’s was changed {changed.claude_code}, Codex’s {changed.codex}.
                  </p>
                  <div className="mt-2">
                    <Fold isPlain title="Show the difference" note="From Codex’s to Claude Code’s">
                      <FileChanges
                        files={[
                          {
                            path: `${name}/SKILL.md`,
                            skill: name,
                            saved: false,
                            before: text.codex,
                            after: text.claude_code,
                          },
                        ]}
                      />
                    </Fold>
                  </div>
                </li>
              </Group>
            ))}
        {stay.length > 0 ? (
          <Group
            title={`${stay.length} that stay with Claude Code`}
            note="They need something that Codex does not have, so Continua does not share them."
          >
            {stay.map(({ name, stays }) => (
              <li key={name} className="py-2.5 leading-[1.45]">
                <span className="font-medium">{name}</span>
                <span className="block max-w-[76ch] text-fg-2">{stays}</span>
              </li>
            ))}
          </Group>
        ) : null}
      </Card>
      <Card
        label="Folders"
        className="min-[1240px]:sticky min-[1240px]:top-[calc(var(--top)+12px)]"
      >
        <CardHead title={isSaved ? 'Your folders now' : 'Your folders after it'} />
        <p className="m-0 text-xs leading-[1.5] text-fg-3">
          Codex reads the first folder. Claude Code reads the second one, where an arrow is a link
          to the first.
        </p>
        <FileText label="Folders">{folders}</FileText>
        <div className="mt-3.5 flex flex-wrap items-center gap-x-3 gap-y-2">
          {isSaved ? (
            <button type="button" className={SECOND_ACTION} onClick={onUndo}>
              Undo
            </button>
          ) : (
            <>
              <Action main disabled={names.length === 0} onClick={() => setIsAsking(true)}>
                {names.length > 0 ? `Share ${plural(names.length, 'skill')}` : 'Share skills'}
              </Action>
              <span className="text-xs text-fg-3">
                {names.length > 0
                  ? 'You see the exact change before it is saved.'
                  : 'Tick a skill first.'}
              </span>
            </>
          )}
        </div>
      </Card>
      {isAsking ? (
        <SaveDialog
          title={`Share ${plural(names.length, 'skill')} in ${project.name}?`}
          action="Share"
          onClose={() => setIsAsking(false)}
          onSave={() => {
            setIsAsking(false);
            change(project.id, { areSkillsSaved: true });
            onSaved(names.length);
          }}
        >
          <ul className="m-0 list-disc space-y-1.5 pl-5 leading-[1.5]">
            {single.map(({ extra, has, name }) => (
              <li key={name}>
                <b className="font-medium text-fg">{name}</b>:{' '}
                {has === 'claude_code'
                  ? `moves to ${SHARED}, with a link in ${CLAUDE}.`
                  : `stays in ${SHARED}, and ${CLAUDE} gets a link to it.`}
                {extra
                  ? ` It also gets the file agents/openai.yaml, so that Codex never starts it by itself.`
                  : ''}
              </li>
            ))}
            {picked.map(({ name }) => {
              const pick = state.skillPicks[name] as Agent;
              const other: Agent = pick === 'codex' ? 'claude_code' : 'codex';
              return (
                <li key={name}>
                  <b className="font-medium text-fg">{name}</b>: both agents get the one of{' '}
                  {AGENT_NAMES[pick]}. Continua keeps the one of {AGENT_NAMES[other]}, so that Undo
                  brings it back.
                </li>
              );
            })}
          </ul>
          <p className="m-0 mt-3">The text of your skills does not change.</p>
        </SaveDialog>
      ) : null}
    </div>
  );
}

function SkillRow({
  isLeft,
  onLeave,
  skill: { extra, has, name },
}: {
  isLeft: boolean;
  onLeave: () => void;
  skill: Skill;
}) {
  return (
    <li>
      <label className="flex cursor-pointer gap-3 py-2.5">
        <input
          type="checkbox"
          checked={!isLeft}
          onChange={onLeave}
          className="mt-0.5 h-4 w-4 shrink-0 accent-[var(--accent)] max-md:h-6 max-md:w-6"
        />
        <span className="min-w-0 leading-[1.45]">
          <span className="font-medium">{name}</span>
          <span className="block max-w-[76ch] text-fg-2">
            Only {AGENT_NAMES[has]} has it. {extra}
          </span>
        </span>
      </label>
    </li>
  );
}
