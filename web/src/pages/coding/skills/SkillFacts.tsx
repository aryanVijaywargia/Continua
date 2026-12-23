import { Link } from 'react-router-dom';
import type { CodingSkillAdvice } from '../../../api/coding';
import { useModelColor } from '../home/useHomeChart';
import { Bar, Label, NUMBER, Sentence, TD, TEXT_LINK } from '../kit';
import { AGENT_NAMES, modelName, PATHS, plural, proofPath } from '../words';
import { MissedRequests } from './MissedRequests';
import { SkillAnswer, SkillNotTested } from './SkillTests';
import { useSkillTests } from './testWords';
import { useSkillAdvice } from './useSkillAdvice';

/** All that Continua found about a skill that no session in view names. */
export function SkillFacts({ heading, name }: { heading: 'h2' | 'h3'; name: string }) {
  const advice = useSkillAdvice(name);
  const { isReady, of } = useSkillTests();
  const { results, tests } = of(name);
  if (!advice) return null;
  return (
    <>
      <SkillAnswer advice={advice} heading={heading} results={results} tests={tests} />
      <FactList advice={advice} heading={heading} isAnswered={results.length > 0} />
      <OnEachModel heading={heading} seen={advice.seen} />
      {advice.seen.length > 0 ? <MissedRequests heading={heading} name={name} /> : null}
      {isReady && results.length === 0 ? (
        <SkillNotTested heading={heading} canTest={advice.can_test} name={name} tests={tests} />
      ) : null}
    </>
  );
}

/** The reason for the group of the skill first, and what to do about each. */
export function FactList({
  advice,
  heading,
  isAnswered,
}: {
  advice: CodingSkillAdvice;
  heading: 'h2' | 'h3';
  /** The part "Does it help?" shows the results of tests, and what to do about them. */
  isAnswered: boolean;
}) {
  const facts = advice.facts.filter(({ kind }) => !isAnswered || !kind.startsWith('test_'));
  if (facts.length === 0 && advice.files.length === 0) return null;
  const agents = new Set(facts.map(({ agent }) => agent));
  return (
    <div>
      {facts.length > 0 ? (
        <>
          <Label as={heading} className="mb-1.5 mt-5">
            What Continua found
          </Label>
          <ul aria-label="What Continua found" className="m-0 list-none p-0">
            {facts.map((fact) => (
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
        </>
      ) : null}
      {advice.files.length > 0 ? (
        <p
          className={`m-0 font-mono text-xs text-fg-3 [overflow-wrap:anywhere] ${facts.length > 0 ? 'mt-2' : 'mt-5'}`}
        >
          {advice.files.join(', ')}
        </p>
      ) : null}
    </div>
  );
}

/** In how many sessions of each model the skill was opened. A session counts for its main model. */
export function OnEachModel({
  heading,
  seen,
}: {
  heading: 'h2' | 'h3';
  seen: CodingSkillAdvice['seen'];
}) {
  const modelColor = useModelColor();
  const rows = seen.flatMap(({ agent, models }) => models.map((on) => ({ agent, ...on })));
  if (rows.length === 0) return null;
  return (
    <section aria-label="Models">
      <Label as={heading} className="mt-5">
        Opened on each model, all time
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
