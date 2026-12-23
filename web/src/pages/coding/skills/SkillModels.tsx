import { Link } from 'react-router-dom';
import type { CodingExtension } from '../../../api/coding';
import { useModelColor } from '../home/useHomeChart';
import { Card, CardHead, Dot } from '../kit';
import { modelName, skillPath } from '../words';

const SKILLS = 10;

/** Which model opens which skill: the darker the field, the more often. */
export function SkillModels({
  replace,
  skills,
}: {
  replace: boolean;
  skills: readonly CodingExtension[];
}) {
  const colorOf = useModelColor();
  const totals = new Map<string, number>();
  for (const { model = '', uses } of skills.flatMap(({ used_by }) => used_by)) {
    totals.set(model, (totals.get(model) ?? 0) + uses);
  }
  const models = [...totals].sort((a, b) => b[1] - a[1]).map(([model]) => model);
  if (models.length < 2) return null;
  const usesOf = (skill: CodingExtension, model: string) =>
    skill.used_by
      .filter((by) => (by.model ?? '') === model)
      .reduce((sum, { uses }) => sum + uses, 0);
  return (
    <Card labelledBy="skill-models">
      <CardHead
        id="skill-models"
        title="Which model opens which skill"
        note="a newer model may need fewer of them"
      />
      <div className="overflow-x-auto">
        <table className="w-full min-w-[520px] table-fixed border-separate border-spacing-[3px]">
          <thead>
            <tr>
              <th scope="col" className="w-[24%] text-left">
                <span className="sr-only">Skill</span>
              </th>
              {models.map((model) => (
                <th
                  key={model}
                  scope="col"
                  className="truncate pb-1 text-center text-xs font-normal text-fg-2"
                >
                  <span className="inline-flex items-center gap-1.5">
                    <Dot color={model ? colorOf(model) : 'var(--series-rest)'} />
                    {modelName(model)}
                  </span>
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {skills.slice(0, SKILLS).map((skill) => (
              <tr key={skill.name}>
                <th scope="row" className="truncate text-left font-mono text-xs font-normal">
                  <Link
                    to={skillPath(skill.name)}
                    replace={replace}
                    className="hover:underline max-md:inline-block max-md:py-1"
                  >
                    {skill.name}
                  </Link>
                </th>
                {models.map((model) => {
                  const uses = usesOf(skill, model);
                  const share = uses / Math.max(1, skill.uses);
                  return (
                    <td
                      key={model}
                      className={`h-8 rounded-[5px] text-center text-xs tabular-nums ${uses > 0 ? 'text-fg' : 'text-fg-3'}`}
                      style={{
                        background:
                          uses > 0
                            ? `color-mix(in oklab, var(--series-1) ${Math.round(14 + 50 * share)}%, transparent)`
                            : 'var(--soft)',
                      }}
                    >
                      {uses > 0 ? uses : '–'}
                    </td>
                  );
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </Card>
  );
}
