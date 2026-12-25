/** The boxes of the suggestions about the skills themselves. */

import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import type { CodingSkillAdvice, CodingSkillList } from '../../../api/coding';
import { Action, QUIET_ACTION, SECOND_ACTION, Sentence } from '../kit';
import { CopyForAgent, Item } from '../simple';
import { usedText, whyIn, type SkillTask } from '../skills/skillWords';
import { answerOf, isOutdated, useSkillTests } from '../skills/testWords';
import { LIST, plural, skillPath, toDoPath } from '../words';
import { ConnectLink } from '../work/ConnectHelper';
import { priceOf, useHelper } from '../work/helper';
import { RepairButton, RepairPanel, RepairPreview } from '../work/Repair';
import { MOST_AT_ONCE, repairKindOf, useRepairOf } from '../work/repairs';
import { SetupButton } from '../work/SetupButton';
import { WritesInto } from '../work/WritesInto';
import { Part } from './parts';
import { isOfPlugin, SERVERS_OFF } from './toDo';

const NAME =
  'font-mono text-[12.5px] underline decoration-fg-3 underline-offset-[4px] hover:decoration-fg max-md:-my-1 max-md:inline-block max-md:py-1';
/** So many are in view before the person asks for more. */
const FIRST = 8;
const FIRST_TESTS = 4;

/** A fault that one or several skills have, or skills that can go: which ones, and one button for all. */
export function SkillsBody({ task: { kind, part, request, skills, title } }: { task: SkillTask }) {
  const [asks, setAsks] = useState(false);
  const { helper, isReady, name: helperName } = useHelper();
  const names = skills.map((skill) => skill.name);
  const canDo = repairKindOf(kind);
  const running = useRepairOf(names);
  const repair = part === 'repair' ? running : undefined;
  // Without this, it would come back when the person is done with the repair.
  useEffect(() => {
    if (repair) setAsks(false);
  }, [repair]);
  const chosen = names.slice(0, MOST_AT_ONCE);
  const canStart = isReady && canDo !== undefined;
  const [name] = names;
  const isOne = names.length === 1;
  const prompt = (quiet: boolean) => (
    <CopyForAgent
      label={quiet || part === 'can_go' ? 'Copy prompt' : 'Copy repair prompt'}
      main={!quiet}
      quiet={quiet}
      text={request}
      what={title ?? name}
    />
  );
  return (
    <>
      <Part title="What to do">
        {part === 'can_go' ? (
          <>
            Your agent may work as well or better without this. Switched off, a skill is off in all
            your projects. Its files stay, and you can bring it back.{' '}
            <WritesInto files={skills.flatMap(({ off_files = [] }) => off_files)} />
          </>
        ) : helper && canStart ? (
          `${helperName} repairs ${isOne ? 'it' : 'them'} and shows you each change before it is saved. ${priceOf(helper)}`
        ) : (
          <>
            Copy the prompt and paste it to your agent. It makes the repair, or first shows you what
            it would change. {helper && canDo ? <ConnectLink helper={helper} /> : null}
          </>
        )}
      </Part>
      {repair ? (
        <RepairPanel repair={repair}>{prompt(true)}</RepairPanel>
      ) : (
        <div className="mt-3 flex flex-wrap items-center gap-2">
          {part === 'can_go' ? (
            skills.some(isOfPlugin) ? null : (
              <SetupButton
                action="switch_off_skills"
                done={
                  isOne ? `${name} is switched off.` : `${names.length} skills are switched off.`
                }
                ids={names}
                label={isOne ? 'Switch it off' : 'Switch them off'}
                what={title ?? name}
              />
            )
          ) : canStart ? (
            isOne ? (
              <RepairButton main kind={canDo} label="Repair it" skills={names} what={name} />
            ) : (
              <Action main aria-expanded={asks} onClick={() => setAsks(!asks)}>
                {names.length === 2
                  ? 'Repair both'
                  : chosen.length < names.length
                    ? `Repair the first ${chosen.length}`
                    : `Repair all ${names.length}`}
                <span className="sr-only">: {title}</span>
              </Action>
            )
          ) : null}
          {prompt(canStart || part === 'can_go')}
        </div>
      )}
      {asks && canStart && !isOne ? (
        <RepairPreview kind={canDo} skills={chosen} onClose={() => setAsks(false)} />
      ) : null}
      <Part title={isOne ? 'The skill' : `The ${names.length} of them`}>
        <Names kind={kind} skills={skills} />
      </Part>
    </>
  );
}

/** The unused skills of plugins. The person decides about a plugin where all of it is one thing. */
export function PluginSkills({ skills }: { skills: readonly CodingSkillAdvice[] }) {
  const plugins = [...new Set(skills.flatMap(({ origin }) => origin?.plugin ?? []))];
  const isOne = plugins.length === 1;
  return (
    <Part title={isOne ? 'From a plugin' : 'From plugins'}>
      <span className="block">
        {plural(skills.length, 'skill')} {skills.length === 1 ? 'belongs' : 'belong'} to{' '}
        {isOne ? `the plugin ${plugins[0]}` : LIST.format(plugins)}. You can only switch off the
        whole plugin, with all that it has.
      </span>
      <Link to={toDoPath('tools', SERVERS_OFF)} className={`mt-3 ${SECOND_ACTION}`}>
        {isOne ? 'Look at the plugin' : 'Look at the plugins'}
      </Link>
      <div className="mt-4">
        <Names kind="unused" skills={skills} />
      </div>
    </Part>
  );
}

function Names({
  kind,
  skills,
}: {
  kind: SkillTask['kind'];
  skills: readonly CodingSkillAdvice[];
}) {
  const [all, setAll] = useState(false);
  // One more takes no more room than the button.
  const shown = all || skills.length <= FIRST + 1 ? skills : skills.slice(0, FIRST);
  return (
    <>
      <ul className="m-0 list-none divide-y divide-line border-t border-line p-0">
        {shown.map((skill) => (
          <li
            key={skill.name}
            className="flex flex-wrap items-baseline justify-between gap-x-4 py-1.5"
          >
            <Link to={skillPath(skill.name)} className={NAME}>
              {skill.name}
            </Link>
            <span className="min-w-0 text-xs text-fg-3 [overflow-wrap:anywhere]">
              {/* What is wrong with a single one stands above it. */}
              <Sentence>{(skills.length > 1 && whyIn(kind, skill)) || usedText(skill)}</Sentence>
            </span>
          </li>
        ))}
      </ul>
      {shown.length < skills.length ? (
        <button type="button" className={`-ml-2 mt-1 ${QUIET_ACTION}`} onClick={() => setAll(true)}>
          Show all {skills.length}
        </button>
      ) : null}
    </>
  );
}

/** What is so for the whole list of skills of an agent. */
export const NotesBody = ({ notes }: { notes: CodingSkillList['notes'] }) => (
  <ul className="m-0 mt-2 list-none divide-y divide-line p-0">
    {notes.map(({ do: help, says }) => (
      <Item
        key={says}
        mark="decide"
        title={<Sentence>{says}</Sentence>}
        why={help ? <Sentence>{help}</Sentence> : null}
      />
    ))}
  </ul>
);

export function TestsBody({ skills }: { skills: readonly CodingSkillAdvice[] }) {
  const [all, setAll] = useState(false);
  const { isReady, of } = useSkillTests();
  return (
    <>
      <ul className="m-0 mt-2 list-none divide-y divide-line p-0">
        {skills.slice(0, all ? undefined : FIRST_TESTS).map((skill) => {
          const { results, tests } = of(skill.name);
          const started = tests.find(({ state }) => state === 'started');
          const isOld = isOutdated(results);
          const isUnclear = answerOf(results) !== undefined;
          return (
            <Item
              key={skill.name}
              mark="unknown"
              title={
                <Link to={skillPath(skill.name)} className={NAME}>
                  {skill.name}
                </Link>
              }
              why={
                started
                  ? `The test is not finished: ${plural(started.runs_done ?? 0, 'run')} done, ${started.most_runs} at most.`
                  : isOld
                    ? 'It was tested, but changed after that.'
                    : isUnclear
                      ? 'Its test gave no clear answer.'
                      : usedText(skill)
              }
              action={
                isReady ? (
                  <Link to={skillPath(skill.name)} className={SECOND_ACTION}>
                    {started
                      ? 'Go on with the test'
                      : isOld
                        ? 'Test it again'
                        : isUnclear
                          ? 'See the test'
                          : 'How to test it'}
                    <span className="sr-only">: {skill.name}</span>
                  </Link>
                ) : null
              }
            />
          );
        })}
      </ul>
      {skills.length > FIRST_TESTS && !all ? (
        <button type="button" className={`-ml-2 mt-1 ${QUIET_ACTION}`} onClick={() => setAll(true)}>
          Show {skills.length - FIRST_TESTS} more
        </button>
      ) : null}
    </>
  );
}
