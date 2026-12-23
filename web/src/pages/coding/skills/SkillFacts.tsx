import { Link } from 'react-router-dom';
import type { CodingSkillAdvice } from '../../../api/coding';
import { Label, NUMBER, Sentence, TD, TEXT_LINK, TH } from '../kit';
import { useCodingSkills } from '../queries';
import { useAllTime } from '../view';
import { AGENT_MARKS, AGENT_NAMES, modelName, PATHS, plural, proofPath } from '../words';
import { MissedRequests } from './MissedRequests';

/**
 * What Continua found about one skill in its files and in all sessions. It shows nothing for a skill
 * that comes with an agent.
 */
export function SkillFacts({ heading, name }: { heading: 'h2' | 'h3'; name: string }) {
  const { data } = useCodingSkills(useAllTime());
  const advice = data?.skills.find((skill) => skill.name === name);
  if (!advice) return null;
  return (
    <>
      <Label as={heading} className="mb-1.5 mt-5">
        What Continua found
      </Label>
      <FactList advice={advice} />
      <OnEachModel heading={heading} seen={advice.seen} />
      {advice.seen.length > 0 ? <MissedRequests heading={heading} name={name} /> : null}
    </>
  );
}

/** The reason for the group of the skill first, and what to do about each. */
function FactList({ advice }: { advice: CodingSkillAdvice }) {
  const agents = new Set(advice.facts.map(({ agent }) => agent));
  return (
    <div>
      <ul aria-label="What Continua found" className="m-0 list-none p-0">
        {advice.facts.map((fact) => (
          <li
            key={`${fact.agent} ${fact.kind} ${fact.says}`}
            className="border-t border-line py-2 leading-[1.5] first:border-t-0 first:pt-0"
          >
            {agents.size > 1 ? (
              <span className="block text-xs text-fg-3">{AGENT_NAMES[fact.agent]}</span>
            ) : null}
            <span className="break-words">
              <Sentence>{fact.says}</Sentence>
            </span>
            {fact.do ? (
              <span className="block break-words text-fg-2">
                <Sentence>{fact.do}</Sentence>
              </span>
            ) : null}
            {fact.proof?.[0] ? (
              <Link to={proofPath(fact.proof[0])} className={`mr-4 text-xs ${TEXT_LINK}`}>
                Show the proof
              </Link>
            ) : null}
            {fact.kind === 'unused' && advice.clean_up ? (
              <Link to={PATHS.cleanUp} className={`text-xs ${TEXT_LINK}`}>
                Switch it off in Clean up
              </Link>
            ) : null}
          </li>
        ))}
      </ul>
      {advice.files.length > 0 ? (
        <p className="m-0 mt-1 font-mono text-xs text-fg-3 [overflow-wrap:anywhere]">
          {advice.files.join(', ')}
        </p>
      ) : null}
    </div>
  );
}

/** In how many sessions of each model the skill was opened. A session counts for its main model. */
function OnEachModel({ heading, seen }: { heading: 'h2' | 'h3'; seen: CodingSkillAdvice['seen'] }) {
  const rows = seen.flatMap(({ agent, models }) => models.map((on) => ({ agent, ...on })));
  if (rows.length === 0) return null;
  return (
    <>
      <Label as={heading} className="mt-5">
        Opened on each model, all time
      </Label>
      <table aria-label="Opened on each model" className="w-full border-separate border-spacing-0">
        <thead>
          <tr>
            <th scope="col" className={TH}>
              Model
            </th>
            <th scope="col" className={TH}>
              Agent
            </th>
            <th scope="col" className={`${TH} !text-right`}>
              Opened in
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map(({ agent, model, opened_sessions, sessions }) => (
            <tr key={`${agent} ${model}`}>
              <th scope="row" className={`${TD} text-left font-medium [overflow-wrap:anywhere]`}>
                {modelName(model)}
              </th>
              <td className={`${TD} text-fg-2`}>
                <span aria-hidden="true">{AGENT_MARKS[agent]}</span> {AGENT_NAMES[agent]}
              </td>
              <td className={`${TD} ${NUMBER} ${opened_sessions > 0 ? '' : 'text-fg-3'}`}>
                {opened_sessions} of {plural(sessions, 'session')}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </>
  );
}
