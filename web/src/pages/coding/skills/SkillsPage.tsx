import { Link } from 'react-router-dom';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { Chip, LoadError, NUMBER, PAGE, PageTitle, Planned, TD, TH, WaitingRows } from '../kit';
import { useCodingExtensions } from '../queries';
import { periodTitle, useCodingView } from '../view';
import { modelName, skillPath } from '../words';
import { useEver } from './useEver';
import { lastUseText, usedInText, verdictOf } from './verdict';

/** The skills that the agents could use, and whether they did. */
export function SkillsPage() {
  useDocumentTitle('Skills');
  const { period, query } = useCodingView();
  const skillsQuery = useCodingExtensions(query);
  const ever = useEver();
  const skills = skillsQuery.data?.extensions.filter(({ kind }) => kind === 'skill');

  return (
    <div className={PAGE}>
      <PageTitle
        lead={`A skill is a page of instructions that an agent opens when a task needs it. Here you see which ones it did open. Numbers: ${periodTitle(period)}.`}
      >
        Skills
      </PageTitle>
      {skills === undefined ? (
        skillsQuery.isError ? (
          <LoadError
            title="Could not load the skills."
            error={skillsQuery.error}
            onRetry={() => void skillsQuery.refetch()}
          />
        ) : (
          <WaitingRows />
        )
      ) : skills.length === 0 ? (
        <p className="mt-6 border-t border-line pt-6 text-fg-2">
          The sessions that you are looking at name no skills. Choose a longer period at the top, or
          more projects.
        </p>
      ) : (
        <table className="mt-5 w-full border-separate border-spacing-0">
          <thead className="max-md:sr-only">
            <tr>
              <th scope="col" className={TH}>
                Skill
              </th>
              <th scope="col" className={TH}>
                What Continua sees
              </th>
              <th scope="col" className={`${TH} ${NUMBER} max-md:hidden`}>
                Used in
              </th>
              <th scope="col" className={`${TH} max-lg:hidden`}>
                By model
              </th>
              <th scope="col" className={`${TH} max-md:hidden`}>
                Last use
              </th>
              <th scope="col" className={`${TH} max-md:hidden`}>
                Does it help? <Planned />
              </th>
            </tr>
          </thead>
          <tbody>
            {skills.map((skill) => {
              const verdict = verdictOf(skill, period, ever(skill));
              return (
                <tr key={skill.name} className="hover:bg-soft">
                  <th scope="row" className={`${TD} text-left`}>
                    <Link
                      to={skillPath(skill.name)}
                      className="break-all font-mono text-[13.5px] font-semibold hover:underline max-md:inline-block max-md:py-1"
                    >
                      {skill.name}
                    </Link>
                    <span className="mt-0.5 block text-[13px] font-normal text-fg-3 md:hidden">
                      used in {usedInText(skill)}
                    </span>
                  </th>
                  <td className={TD}>
                    <Chip tone={verdict.tone}>{verdict.text}</Chip>
                  </td>
                  <td className={`${TD} ${NUMBER} max-md:hidden`}>{usedInText(skill)}</td>
                  <td className={`${TD} text-fg-2 max-lg:hidden`}>
                    {skill.used_by
                      .map(({ model, uses }) => `${modelName(model)} (${uses})`)
                      .join(', ')}
                  </td>
                  <td className={`${TD} whitespace-nowrap text-fg-2 max-md:hidden`}>
                    {lastUseText(skill)}
                  </td>
                  <td className={`${TD} text-fg-3 max-md:hidden`}>not tested</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
      <p className="m-0 mt-4 max-w-[78ch] text-[13px] leading-[1.5] text-fg-3">
        This comes from the session logs. Continua does not read the config files of your agents,
        because those can hold keys. So it does not know skills that no session listed, and not how
        long a skill is.
      </p>
    </div>
  );
}
