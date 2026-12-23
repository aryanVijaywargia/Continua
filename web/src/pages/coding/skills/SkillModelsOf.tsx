import type { CodingSkillAdvice } from '../../../api/coding';
import { useModelColor } from '../home/useHomeChart';
import { Bar, Label, NUMBER, TD } from '../kit';
import { AGENT_NAMES, modelName, plural } from '../words';

/** In how many sessions of each model the skill was opened. A session counts for its main model. */
export function OnEachModel({ seen }: { seen: CodingSkillAdvice['seen'] }) {
  const modelColor = useModelColor();
  const rows = seen.flatMap(({ agent, models }) => models.map((on) => ({ agent, ...on })));
  if (rows.length === 0) return null;
  return (
    <section aria-label="Models">
      <Label as="h3" className="mt-4">
        On each model
      </Label>
      <table
        aria-label="Opened on each model"
        className="w-full table-fixed border-separate border-spacing-0"
      >
        <thead className="sr-only">
          <tr>
            <th scope="col">Model</th>
            <th scope="col">Opened in</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(({ agent, model, opened_sessions, sessions }) => (
            <tr key={`${agent} ${model}`}>
              <th scope="row" className={`${TD} text-left font-normal [overflow-wrap:anywhere]`}>
                {modelName(model)}{' '}
                <span className="whitespace-nowrap text-xs text-fg-3">{AGENT_NAMES[agent]}</span>
              </th>
              <td className={`${TD} ${NUMBER} !py-2 ${opened_sessions > 0 ? '' : 'text-fg-3'}`}>
                {opened_sessions} of {plural(sessions, 'session')}
                <span className="mt-1 block">
                  <Bar
                    color={opened_sessions > 0 ? modelColor(model) : 'transparent'}
                    share={opened_sessions / Math.max(1, sessions)}
                  />
                </span>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}
