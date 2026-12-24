import { useEffect, useState } from 'react';
import { FlaskConical, Info, Power, Wrench } from 'lucide-react';
import { Link, useParams } from 'react-router-dom';
import type { CodingSkillAdvice } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { SearchBox } from '../SearchBox';
import {
  Action,
  LoadError,
  PAGE,
  PageTitle,
  PICKED_CARD,
  QUIET_ACTION,
  SECOND_ACTION,
  Sentence,
  STACK,
  Waiting,
} from '../kit';
import { useCodingSkills } from '../queries';
import { Answer, Block, CopyForAgent, Fold, Item, LookUp, Purpose } from '../simple';
import { useAllTime, useCodingView } from '../view';
import { PATHS, plural, skillPath } from '../words';
import { ConnectLink } from '../work/ConnectHelper';
import { priceOf, useHelper } from '../work/helper';
import { RepairButton, RepairPanel, RepairPreview } from '../work/Repair';
import { Repaired } from '../work/Repaired';
import { MOST_AT_ONCE, repairKindOf, useRepairOf } from '../work/repairs';
import { SetupButton } from '../work/SetupButton';
import { SkillCharts } from './SkillCharts';
import { SkillPage } from './SkillPage';
import {
  countSkills,
  sessionsOf,
  skillsOf,
  stateOf,
  tasksOf,
  usedText,
  type SkillTask,
} from './skillWords';
import { answerOf, isOutdated, useSkillTests } from './testWords';

const TWO_COLUMNS = '(min-width: 1800px)';
const NAME =
  'font-mono text-[12.5px] underline decoration-fg-3 underline-offset-[4px] hover:decoration-fg max-md:-my-1 max-md:inline-block max-md:py-1';
/** So many are in view before the person asks for more. */
const FIRST = 3;
const LISTED = 12;

/** What is wrong with the skills and what to do about it. All else is one click deeper. */
export function SkillsPage() {
  const { name } = useParams();
  useDocumentTitle(name ?? 'Skills');
  const isWide = useMediaQuery(TWO_COLUMNS);
  if (!name) return <AllSkills />;
  if (!isWide) return <SkillPage key={name} name={name} />;
  return <AllSkills picked={name} />;
}

function AllSkills({ picked }: { picked?: string }) {
  const { advanced } = useCodingView();
  const list = useCodingSkills(useAllTime());
  const { helper, isReady, name: helperName } = useHelper();
  const { data } = list;
  if (!data) {
    return (
      <div className={`${PAGE} ${STACK}`}>
        <PageTitle>Skills</PageTitle>
        <ForWhat />
        {list.isError ? (
          <LoadError
            title="Could not look at your skills."
            error={list.error}
            onRetry={() => void list.refetch()}
          />
        ) : (
          <Waiting className="h-[420px]" />
        )}
      </div>
    );
  }
  const { notes, reading, skills } = data;
  const tasks = tasksOf(skills);
  const repairs = tasks.filter(({ part }) => part === 'repair');
  const canGo = tasks.filter(({ part }) => part === 'can_go');
  const others = skills.length - skillsOf(tasks).length;
  // Codex shows only the names of all skills, so nothing is wrong with these.
  const isCut = notes.some(({ agent }) => agent !== 'codex');
  const toTest = skills
    .filter(({ can_test, group }) => can_test && group === 'worth_a_test')
    .sort((a, b) => sessionsOf(b).opened - sessionsOf(a).opened);
  const page = (
    <div className={STACK}>
      {skills.length === 0 ? (
        <Answer more="Choose more projects, or all agents, at the top.">No skills here.</Answer>
      ) : (
        <Answer
          more={
            <>
              {tasks.length === 0 && isCut
                ? 'Below is what you can do about it.'
                : tasks.length === 0
                  ? `Continua found no fault in your ${plural(skills.length, 'skill')} so far.`
                  : others > 0
                    ? `Continua found no fault in the other ${others} of your ${skills.length} skills so far.`
                    : null}
              {advanced
                ? ' This is about all time, and the charts below about the chosen period.'
                : null}
            </>
          }
        >
          {headlineOf(skillsOf(repairs), skillsOf(canGo), isCut)}
        </Answer>
      )}
      {reading ? (
        <p role="status" className="m-0 px-1 text-fg-2">
          Continua is still reading your sessions, so this list can grow.
        </p>
      ) : null}
      {repairs.length > 0 ? (
        <Block
          icon={Wrench}
          title="Repair"
          note={
            helper && isReady ? (
              `These have a fault. ${helperName} repairs them and shows you each change before it is saved. ${priceOf(helper)}${
                repairs.every(({ kind }) => repairKindOf(kind))
                  ? ''
                  : ' Where there is no button for that, copy the prompt to your agent.'
              }`
            ) : (
              <>
                These have a fault. Copy a prompt and paste it to your agent. It makes the repair,
                or first shows you what it would change.{' '}
                {helper ? <ConnectLink helper={helper} /> : null}
              </>
            )
          }
        >
          {repairs.map((task) => (
            <Task key={task.kind} task={task} />
          ))}
        </Block>
      ) : null}
      {notes.length > 0 ? (
        <Block icon={Info} title={isCut ? 'Your list of skills' : 'Good to know'}>
          {notes.map(({ agent, do: help, says }) => (
            <Item
              key={says}
              mark={agent === 'codex' ? 'plain' : 'decide'}
              title={<Sentence>{says}</Sentence>}
              why={help ? <Sentence>{help}</Sentence> : null}
            />
          ))}
        </Block>
      ) : null}
      {canGo.length > 0 ? (
        <Block
          icon={Power}
          title="Consider removing"
          note="Your agent may work as well or better without these. Switched off, a skill is off in all your projects. Its files stay, and you can bring it back."
        >
          {canGo.map((task) => (
            <Task key={task.kind} task={task} />
          ))}
        </Block>
      ) : null}
      <Repaired />
      <ToTest skills={toTest} />
      {skills.length > 0 ? (
        <LookUp title={`Your skills (${skills.length})`}>
          <Fold title="Search in all of them" note="And see how each one is used">
            <SkillList picked={picked} replace={picked !== undefined} skills={skills} />
          </Fold>
        </LookUp>
      ) : null}
      {advanced ? <SkillCharts /> : null}
    </div>
  );
  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Skills</PageTitle>
      <ForWhat />
      {/* The same box with and without a picked skill, so that the open list stays open. */}
      <div
        className={
          picked
            ? 'grid items-start gap-5 min-[1800px]:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]'
            : undefined
        }
      >
        {page}
        {picked ? (
          <div className={PICKED_CARD}>
            <SkillPage key={picked} isBeside name={picked} />
          </div>
        ) : null}
      </div>
    </div>
  );
}

const ForWhat = () => (
  <Purpose
    of="skills"
    more="A skill is a file of instructions that your agent opens when a task needs it. Here you repair the ones with a fault, and remove the ones you don’t need."
  >
    Do your skills help your agent?
  </Purpose>
);

/** "15 skills need a repair, and you could remove 2" */
function headlineOf(
  repairs: readonly CodingSkillAdvice[],
  canGo: readonly CodingSkillAdvice[],
  isCut: boolean
): string {
  if (repairs.length === 0 && canGo.length === 0) {
    return isCut
      ? 'Your agent does not see all that your skills say'
      : 'Your skills need nothing right now';
  }
  if (repairs.length === 0) return `You could remove ${countSkills(canGo)}`;
  const needs = `${countSkills(repairs)} ${repairs.length === 1 ? 'needs' : 'need'} a repair`;
  return canGo.length > 0 ? `${needs}, and you could remove ${canGo.length}` : needs;
}

function Task({
  task: { cleanUp, kind, mark, part, request, skills, title, why },
}: {
  task: SkillTask;
}) {
  const [isOpen, setIsOpen] = useState(false);
  const [asks, setAsks] = useState(false);
  const { isReady } = useHelper();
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
  const prompt = (quiet: boolean) => (
    <CopyForAgent
      label={quiet ? 'Copy prompt' : 'Copy repair prompt'}
      quiet={quiet}
      text={request}
      what={title ?? skills[0].name}
    />
  );
  const [{ name }] = skills;
  const isOne = title === undefined;
  return (
    <Item
      mark={mark}
      title={
        isOne ? (
          <Link to={skillPath(name)} className={NAME}>
            {name}
          </Link>
        ) : (
          title
        )
      }
      why={
        <>
          <Sentence>{why}</Sentence>
          {isOne ? null : (
            <>
              {' '}
              <button
                type="button"
                aria-expanded={isOpen}
                onClick={() => setIsOpen(!isOpen)}
                className="whitespace-nowrap font-medium text-fg underline decoration-fg-3 underline-offset-[3px] hover:decoration-fg max-md:min-h-[28px]"
              >
                {isOpen ? 'Hide them' : 'Show them'}
                <span className="sr-only">: {title}</span>
              </button>
            </>
          )}
        </>
      }
      action={
        cleanUp ? (
          <Link to={PATHS.switchOff} className={SECOND_ACTION}>
            Choose which to switch off
          </Link>
        ) : part === 'can_go' ? (
          <div className="flex flex-wrap items-center gap-2">
            <SetupButton
              action="switch_off_skills"
              done={isOne ? `${name} is switched off.` : `${names.length} skills are switched off.`}
              ids={names}
              label={isOne ? 'Switch it off' : 'Switch them off'}
              what={title ?? name}
            />
            {prompt(true)}
          </div>
        ) : repair ? null : canStart ? (
          <div className="flex flex-wrap items-center gap-2">
            {isOne ? (
              <RepairButton kind={canDo} label="Repair it" skills={names} what={name} />
            ) : (
              <Action aria-expanded={asks} onClick={() => setAsks(!asks)}>
                {names.length === 2
                  ? 'Repair both'
                  : chosen.length < names.length
                    ? `Repair the first ${chosen.length}`
                    : `Repair all ${names.length}`}
                <span className="sr-only">: {title}</span>
              </Action>
            )}
            {prompt(true)}
          </div>
        ) : (
          prompt(false)
        )
      }
    >
      {repair ? (
        <RepairPanel repair={repair}>{prompt(true)}</RepairPanel>
      ) : asks && canStart && !isOne ? (
        <RepairPreview kind={canDo} skills={chosen} onClose={() => setAsks(false)} />
      ) : null}
      {isOpen ? (
        <ul className="m-0 mt-2 grid list-none grid-cols-[repeat(auto-fill,minmax(min(100%,260px),1fr))] gap-x-5 gap-y-1 p-0">
          {skills.map((skill) => (
            <li key={skill.name} className="min-w-0">
              <Link to={skillPath(skill.name)} className={`text-fg-2 ${NAME}`}>
                {skill.name}
              </Link>
            </li>
          ))}
        </ul>
      ) : null}
    </Item>
  );
}

/** What agents use often, so a skill that does not help costs most there. */
function ToTest({ skills }: { skills: readonly CodingSkillAdvice[] }) {
  const [all, setAll] = useState(false);
  const { isReady, of } = useSkillTests();
  if (skills.length === 0) return null;
  return (
    <Block
      icon={FlaskConical}
      title="Find out if these help"
      note="Your agent uses them often, but nobody knows if they make its work better. Only a test can show it."
    >
      {skills.slice(0, all ? undefined : FIRST).map((skill) => {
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
      {skills.length > FIRST && !all ? (
        <li className="py-1">
          <button type="button" className={`-ml-2 ${QUIET_ACTION}`} onClick={() => setAll(true)}>
            Show {skills.length - FIRST} more
          </button>
        </li>
      ) : null}
    </Block>
  );
}

/** All skills by name, the most used first. */
function SkillList({
  picked,
  replace,
  skills,
}: {
  picked?: string;
  replace: boolean;
  skills: readonly CodingSkillAdvice[];
}) {
  const [text, setText] = useState('');
  const [all, setAll] = useState(false);
  const { of } = useSkillTests();
  const words = text.trim().toLowerCase();
  const found = skills
    .filter(({ name }) => name.toLowerCase().includes(words))
    .sort((a, b) => sessionsOf(b).opened - sessionsOf(a).opened || a.name.localeCompare(b.name));
  const shown = all || words ? found : found.slice(0, LISTED);
  return (
    <>
      <SearchBox label="Find a skill" placeholder="Find a skill" onChange={setText} value={text} />
      <ul aria-label="All skills" className="-mx-2 mb-0 mt-2 list-none p-0">
        {shown.map((skill) => (
          <li key={skill.name}>
            <Link
              to={skillPath(skill.name)}
              replace={replace}
              aria-current={skill.name === picked ? 'true' : undefined}
              className={`flex min-h-[34px] flex-wrap items-center gap-x-4 rounded-[6px] px-2 py-1 max-md:min-h-[44px] ${skill.name === picked ? 'bg-sel' : 'hover:bg-hover'}`}
            >
              <span className="min-w-0 flex-[1_1_260px] font-mono text-[12.5px] [overflow-wrap:anywhere]">
                {skill.name}
              </span>
              <span className="w-[150px] text-xs text-fg-2">
                {stateOf(skill, of(skill.name).results)}
              </span>
              <span className="w-[150px] text-right text-xs tabular-nums text-fg-3 max-md:text-left">
                {usedText(skill)}
              </span>
            </Link>
          </li>
        ))}
      </ul>
      {found.length === 0 ? <p className="m-0 text-fg-2">No skill has this in its name.</p> : null}
      {shown.length < found.length ? (
        <button type="button" className={`-ml-2 mt-1 ${QUIET_ACTION}`} onClick={() => setAll(true)}>
          Show all {found.length}
        </button>
      ) : null}
    </>
  );
}
