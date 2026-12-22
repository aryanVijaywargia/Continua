import { Link, useParams } from 'react-router-dom';
import type { CodingExtension } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  BackLink,
  Chip,
  LoadError,
  NUMBER,
  PAGE,
  Planned,
  PlannedAction,
  SECOND_ACTION,
  SectionTitle,
  TD,
  TH,
  WaitingRows,
} from '../kit';
import { NotHere } from '../NotHere';
import { useCodingExtensions } from '../queries';
import { periodTitle, useCodingView, type Period } from '../view';
import { AGENT_MARKS, AGENT_NAMES, modelName, PATHS } from '../words';
import { useEver } from './useEver';
import { lastUseText, usedInText, verdictOf } from './verdict';

export function SkillPage() {
  const { name = '' } = useParams();
  useDocumentTitle(name);
  const { period, query } = useCodingView();
  const skillsQuery = useCodingExtensions(query);
  const ever = useEver()({ kind: 'skill', name });
  const skill = skillsQuery.data?.extensions.find(
    (extension) => extension.kind === 'skill' && extension.name === name
  );

  if (skill) return <SkillContent ever={ever} period={period} skill={skill} />;
  // A link from the suggestions, which are about all the time.
  if (skillsQuery.data && ever) return <SkillContent ever={ever} period="all" skill={ever} />;
  if (skillsQuery.data) {
    return (
      <NotHere title={name} linkLabel="All skills" linkTo={PATHS.skills}>
        No session that you are looking at names this skill. Choose a longer period at the top, or
        more projects.
      </NotHere>
    );
  }
  return (
    <div className={PAGE}>
      {skillsQuery.isError ? (
        <LoadError
          title="Could not load the skill."
          error={skillsQuery.error}
          onRetry={() => void skillsQuery.refetch()}
        />
      ) : (
        <WaitingRows />
      )}
    </div>
  );
}

function SkillContent({
  ever,
  period,
  skill,
}: {
  ever?: CodingExtension;
  period: Period;
  skill: CodingExtension;
}) {
  const { advanced } = useCodingView();
  const verdict = verdictOf(skill, period, ever);
  const figures = [
    ['Used in', usedInText(skill)],
    ['Times used', skill.uses.toLocaleString('en-US')],
    ['Last use', lastUseText(skill)],
  ];
  return (
    <div className={PAGE}>
      <BackLink to={PATHS.skills}>All skills</BackLink>
      <header className="mt-5 flex flex-wrap items-center gap-x-3 gap-y-2">
        <h1 className="m-0 break-all font-mono text-[26px] font-bold leading-[1.15]">
          {skill.name}
        </h1>
        <Chip tone={verdict.tone}>{verdict.text}</Chip>
      </header>
      <p className="m-0 mt-1.5 text-fg-2">Numbers: {periodTitle(period)}.</p>
      <dl className="m-0 mt-5 grid gap-x-8 gap-y-4 border-y border-line py-4 sm:grid-cols-3">
        {figures.map(([label, value]) => (
          <div key={label}>
            <dt className="text-[13px] text-fg-3">{label}</dt>
            <dd className="m-0 mt-0.5 text-xl font-bold tabular-nums">{value}</dd>
          </div>
        ))}
      </dl>

      {skill.used_by.length > 0 ? (
        <section aria-labelledby="by-model" className="mt-8 max-w-[640px]">
          <SectionTitle id="by-model">Who used it</SectionTitle>
          <table className="mt-2 w-full border-separate border-spacing-0">
            <thead>
              <tr>
                <th scope="col" className={TH}>
                  Model
                </th>
                <th scope="col" className={TH}>
                  Agent
                </th>
                <th scope="col" className={`${TH} ${NUMBER}`}>
                  Times
                </th>
              </tr>
            </thead>
            <tbody>
              {skill.used_by.map(({ agent, model, uses }) => (
                <tr key={`${agent} ${model}`}>
                  <th scope="row" className={`${TD} text-left font-semibold`}>
                    {modelName(model)}
                  </th>
                  <td className={`${TD} text-fg-2`}>
                    <span aria-hidden="true">{AGENT_MARKS[agent]}</span> {AGENT_NAMES[agent]}
                  </td>
                  <td className={`${TD} ${NUMBER}`}>{uses}</td>
                </tr>
              ))}
            </tbody>
          </table>
          {advanced ? (
            <Link
              to={`${PATHS.sessions}?q=${encodeURIComponent(skill.name)}`}
              className={`mt-4 ${SECOND_ACTION}`}
            >
              Find the sessions that name it
            </Link>
          ) : null}
        </section>
      ) : null}

      <section aria-labelledby="help" className="mt-8">
        <h2 id="help" className="m-0 flex items-center gap-2 text-base font-bold">
          Does it help, on each model? <Planned />
        </h2>
        <p className="m-0 mt-1.5 max-w-[72ch] leading-[1.5] text-fg-2">
          That an agent uses a skill does not show that the skill helps. A skill that an older model
          needs can do nothing for a newer one. Continua will repeat a task of this project with the
          skill and without it, on each model, and show here how often it went well.
        </p>
        <div className="mt-3.5">
          <PlannedAction>Test this skill</PlannedAction>
        </div>
      </section>
    </div>
  );
}
