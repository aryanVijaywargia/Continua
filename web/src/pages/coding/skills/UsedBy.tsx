import type { CodingExtension } from '../../../api/coding';
import { Label, NUMBER, TD, TH } from '../kit';
import { AGENT_MARKS, AGENT_NAMES, modelName } from '../words';

/** Which model used a skill or a server, in which agent, and how often. */
export function UsedBy({
  heading,
  usedBy,
}: {
  heading: 'h2' | 'h3';
  usedBy: CodingExtension['used_by'];
}) {
  if (usedBy.length === 0) return null;
  return (
    <>
      <Label as={heading} className="mt-5">
        Who used it
      </Label>
      <table aria-label="Who used it" className="w-full border-separate border-spacing-0">
        <thead>
          <tr>
            <th scope="col" className={TH}>
              Model
            </th>
            <th scope="col" className={TH}>
              Agent
            </th>
            <th scope="col" className={`${TH} !text-right`}>
              Times
            </th>
          </tr>
        </thead>
        <tbody>
          {usedBy.map(({ agent, model, uses }) => (
            <tr key={`${agent} ${model}`}>
              <th scope="row" className={`${TD} text-left font-medium [overflow-wrap:anywhere]`}>
                {modelName(model)}
              </th>
              <td className={`${TD} text-fg-2`}>
                <span aria-hidden="true">{AGENT_MARKS[agent]}</span> {AGENT_NAMES[agent]}
              </td>
              <td className={`${TD} ${NUMBER}`}>{uses.toLocaleString('en-US')}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </>
  );
}
