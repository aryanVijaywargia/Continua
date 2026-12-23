import { Link, useParams } from 'react-router-dom';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import {
  BackLink,
  Card,
  CardHead,
  DUO,
  HERO,
  InBar,
  LoadError,
  PAGE,
  PageTitle,
  Planned,
  STACK,
  Waiting,
} from '../kit';
import { NotHere } from '../NotHere';
import { useCodingExtensions } from '../queries';
import { periodTitle, useCodingView } from '../view';
import { PATHS, skillPath } from '../words';
import { ExtensionsTable, PICK } from './ExtensionsTable';
import { NotTested } from './NotTested';
import { SkillCard } from './SkillCard';
import { SkillFacts } from './SkillFacts';
import { SkillToDo } from './SkillToDo';
import { useEver } from './useEver';

/** From this width `DUO` has two columns. */
const TWO_COLUMNS = '(min-width: 1181px)';
const NOT_HERE =
  'No session that you are looking at names this skill. Choose a longer period at the top, or more projects.';

/**
 * The skills that the agents could use, and whether they did. The skill in the address shows
 * beside the list, and on its own where there is no room for both.
 */
export function SkillsPage() {
  const { name } = useParams();
  useDocumentTitle(name ?? 'Skills');
  const isWide = useMediaQuery(TWO_COLUMNS);
  const { period, query } = useCodingView();
  const skillsQuery = useCodingExtensions(query);
  const { everOf, isPending: everPending } = useEver();
  const skills = skillsQuery.data?.extensions.filter(({ kind }) => kind === 'skill');
  const isPage = !isWide && name !== undefined;

  // The first one costs no request, because the list has all that its card shows.
  const inPeriod = name ? skills?.find((skill) => skill.name === name) : skills?.[0];
  const pickedName = name ?? inPeriod?.name;
  const ever = pickedName ? everOf({ kind: 'skill', name: pickedName }) : undefined;
  // A link from the suggestions, which are about all the time.
  const skill = inPeriod ?? ever;
  const card = skill ? (
    <SkillCard ever={ever} isPage={isPage} period={inPeriod ? period : 'all'} skill={skill} />
  ) : null;

  if (isPage && skills && !card && !everPending) {
    return (
      <NotHere
        title={name}
        linkLabel="All skills"
        linkTo={PATHS.skills}
        more={<SkillFacts heading="h2" name={name} />}
      >
        {NOT_HERE}
      </NotHere>
    );
  }
  return (
    <div className={`${PAGE} ${STACK}`}>
      {isPage ? (
        <InBar>
          <BackLink to={PATHS.skills}>All skills</BackLink>
        </InBar>
      ) : (
        <PageTitle lead="A skill is a page of instructions that an agent opens when a task needs it.">
          Skills
        </PageTitle>
      )}
      {isPage ? null : <SkillToDo picked={isWide ? pickedName : undefined} replace={isWide} />}
      {skills === undefined ? (
        skillsQuery.isError ? (
          <LoadError
            title={isPage ? 'Could not load the skill.' : 'Could not load the skills.'}
            error={skillsQuery.error}
            onRetry={() => void skillsQuery.refetch()}
          />
        ) : (
          <div className={DUO}>
            <Waiting className="h-[380px]" />
            {isWide ? <Waiting className="h-[380px]" /> : null}
          </div>
        )
      ) : isPage ? (
        (card ?? <Waiting className="h-[380px]" />)
      ) : (
        <div className={DUO}>
          <Card labelledBy="skills">
            <CardHead id="skills" title="Skills" note={periodTitle(period)}>
              {skills.length > 0 ? (
                <span className="text-xs text-fg-3">Pick one to see more</span>
              ) : null}
            </CardHead>
            {skills.length === 0 ? (
              <p className="m-0 text-fg-2">
                The sessions that you are looking at name no skills. Choose a longer period at the
                top, or more projects.
              </p>
            ) : (
              <ExtensionsTable
                everOf={everOf}
                extensions={skills}
                label="Skills"
                last={{ title: 'Does it help?', cell: () => <NotTested quiet /> }}
                nameOf={(skill) => (
                  <Link
                    to={skillPath(skill.name)}
                    // Beside the list it is a choice, not a page that Back has to go through.
                    replace={isWide}
                    aria-current={isWide && skill.name === pickedName ? 'true' : undefined}
                    className={PICK}
                  >
                    {skill.name}
                  </Link>
                )}
                nameTitle="Skill"
                period={period}
                picked={isWide ? pickedName : undefined}
              />
            )}
            <div className="mt-2.5 flex flex-col gap-1.5 text-xs text-fg-3">
              {skills.length > 0 ? (
                <span className="flex flex-wrap items-center gap-x-2 gap-y-1 max-md:hidden">
                  <NotTested /> Tests with a skill and without it, on each model: <Planned />
                </span>
              ) : null}
              <span>From the session logs. A skill that no session had is not in this table.</span>
            </div>
          </Card>
          {!isWide ? null : card ? (
            card
          ) : name && everPending ? (
            <Waiting className="h-[380px]" />
          ) : name ? (
            <Card label={`The skill ${name}`}>
              <h2 className={`${HERO} font-mono !text-base`}>{name}</h2>
              <p className="m-0 mt-1.5 text-fg-2">{NOT_HERE}</p>
              <SkillFacts heading="h3" name={name} />
            </Card>
          ) : null}
        </div>
      )}
    </div>
  );
}
