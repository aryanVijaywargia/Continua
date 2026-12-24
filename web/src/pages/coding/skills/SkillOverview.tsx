import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import type { CodingSkillAdvice } from '../../../api/coding';
import { tokensText } from '../home/amounts';
import { CutName, Dot, LoadError, Waiting } from '../kit';
import {
  CountBar,
  Key,
  More,
  None,
  Panel,
  ROW,
  ROW_NAME,
  ROW_NOTE,
  ROWS,
  Tile,
  Tiles,
} from '../overview';
import { ProjectIcon } from '../ProjectIcon';
import { fullName, useProjectLook } from '../projectLook';
import { useAllSkillUses, useCodingSkillTests, useCodingSkillUses } from '../queries';
import { entryOf, SKILL_TESTS, type ToDo } from '../suggestions/toDo';
import { useCodingView } from '../view';
import {
  AGENT_NAMES,
  countText,
  IN_PERIOD,
  plural,
  shareText,
  skillPath,
  skillsPath,
  toDoPath,
} from '../words';
import {
  faultRows,
  moveRows,
  startCost,
  testRows,
  unusedRows,
  usedRows,
  withUses,
  type TestRow,
  type UsedSkill,
} from './skillNumbers';
import { useSkillTests } from './testWords';

/** So many rows are in the two large panels, and in the small ones. */
const MANY = 9;
const FEW = 5;

const AGENT = 'var(--series-1)';
const USER = 'var(--series-4)';
const CAN_GO = 'var(--series-2)';
const UNUSED = 'var(--series-rest)';

/** Asks for the numbers of the overview while the list of the skills is still on its way. */
export function AskAhead() {
  const { projects, query } = useCodingView();
  useCodingSkillUses(query);
  useCodingSkillTests();
  return projects.length === 0 ? <AskForAll /> : null;
}

function AskForAll() {
  useAllSkillUses();
  return null;
}

/** Four numbers and five questions about the skills. All of it fits a window of 1440 x 800. */
export function SkillOverview({
  canGo,
  entries,
  repairs,
  skills,
  toTest,
}: Record<'canGo' | 'repairs' | 'skills' | 'toTest', readonly CodingSkillAdvice[]> & {
  entries: readonly ToDo[];
}) {
  const { period, projects, query } = useCodingView();
  // About the chosen projects alone, nobody can say that no other one uses a skill.
  const hasMoves = projects.length === 0;
  const { data, error, isError, refetch } = useCodingSkillUses(query);
  if (!data) {
    return isError ? (
      <LoadError
        title="Could not look at how your skills are used."
        error={error}
        onRetry={() => void refetch()}
      />
    ) : (
      <Waiting className="h-[470px]" />
    );
  }
  const used = withUses(skills, data.skills);
  const isOneProject = projects.length === 1;
  const inPeriod = IN_PERIOD[period];
  /** The suggestion that has the first of them. */
  const idOfFirst = ([first]: readonly CodingSkillAdvice[]) =>
    first && entryOf(entries, 'skills', first.name)?.id;
  const cost = startCost(used, isOneProject);
  const agent = cost.agent ? `${AGENT_NAMES[cost.agent]} ` : '';
  return (
    <>
      <Tiles>
        <Tile
          ask="Repair"
          count={String(repairs.length)}
          mark={repairs.length > 0 ? 'var(--alarm)' : undefined}
          name={repairs.length === 1 ? 'needs a repair' : 'need a repair'}
          to={toDoPath('skills', idOfFirst(repairs))}
        />
        <Tile
          ask="Decide"
          count={String(canGo.length)}
          mark={canGo.length > 0 ? CAN_GO : undefined}
          name="could be removed"
          to={toDoPath('skills', idOfFirst(canGo))}
        />
        <Tile
          count={String(used.filter(({ opened }) => opened > 0).length)}
          name={`of ${plural(skills.length, 'skill')} used${inPeriod}`}
          to={skillsPath('all')}
        />
        <Tile
          count={tokensText(cost.all)}
          name={
            cost.unused > 0
              ? `tokens at each ${agent}start, ${shareText(cost.unused, cost.all)} unused`
              : `tokens at the start of each ${agent}session`
          }
          hint={`About so much the names and descriptions of ${
            isOneProject ? 'your own skills and those of this project' : 'your own skills'
          } take. Those of plugins are not in it. “Unused” means that no use was seen${inPeriod}.`}
        />
      </Tiles>
      <div className="grid gap-2.5 min-[860px]:grid-cols-2">
        <Used inPeriod={inPeriod} skills={used} />
        <Unused inPeriod={inPeriod} skills={used} />
      </div>
      <div
        className={`grid gap-2.5 min-[860px]:grid-cols-2 ${hasMoves ? 'min-[1260px]:grid-cols-3' : ''}`}
      >
        <Faults entries={entries} skills={used} />
        <Tests skills={skills} toTest={toTest} />
        {hasMoves ? <Moves skills={skills} /> : null}
      </div>
    </>
  );
}

interface Props {
  skills: readonly UsedSkill[];
  /** Such as " in the last 7 days". */
  inPeriod: string;
}

const Name = ({ children, name }: { children?: ReactNode; name: string }) => (
  <span className="flex min-w-0 items-center gap-1.5">
    <Link to={skillPath(name)} aria-label={name} title={name} className={ROW_NAME}>
      <CutName>{name}</CutName>
    </Link>
    {children}
  </span>
);

function Used({ inPeriod, skills }: Props) {
  const rows = usedRows(skills);
  const most = Math.max(1, ...rows.map(({ opened }) => opened));
  const asked = rows.filter(({ isAsked }) => isAsked).length;
  return (
    <Panel
      title="Which skills are used?"
      says={
        rows.length === 0
          ? undefined
          : asked > 0
            ? `Sessions that opened each one. You alone started ${asked} of them.`
            : 'Sessions that opened each one.'
      }
      more={
        rows.length > 0 ? (
          <>
            <Key color={AGENT}>The agent opened it</Key>
            <Key color={USER}>Only you did: its description may be weak</Key>
            {rows.some(({ unknown }) => unknown > 0) ? <Key color={UNUSED}>Not known</Key> : null}
            {rows.length > MANY ? (
              <More to={skillsPath('all')}>{rows.length - MANY} more</More>
            ) : null}
          </>
        ) : null
      }
    >
      {rows.length === 0 ? <None>No session opened a skill{inPeriod}.</None> : null}
      <ul className={`${ROWS} grid-cols-[fit-content(60%)_minmax(44px,1fr)_auto]`}>
        {rows.slice(0, MANY).map(({ byAgent, byUser, had, name, onlyByUser, opened, unknown }) => (
          <li key={name} className={ROW}>
            <Name name={name} />
            <CountBar
              most={most}
              parts={[
                { color: AGENT, value: opened - onlyByUser - unknown },
                { color: USER, value: onlyByUser },
                { color: UNUSED, value: unknown },
              ]}
              says={`Started by the agent in ${plural(byAgent, 'session')}, by you in ${byUser}${
                unknown > 0 ? `, not known in ${unknown}` : ''
              }`}
            />
            <span className={ROW_NOTE}>
              {countText(opened)} <span className="text-fg-3">of {countText(had)}</span>
            </span>
          </li>
        ))}
      </ul>
    </Panel>
  );
}

function Unused({ inPeriod, skills }: Props) {
  const { all, hidden, rows, unknown } = unusedRows(skills);
  const shown = rows.slice(0, MANY);
  const most = Math.max(1, ...rows.map(({ tokens = 0 }) => tokens));
  const rest = all - shown.length;
  return (
    <Panel
      title="Which ones get no use, and what do they cost?"
      says={
        all > 0 ? `Tokens read at the start of each session. No use seen${inPeriod}.` : undefined
      }
      more={
        all > 0 ? (
          <>
            <Key color={CAN_GO}>Could be removed, judged over all time</Key>
            {rest > 0 ? (
              <More to={skillsPath('all')}>
                {rest} more{unknown > 0 ? `, ${unknown} from plugins` : ''}
              </More>
            ) : null}
          </>
        ) : null
      }
    >
      {all === 0 ? (
        <None>
          {hidden > 0
            ? `No use was seen of ${plural(hidden, 'skill')}${inPeriod}, but a hook or a subagent can load ${hidden === 1 ? 'it' : 'them'}.`
            : `Each of your skills was used${inPeriod}.`}
        </None>
      ) : null}
      <ul className={`${ROWS} grid-cols-[fit-content(60%)_minmax(44px,1fr)_auto]`}>
        {shown.map(({ canGo, had, name, tokens }) => (
          <li key={name} className={ROW}>
            <Name name={name} />
            {tokens === undefined ? (
              <span className="h-[10px] rounded-[2px] border border-dashed border-line-strong" />
            ) : (
              <span className="flex h-[10px]">
                <span
                  className="min-w-[3px] rounded-[2px]"
                  style={{
                    background: canGo ? CAN_GO : UNUSED,
                    width: `${(100 * tokens) / most}%`,
                  }}
                />
              </span>
            )}
            <span className={ROW_NOTE}>
              {tokens === undefined ? (
                <span className="text-fg-3">Not known</span>
              ) : (
                <>
                  {countText(tokens)}{' '}
                  <span className="text-fg-3">
                    {had > 0 ? `in ${plural(had, 'session')}` : 'in no session'}
                  </span>
                </>
              )}
            </span>
          </li>
        ))}
      </ul>
    </Panel>
  );
}

function Faults({ entries, skills }: { entries: readonly ToDo[]; skills: readonly UsedSkill[] }) {
  const rows = faultRows(skills);
  return (
    <Panel
      title="What is broken?"
      says={rows.length > 0 ? 'In your files as they are now, the most used first.' : undefined}
      more={
        rows.length > FEW ? (
          <More to={toDoPath('skills')}>{rows.length - FEW} more to repair</More>
        ) : null
      }
    >
      {rows.length === 0 ? <None>Continua found no fault so far.</None> : null}
      <ul className={`${ROWS} grid-cols-[minmax(0,1fr)_auto]`}>
        {rows.slice(0, FEW).map(({ fault, name }) => (
          <li key={name} className={ROW}>
            <span className="flex min-w-0 items-center gap-2">
              <Dot />
              <Name name={name} />
            </span>
            <Link
              to={toDoPath('skills', entryOf(entries, 'skills', name)?.id)}
              className={`${ROW_NOTE} underline decoration-fg-3 underline-offset-[3px] hover:decoration-fg`}
            >
              {fault}
              <span className="sr-only">: {name}</span>
            </Link>
          </li>
        ))}
      </ul>
    </Panel>
  );
}

const percent = (share: number) => `${Math.round(share * 100)}%`;

function TestLine({ row: { name, with: after, without, word } }: { row: TestRow }) {
  const color = after > without ? AGENT : after < without ? 'var(--alarm)' : 'var(--fg-3)';
  const says = `${percent(without)} of the tasks right without it, ${percent(after)} with it`;
  return (
    <li className={ROW}>
      <Name name={name} />
      <span role="img" aria-label={says} title={says} className="relative mx-1.5 h-[12px]">
        <span className="absolute inset-x-[-5px] top-[5.5px] border-t border-line" />
        <span
          className="absolute top-[4.5px] h-[3px]"
          style={{
            background: color,
            left: percent(Math.min(after, without)),
            width: percent(Math.abs(after - without)),
          }}
        />
        <span
          className="absolute top-[1px] h-[10px] w-[10px] -translate-x-1/2 rounded-full border-2 border-fg-3 bg-panel"
          style={{ left: percent(without) }}
        />
        <span
          className="absolute top-[2px] h-[8px] w-[8px] -translate-x-1/2 rounded-full"
          style={{ background: color, left: percent(after) }}
        />
      </span>
      <span className={ROW_NOTE}>{word}</span>
    </li>
  );
}

function Tests({ skills, toTest }: Record<'skills' | 'toTest', readonly CodingSkillAdvice[]>) {
  const { failed, isReady, of } = useSkillTests();
  const rows = isReady ? testRows(skills, of).slice(0, FEW) : [];
  const next = isReady ? toTest.slice(0, FEW - rows.length) : [];
  return (
    <Panel
      title="Do they help?"
      says={
        !isReady
          ? undefined
          : rows.length > 0
            ? 'Tasks done right, without the skill and with it.'
            : next.length > 0
              ? 'Only a test can show it. These are used often:'
              : 'Only a test can show it, and there is none yet.'
      }
      more={
        rows.length > 0 ? (
          <>
            <span className="inline-flex items-center gap-1.5">
              <span
                aria-hidden="true"
                className="h-[9px] w-[9px] rounded-full border-2 border-fg-3"
              />
              Without
            </span>
            <Key color={AGENT}>With it</Key>
          </>
        ) : null
      }
    >
      {failed ? <None>Could not load the tests.</None> : null}
      <ul
        className={`${ROWS} ${rows.length > 0 ? 'grid-cols-[fit-content(60%)_minmax(60px,1fr)_auto]' : 'grid-cols-[minmax(0,1fr)_auto]'}`}
      >
        {rows.map((row) => (
          <TestLine key={row.name} row={row} />
        ))}
        {next.map(({ name }) => (
          <li key={name} className={ROW}>
            <Name name={name} />
            <Link
              to={toDoPath('skills', SKILL_TESTS)}
              className="text-[11.5px] font-medium underline decoration-fg-3 underline-offset-[3px]"
            >
              Test it<span className="sr-only">: {name}</span>
            </Link>
          </li>
        ))}
      </ul>
    </Panel>
  );
}

/** A week or one agent is too little to say that no other project needs a skill. */
function Moves({ skills }: { skills: readonly CodingSkillAdvice[] }) {
  const { data } = useAllSkillUses();
  const lookOf = useProjectLook();
  const rows = data ? moveRows(withUses(skills, data.skills)) : undefined;
  return (
    <Panel
      title="Which belong in one project?"
      says={rows && rows.length > 0 ? 'All projects have them, only one used them.' : undefined}
      more={
        rows && rows.length > FEW ? <span className="ml-auto">{rows.length - FEW} more</span> : null
      }
    >
      {rows?.length === 0 ? (
        <None>None of your own skills, as far as the sessions show.</None>
      ) : null}
      <ul className={`${ROWS} grid-cols-[fit-content(60%)_minmax(0,1fr)]`}>
        {rows?.slice(0, FEW).map(({ name, opened, repository }) => (
          <li key={name} className={ROW}>
            <Name name={name} />
            <span
              title={`Opened in ${plural(opened, 'session')} of ${fullName(repository)}`}
              className="flex min-w-0 items-center gap-1.5 text-[11.5px] text-fg-2"
            >
              <ProjectIcon name={repository.name} size={14} tint={lookOf(repository.id).tint} />
              <span className="truncate">{repository.name}</span>
              <span className="ml-auto tabular-nums text-fg-3">{opened}×</span>
            </span>
          </li>
        ))}
      </ul>
    </Panel>
  );
}
