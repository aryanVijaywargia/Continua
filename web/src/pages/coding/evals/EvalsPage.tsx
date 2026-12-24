import { useState } from 'react';
import { Hourglass, Scale } from 'lucide-react';
import { Link } from 'react-router-dom';
import type { CodingFinding, CodingSkillTest } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  LoadError,
  PAGE,
  PageTitle,
  QUIET_ACTION,
  SECOND_ACTION,
  STACK,
  TEXT_LINK,
  Waiting,
} from '../kit';
import { ProjectIcon } from '../ProjectIcon';
import { fullName, useProjectLook } from '../projectLook';
import { useCodingSkills } from '../queries';
import { Answer, Block, Fold, Item, Purpose, type Mark } from '../simple';
import { ResultPicture } from '../skills/SkillTests';
import { ADVICE, answerOf, useSkillTests, waitingOf, type TestsOfSkill } from '../skills/testWords';
import { SKILL_TESTS } from '../suggestions/toDo';
import { useSuggestions } from '../suggestions/useSuggestions';
import { useAllTime } from '../view';
import { draftPath, findingTitle, plural, skillPath, toDoPath } from '../words';

/** So many are in view before the person asks for more. */
const FIRST = 6;

/** What was measured, and what the person can do with the answer. */
export function EvalsPage() {
  useDocumentTitle('Evals');
  const { all, failed, isReady } = useSkillTests();
  const advice = useCodingSkills(useAllTime());
  const { findingsQuery, openFindings } = useSuggestions();
  const drafts = openFindings.filter(
    ({ drafts: kinds, drafts_off }) => !drafts_off && kinds.includes('eval')
  );
  const toTest =
    advice.data?.skills.filter(({ can_test, group }) => can_test && group === 'worth_a_test') ?? [];
  const waiting = all.flatMap((one) => {
    const test = waitingOf(one);
    return test ? [{ name: one.name, test }] : [];
  });
  const tested = all
    .filter(({ results }) => results.some(({ verdict }) => verdict))
    .sort((a, b) => ORDER.indexOf(nowOf(a).mark) - ORDER.indexOf(nowOf(b).mark));
  const untested = toTest.filter(
    ({ name }) => ![...waiting, ...tested].some((one) => one.name === name)
  );

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Evals</PageTitle>
      <Purpose
        of="evals"
        more="An eval does the same work with a skill and without it, and compares the results."
      >
        Which skills make the work better?
      </Purpose>
      {failed ? (
        <LoadError
          title="Could not load the tests of your skills."
          error={failed.error}
          onRetry={failed.retry}
        />
      ) : !isReady ? (
        <Waiting className="h-[320px]" />
      ) : (
        <>
          <Answer>
            {tested.length > 0
              ? `${plural(tested.length, 'skill')} tested: ${countsOf(tested)}`
              : 'No skill is tested yet'}
          </Answer>
          {waiting.length > 0 ? (
            <Block icon={Hourglass} title="Not finished" note="These tests have no answer yet.">
              {waiting.map(({ name, test }) => (
                <Unfinished key={name} name={name} test={test} />
              ))}
            </Block>
          ) : null}
          {tested.length > 0 ? (
            <Block
              icon={Scale}
              title="Results"
              note="How often the result was right, with the skill and without it."
            >
              {tested.map((one) => (
                <Result key={one.name} tested={one} />
              ))}
            </Block>
          ) : null}
          {untested.length > 0 ? (
            <p className="m-0 px-1 py-1 text-fg-2">
              {plural(untested.length, tested.length + waiting.length > 0 ? 'more skill' : 'skill')}{' '}
              {untested.length === 1 ? 'is' : 'are'} used often and not tested.{' '}
              <Link to={toDoPath('skills', SKILL_TESTS)} className={TEXT_LINK}>
                {untested.length === 1 ? 'See it' : 'See them'} in Suggestions
              </Link>
            </p>
          ) : null}
        </>
      )}
      {findingsQuery.isError && !findingsQuery.data ? (
        <LoadError
          title="Could not load what came back in your sessions."
          error={findingsQuery.error}
          onRetry={() => void findingsQuery.refetch()}
        />
      ) : drafts.length > 0 ? (
        <Fold
          title={`${plural(drafts.length, 'more eval')} you could make`}
          note="Each checks if a problem from your sessions still happens"
        >
          <Drafts findings={drafts} />
        </Fold>
      ) : null}
    </div>
  );
}

const nowOf = ({ results }: TestsOfSkill) => {
  const answer = answerOf(results);
  if (!answer) return { mark: 'unknown', text: 'Test it again', group: 'to test again' } as const;
  if (answer.is === 'differs') return DIFFERS;
  return answer.is === 'hurts' ? REMOVE : OF_ADVICE[answer.from.verdict.advice];
};
const DIFFERS = {
  mark: 'decide',
  text: 'Depends on the model',
  group: 'to choose for each model',
} as const;
const REMOVE = { mark: 'repair', text: 'Remove it', group: 'to remove' } as const;
const OF_ADVICE: Record<keyof typeof ADVICE, { mark: Mark; text: string; group: string }> = {
  keep: { mark: 'good', text: 'Keep it', group: 'to keep' },
  drop: { mark: 'decide', text: 'You may not need it', group: 'you may not need' },
  not_sure: {
    mark: 'unknown',
    text: 'No clear answer',
    group: 'to test longer',
  },
};

/** What asks for something first. */
const ORDER: readonly Mark[] = ['repair', 'decide', 'unknown', 'good'];

/** "1 to remove, 2 to keep" */
function countsOf(tested: readonly TestsOfSkill[]): string {
  const groups = tested.map((one) => nowOf(one).group);
  return [...new Set(groups)]
    .map((group) => `${groups.filter((other) => other === group).length} ${group}`)
    .join(', ');
}

function Name({ name }: { name: string }) {
  return (
    <Link
      to={skillPath(name)}
      className="font-mono text-[12.5px] underline decoration-fg-3 underline-offset-[4px] hover:decoration-fg max-md:-my-1 max-md:inline-block max-md:py-1"
    >
      {name}
    </Link>
  );
}

function Unfinished({ name, test }: { name: string; test: CodingSkillTest }) {
  const { most_runs, runs_done = 0, state, why } = test;
  const [says, action] =
    state === 'started'
      ? [`${plural(runs_done, 'run')} done, ${most_runs} at most.`, 'Go on with the test']
      : state === 'ready'
        ? ['The test is ready, and nobody started it.', 'Start the test']
        : state === 'over'
          ? [`The test stopped: ${why ?? 'it can’t go on'}.`, 'Start a new one']
          : [`The test can’t start: ${why}.`, 'Repair the test'];
  return (
    <Item
      mark={state === 'invalid' ? 'repair' : 'unknown'}
      title={<Name name={name} />}
      why={says}
      action={
        <Link to={skillPath(name)} className={SECOND_ACTION}>
          {action}
          <span className="sr-only">: {name}</span>
        </Link>
      }
    />
  );
}

function Result({ tested }: { tested: TestsOfSkill & { name: string } }) {
  const { mark, text } = nowOf(tested);
  const { name, results } = tested;
  const best = answerOf(results)?.from;
  return (
    <Item
      mark={mark}
      title={
        <>
          <Name name={name} />
          <span className="ml-3">{text}</span>
        </>
      }
      why={
        !best ? (
          'The skill was changed after this test.'
        ) : mark === 'repair' || mark === 'decide' ? (
          <Link to={skillPath(name)} className={TEXT_LINK}>
            {text === DIFFERS.text ? 'See each model' : 'How to remove it'}
            <span className="sr-only">: {name}</span>
          </Link>
        ) : null
      }
      action={
        best ? (
          <div className="w-[320px] max-w-full max-md:w-full">
            {results.length > 1 ? (
              <span className="mb-1 block text-xs text-fg-3">{best.label}</span>
            ) : null}
            <ResultPicture verdict={best.verdict} />
          </div>
        ) : null
      }
    />
  );
}

/** Each is a task and a check that Continua writes from what came back. */
function Drafts({ findings }: { findings: readonly CodingFinding[] }) {
  const [all, setAll] = useState(false);
  const lookOf = useProjectLook();
  const most = [...findings].sort((a, b) => b.session_count - a.session_count);
  return (
    <>
      <p className="m-0 max-w-[76ch] text-fg-2">
        Continua writes the task and the check. It can’t run them, so no result shows here.
      </p>
      <ul className="-mx-2 mb-0 mt-2 list-none p-0">
        {most.slice(0, all ? undefined : FIRST).map((finding) => (
          <li key={finding.id}>
            <Link
              to={draftPath(finding.id, 'eval')}
              className="flex min-h-[38px] items-center gap-2.5 rounded-[6px] px-2 py-1.5 hover:bg-hover"
            >
              <ProjectIcon
                name={finding.repository.name}
                tint={lookOf(finding.repository.id).tint}
              />
              <span className="min-w-0 flex-1 leading-[1.4] [overflow-wrap:anywhere]">
                {findingTitle(finding)}
              </span>
              <span className="shrink-0 text-xs text-fg-3 max-md:hidden">
                {fullName(finding.repository)}
              </span>
            </Link>
          </li>
        ))}
      </ul>
      {findings.length > FIRST && !all ? (
        <button type="button" className={`-ml-2 mt-1 ${QUIET_ACTION}`} onClick={() => setAll(true)}>
          Show {findings.length - FIRST} more
        </button>
      ) : null}
    </>
  );
}
