/** Which agents of a project have which of its skills, and links that give a skill to all of them. */

import { useState } from 'react';
import type { CodingSharedSetup, CodingSharedSkill, CodingSharedSkills } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { Action, Card, CardHead, Code, QUIET_ACTION, Segmented } from '../kit';
import { fullName } from '../projectLook';
import { useChangeSharedSetup } from '../queries';
import { Fold } from '../simple';
import { AGENT_NAMES, LIST, plural } from '../words';
import { FileChanges } from '../work/FileChanges';
import { SetupButton } from '../work/SetupButton';
import { useNotice } from '../work/useNotice';
import { FileText, Group, SaveDialog, TWO, Warnings } from './parts';
import { agentWords, folderOf } from './useOpenSetups';

const CLAUDE = AGENT_NAMES.claude_code;
const CLAUDE_FOLDER = '.claude/skills';
const SHARED_FOLDER = '.agents/skills';
const CODEX_FOLDER = '.codex/skills';

type Pick = 'claude' | 'shared';

const BECAUSE: Record<NonNullable<CodingSharedSkill['because']>, string> = {
  commands: `${CLAUDE} runs commands in its text before it reads it. Another agent would only see the commands.`,
  guard:
    'It has hooks or forbids some tools. Another agent does not know these rules, so the skill would run there without this protection.',
  subagent: `It runs in a subagent of ${CLAUDE}.`,
  arguments: `${CLAUDE} fills in a part of its text. Another agent would see the empty places.`,
  head: 'It has no name or no description at the start of its SKILL.md, and Codex needs both.',
  only_user:
    'Only you may start it, but its files do not say that in a way that all your agents understand. One of them could start it by itself.',
  taken: 'The folder of the skills for the other side has something else with this name.',
  same_name: 'Another skill of this project calls itself the same.',
  link: 'A link leads out of this project, or nowhere.',
  by_hand:
    'Each side has another one, and neither can go: Continua could not bring it back, or a link in the other one leads to it. A picture, a link, a key or very many files can be the reason.',
  off: 'The settings of one of your agents switch it off, forbid it, or ask you before it starts. Another agent would not know that.',
  in_codex: `Codex has its own skill with this name in ${CODEX_FOLDER}. With this one too, it would list the name twice. When only one of them is left, Continua can share it.`,
  codex_folder: `It is in ${CODEX_FOLDER}, which only Codex reads. If all your agents should have it, move its folder to ${SHARED_FOLDER} first.`,
  in_home:
    'Codex already has a skill with this name for all your projects. With this one too, it would list the name twice.',
};

/** Who has it now. OpenCode reads the first two folders, and only Codex the last one. */
function hasIt(
  { in_claude, in_codex, in_shared }: CodingSharedSkill,
  { agents }: CodingSharedSetup
) {
  const have = agents.filter(({ agent }) =>
    agent === 'claude_code'
      ? in_claude
      : in_shared || (agent === 'opencode' && in_claude) || (agent === 'codex' && in_codex)
  );
  return have.length === agents.length
    ? 'All your agents have it.'
    : `Only ${LIST.format(have.map(({ agent }) => AGENT_NAMES[agent]))} can use it.`;
}

export function Skills({
  setup,
  skills,
}: {
  setup: CodingSharedSetup;
  skills: CodingSharedSkills;
}) {
  const words = agentWords(setup);
  const [ticks, setTicks] = useState<Readonly<Record<string, boolean>>>({});
  const [picks, setPicks] = useState<Readonly<Record<string, Pick | undefined>>>({});
  const of = (...states: Array<CodingSharedSkill['state']>) =>
    skills.items.filter(({ state }) => states.includes(state));
  const isTicked = ({ is_left, name }: CodingSharedSkill) => ticks[name] ?? !is_left;
  const single = of('alone', 'copied');
  const two = of('differs');
  const stay = of('stays');
  const shared = of('shared');
  const chosen = [...single.filter(isTicked), ...two.filter(({ name }) => picks[name])];
  return (
    <div className={single.length + two.length > 0 ? TWO : undefined}>
      <Card label="Who has which skill">
        <Group
          all={single}
          title={
            of('copied').length === 0
              ? `${plural(single.length, 'skill')} that not all your agents have`
              : `${plural(single.length, 'skill')} that not all your agents share`
          }
          note="Your agents use the same kind of file for a skill, so these work for all of them."
        >
          {(skill) => (
            <SkillRow
              key={skill.name}
              isTicked={isTicked(skill)}
              onTick={() => setTicks({ ...ticks, [skill.name]: !isTicked(skill) })}
              setup={setup}
              skill={skill}
            />
          )}
        </Group>
        <Group
          all={two}
          title={
            two.length === 1
              ? 'One skill is not the same on both sides'
              : `${two.length} skills are not the same on both sides`
          }
          note="Pick the one that all your agents use from now on, or keep both."
        >
          {(skill) => (
            <TwoSkills
              key={skill.name}
              onPick={(pick) => setPicks({ ...picks, [skill.name]: pick })}
              others={words.isOne ? words.others : 'the others'}
              pick={picks[skill.name]}
              skill={skill}
            />
          )}
        </Group>
        <Group all={stay} title={`${plural(stay.length, 'skill')} that Continua does not share`}>
          {(skill) => (
            <li key={skill.name} className="py-2.5 leading-[1.45]">
              <span className="font-medium [overflow-wrap:anywhere]">{skill.name}</span>
              <span className="block max-w-[76ch] text-fg-2">
                {skill.because && ['by_hand', 'in_codex', 'in_home'].includes(skill.because)
                  ? null
                  : hasIt(skill, setup)}{' '}
                {skill.because ? BECAUSE[skill.because] : null}
              </span>
            </li>
          )}
        </Group>
        {shared.length > 0 ? (
          <div className="mt-3 first:mt-0">
            <Fold
              isPlain
              title={`${words.all} agents have ${plural(shared.length, 'skill')} already`}
            >
              <ul className="m-0 list-none space-y-1.5 p-0 pl-[22px] text-fg-2">
                {shared.map(({ name }) => (
                  <li key={name} className="[overflow-wrap:anywhere]">
                    {name}
                  </li>
                ))}
              </ul>
            </Fold>
          </div>
        ) : null}
        <UndoLinks setup={setup} className="mt-4 border-t border-line pt-3" />
      </Card>
      {single.length + two.length > 0 ? (
        <LinksAfter
          chosen={chosen}
          onSaved={() => {
            setTicks({});
            setPicks({});
          }}
          picks={picks}
          setup={setup}
          skills={skills}
        />
      ) : null}
    </div>
  );
}

function SkillRow({
  isTicked,
  onTick,
  setup,
  skill,
}: {
  isTicked: boolean;
  onTick: () => void;
  setup: CodingSharedSetup;
  skill: CodingSharedSkill;
}) {
  const { adds_policy, description, name, state } = skill;
  return (
    <li>
      <label className="flex cursor-pointer gap-3 py-2.5">
        <input
          type="checkbox"
          checked={isTicked}
          onChange={onTick}
          className="mt-0.5 h-4 w-4 shrink-0 accent-[var(--accent)] max-md:h-6 max-md:w-6"
        />
        <span className="min-w-0 leading-[1.45]">
          <span className="font-medium [overflow-wrap:anywhere]">{name}</span>
          <span className="block max-w-[76ch] text-fg-2">
            {state === 'copied'
              ? 'The same files are there two times. A change of one does not reach the other.'
              : hasIt(skill, setup)}
            {adds_policy
              ? ' It gets one more file, agents/openai.yaml, so that Codex never starts it by itself either.'
              : ''}
          </span>
          {description ? (
            <span className="line-clamp-2 max-w-[76ch] text-xs leading-[1.5] text-fg-3">
              {description}
            </span>
          ) : null}
        </span>
      </label>
    </li>
  );
}

/** Two skills with one name. Only a person can tell which one is right. */
function TwoSkills({
  onPick,
  others,
  pick,
  skill: { name, texts },
}: {
  onPick: (pick: Pick | undefined) => void;
  others: string;
  pick: Pick | undefined;
  skill: CodingSharedSkill;
}) {
  if (!texts) return null;
  const { can_take_claude, can_take_shared, claude, shared } = texts;
  return (
    <li className="py-2.5">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
        <span className="min-w-0 flex-[1_1_120px] font-medium [overflow-wrap:anywhere]">
          {name}
        </span>
        <Segmented<Pick | 'keep'>
          label={`Which ${name} all agents use`}
          value={pick ?? 'keep'}
          onChange={(value) => onPick(value === 'keep' ? undefined : value)}
          options={[
            { value: 'keep', label: 'Keep both' },
            ...(can_take_claude
              ? [{ value: 'claude' as const, label: `The one of ${CLAUDE}` }]
              : []),
            ...(can_take_shared
              ? [{ value: 'shared' as const, label: `The one of ${others}` }]
              : []),
          ]}
        />
      </div>
      {can_take_claude && can_take_shared ? null : (
        <p className="m-0 mt-1.5 max-w-[76ch] text-xs leading-[1.5] text-fg-3">
          The one of {can_take_claude ? CLAUDE : others} can’t go. Continua could not bring it back,
          or a link in the other one leads to it. A picture, a link, a key or very many files in it
          can be the reason.
        </p>
      )}
      <div className="mt-2">
        {claude === shared ? (
          <p className="m-0 text-xs text-fg-3">
            Both have the same SKILL.md. Other files of the folder are not the same.
          </p>
        ) : (
          <Fold isPlain title="Show the difference" note={`From ${others} to ${CLAUDE}`}>
            <FileChanges
              files={[
                {
                  path: `${name}/SKILL.md`,
                  skill: name,
                  saved: false,
                  before: shared,
                  after: claude,
                },
              ]}
            />
          </Fold>
        )}
      </div>
    </li>
  );
}

/** The folder of the others says so already. */
const addsPolicy = ({ adds_policy }: CodingSharedSkill, to: string) =>
  adds_policy && to.startsWith(CLAUDE_FOLDER);

/** Where a link comes, and to which folder it leads. */
function linkOf({ in_claude, in_shared, name, state }: CodingSharedSkill, pick: Pick | undefined) {
  if (!in_claude && !in_shared) {
    return { from: `${CLAUDE_FOLDER}/${name}`, to: `${CODEX_FOLDER}/${name}` };
  }
  const isShared = state === 'differs' ? pick === 'shared' : in_shared;
  const [from, to] = isShared ? [CLAUDE_FOLDER, SHARED_FOLDER] : [SHARED_FOLDER, CLAUDE_FOLDER];
  return { from: `${from}/${name}`, to: `${to}/${name}` };
}

/** What comes into the folders, and the button that saves it. */
function LinksAfter({
  chosen,
  onSaved,
  picks,
  setup,
  skills,
}: {
  chosen: readonly CodingSharedSkill[];
  onSaved: () => void;
  picks: Readonly<Record<string, Pick | undefined>>;
  setup: CodingSharedSetup;
  skills: CodingSharedSkills;
}) {
  const change = useChangeSharedSetup(setup.repository.id);
  const notify = useNotice();
  const [isAsking, setIsAsking] = useState(false);
  const problem = change.error?.message ?? (change.data?.done ? undefined : change.data?.problem);
  const links = chosen.map((skill) => ({ skill, ...linkOf(skill, picks[skill.name]) }));
  const gone = links.filter(({ skill }) => skill.in_claude && skill.in_shared);
  const open = skills.items.filter(
    ({ is_left, state }) => !is_left && ['alone', 'copied', 'differs'].includes(state)
  );
  const ignored = (path: string) =>
    skills.ignored_by_git?.find((folder) => path.startsWith(`${folder}/`));
  const nowhere = links.filter(({ from, to }) => !ignored(from) && ignored(to));
  const warnings = [
    ...(setup.agents.some(({ agent }) => agent === 'antigravity') &&
    links.some(({ from }) => from.startsWith(SHARED_FOLDER))
      ? [
          'Antigravity may not see a skill that is a link. Somebody reported that, and Google has not confirmed it. Look in Antigravity after this.',
        ]
      : []),
    ...(nowhere.length > 0
      ? [
          `Git ignores ${LIST.format([...new Set(nowhere.map(({ to }) => ignored(to)!))])}, but not the ${
            nowhere.length === 1 ? 'link' : `${nowhere.length} links`
          } to it. So ${
            nowhere.length === 1 ? 'the link shows' : 'the links show'
          } up in git status as new. For others who get this repository, ${
            nowhere.length === 1 ? 'it leads' : 'they lead'
          } nowhere, because the skills are only on your computer. Don’t commit the ${
            nowhere.length === 1 ? 'link' : 'links'
          }, or let Git track the skills too.`,
        ]
      : []),
  ];
  const share = () =>
    change.mutate(
      {
        action: 'share_skills',
        skills: chosen.map(({ name }) => name),
        skill_picks: Object.fromEntries(
          chosen.flatMap(({ name }) => {
            const pick = picks[name];
            return pick ? [[name, pick]] : [];
          })
        ),
        token: skills.token,
      },
      {
        onSettled: () => setIsAsking(false),
        onSuccess: ({ change: id, done }) => {
          if (!done) return;
          onSaved();
          notify({
            text: `Saved in ${folderOf(setup)}. ${agentWords(setup).all} agents have ${
              chosen.length === 1 ? 'this skill' : `these ${chosen.length} skills`
            } from their next session on.`,
            ...(id ? { changes: [id] } : {}),
          });
        },
      }
    );
  const leave = () =>
    change.mutate(
      { action: 'keep_skills', skills: open.map(({ name }) => name) },
      {
        onSuccess: ({ change: id, done }) => {
          if (!done || !id) return;
          onSaved();
          notify({ text: 'Saved. The skills stay with the agents that have them.', changes: [id] });
        },
      }
    );
  return (
    <>
      <Card
        label="What changes"
        className="min-[1240px]:sticky min-[1240px]:top-[calc(var(--top)+12px)]"
      >
        <CardHead title="What changes" />
        <p className="m-0 text-xs leading-[1.5] text-fg-3">
          {CLAUDE} looks for skills in <Code>{CLAUDE_FOLDER}</Code>, and other agents in{' '}
          <Code>{SHARED_FOLDER}</Code>
          {skills.items.some(({ in_codex }) => in_codex) ? (
            <>
              {' '}
              (Codex also in <Code>{CODEX_FOLDER}</Code>)
            </>
          ) : null}
          . A link in one folder leads to the skill in the other one. So each skill is there once,
          and a change of it reaches all your agents.
        </p>
        {links.length > 0 ? (
          <FileText label="Links">
            {links.map(({ from, to }) => `${from}\n  → ${to}`).join('\n')}
          </FileText>
        ) : null}
        <Warnings of={warnings} />
        <div className="mt-3.5 flex flex-wrap items-center gap-x-3 gap-y-2">
          <Action main disabled={links.length === 0} onClick={() => setIsAsking(true)}>
            {links.length > 0 ? `Share ${plural(links.length, 'skill')}` : 'Share skills'}
          </Action>
          {open.length > 0 ? (
            <button
              type="button"
              className={QUIET_ACTION}
              aria-disabled={change.isPending || undefined}
              onClick={change.isPending ? undefined : leave}
            >
              Leave the skills as they are
            </button>
          ) : null}
          <span className="basis-full text-xs text-fg-3">
            {links.length > 0
              ? 'You see what changes once more before anything is saved.'
              : 'First choose a skill.'}
          </span>
        </div>
        {problem && !change.isPending ? (
          <p role="alert" className="m-0 mt-2 text-xs text-err [overflow-wrap:anywhere]">
            {problem}
          </p>
        ) : null}
      </Card>
      {isAsking ? (
        <SaveDialog
          title={`Share ${plural(links.length, 'skill')} in ${fullName(setup.repository)}?`}
          folder={folderOf(setup)}
          isSaving={change.isPending}
          onClose={() => setIsAsking(false)}
          onSave={share}
        >
          <p className="m-0 max-w-[76ch]">
            Continua makes {plural(links.length, 'link')}. The files of the skills that stay do not
            move and do not change. You can undo it.
          </p>
          {gone.length > 0 ? (
            <p className="m-0 mt-2.5 max-w-[76ch]">
              {gone.length === 1 ? 'One link comes' : `${gone.length} links come`} in the place of a
              folder. Continua keeps the files of that folder, so that Undo brings them back:{' '}
              {gone.map(({ from }, index) => (
                <span key={from}>
                  {index > 0 ? ', ' : ''}
                  <Code>{from}</Code>
                </span>
              ))}
              .
            </p>
          ) : null}
          <Warnings of={warnings} />
          <FileText label="Links">
            {links
              .map(
                ({ from, skill, to }) =>
                  `${from}\n  → ${to}${addsPolicy(skill, to) ? `\n${to}/agents/openai.yaml\n  is new` : ''}`
              )
              .join('\n')}
          </FileText>
        </SaveDialog>
      ) : null}
    </>
  );
}

/** Says that Continua put links to skills into the project, with the way back. */
export function UndoLinks({ className, setup }: { className: string; setup: CodingSharedSetup }) {
  const saved = setup.skills?.saved;
  return saved ? (
    <div className={`${className} flex flex-wrap items-center gap-x-3 gap-y-2`}>
      <span className="min-w-0 flex-[1_1_240px] text-xs leading-[1.5] text-fg-3">
        Continua put links to skills into <Code>{folderOf(setup)}</Code>{' '}
        <DateTime relative value={saved.at} />. It did not commit them.
      </span>
      <SetupButton
        action="bring_back"
        ids={[saved.change]}
        label="Undo"
        done={`Undone in ${folderOf(setup)}. The folders are as they were before.`}
      />
    </div>
  ) : null;
}
