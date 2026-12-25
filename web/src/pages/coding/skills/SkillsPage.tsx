import { Link, Navigate, useParams } from 'react-router-dom';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import {
  LoadError,
  PAGE,
  PageTitle,
  PICKED_CARD,
  Sentence,
  STACK,
  TEXT_LINK,
  Waiting,
} from '../kit';
import { PageTabs } from '../overview';
import { useCodingSkills } from '../queries';
import { Answer, Fold, Purpose } from '../simple';
import { SKILL_LIST, toTestOf, useToDo } from '../suggestions/toDo';
import { useShow, useWasToDo } from '../useShow';
import { useAllTime, useCodingView } from '../view';
import { skillPath, skillsPath, toDoPath, type PageShow } from '../words';
import { SkillCharts } from './SkillCharts';
import { SkillOverview } from './SkillOverview';
import { SkillPage } from './SkillPage';
import { SkillTable } from './SkillTable';
import { skillsOf, tasksOf } from './skillWords';
import { useOverviewNumbers } from './useOverviewNumbers';

const TWO_COLUMNS = '(min-width: 1800px)';

/** How the skills are used, what to do about them, and all of them by name. */
export function SkillsPage() {
  const wasToDo = useWasToDo();
  return wasToDo ? <OldToDo /> : <Skills />;
}

/** A link to what was to do about one skill leads to the skill. */
function OldToDo() {
  const { name } = useParams();
  return <Navigate replace to={name ? skillPath(name) : toDoPath('skills')} />;
}

function Skills() {
  const { name } = useParams();
  const show = useShow();
  useDocumentTitle(name ?? 'Skills');
  const isWide = useMediaQuery(TWO_COLUMNS);
  if (!name) return <AllSkills show={show} />;
  // The pictures need all the room, so only a list has a skill beside it.
  if (!isWide || !show) return <SkillPage key={name} name={name} />;
  return <AllSkills picked={name} show={show} />;
}

function AllSkills({ picked, show: wanted }: { picked?: string; show?: PageShow }) {
  const { advanced } = useCodingView();
  const list = useCodingSkills(useAllTime());
  const { entries } = useToDo();
  const numbers = useOverviewNumbers(!wanted);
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
  // Codex shows only the names of all skills, so nothing is wrong with these.
  const isCut = notes.some(({ agent }) => agent !== 'codex');
  const goodToKnow = notes.filter(({ agent }) => agent === 'codex');
  const toTest = toTestOf(skills);
  // Without a skill there is nothing to draw.
  const show = skills.length === 0 || (wanted === 'time' && !advanced) ? undefined : wanted;
  const hasNews = isCut || reading;
  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Skills</PageTitle>
      <div className="-mb-2 flex flex-wrap items-center justify-between gap-x-6">
        <ForWhat />
        {skills.length > 0 ? (
          <PageTabs
            label="Skills"
            show={show}
            tabs={[
              { name: 'Overview', to: skillsPath() },
              { name: 'All skills', of: 'all', to: skillsPath('all'), count: skills.length },
              ...(advanced
                ? [{ name: 'Over time', of: 'time' as const, to: skillsPath('time') }]
                : []),
            ]}
            toDo={{
              count: entries.filter(({ area }) => area === 'skills').length,
              to: toDoPath('skills'),
            }}
          />
        ) : null}
      </div>
      {show ? (
        // The same box with and without a picked skill, so that the list stays as it is.
        <div
          className={
            picked
              ? 'grid items-start gap-5 min-[1800px]:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]'
              : undefined
          }
        >
          {show === 'all' ? (
            <div className={STACK}>
              <SkillTable entries={entries} picked={picked} skills={skills} />
              {goodToKnow.length > 0 ? (
                <Fold isPlain title="Good to know">
                  {goodToKnow.map(({ do: help, says }) => (
                    <p key={says} className="m-0 max-w-[76ch] text-fg-2">
                      <Sentence>{says}</Sentence> {help ? <Sentence>{help}</Sentence> : null}
                    </p>
                  ))}
                </Fold>
              ) : null}
            </div>
          ) : (
            <div className={STACK}>
              <SkillCharts />
            </div>
          )}
          {picked ? (
            <div className={PICKED_CARD}>
              <SkillPage key={picked} isBeside name={picked} />
            </div>
          ) : null}
        </div>
      ) : skills.length === 0 ? (
        <Answer more="Choose more projects, or all agents, at the top.">No skills here.</Answer>
      ) : (
        // With the room below a page, the pictures would not fit into the window.
        <div className="-mb-7 flex flex-col gap-2.5">
          {hasNews ? (
            <p role="status" className="m-0 px-1 text-fg-2">
              {isCut ? (
                <>
                  Your agent does not see all that your skills say.{' '}
                  <Link to={toDoPath('skills', SKILL_LIST)} className={TEXT_LINK}>
                    What you can do
                  </Link>{' '}
                </>
              ) : null}
              {reading ? 'Continua is still reading your sessions, so the numbers can grow.' : null}
            </p>
          ) : null}
          <SkillOverview
            canGo={skillsOf(canGo)}
            entries={entries}
            numbers={numbers}
            repairs={skillsOf(repairs)}
            skills={skills}
            toTest={toTest}
          />
        </div>
      )}
    </div>
  );
}

const ForWhat = () => (
  <Purpose
    of="skills"
    more="A skill is a file of instructions that your agent opens when a task needs it."
  >
    Do your skills help your agent?
  </Purpose>
);
