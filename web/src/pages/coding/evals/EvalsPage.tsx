import { useState } from 'react';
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
import { Answer, Block, Fold, Item, type Mark } from '../simple';
import { ResultPicture } from '../skills/SkillTests';
import { ADVICE, chipOfNow, useSkillTests, type TestsOfSkill } from '../skills/testWords';
import { useSuggestions } from '../suggestions/useSuggestions';
import { useAllTime } from '../view';
import { draftPath, findingTitle, PATHS, plural, skillPath } from '../words';

/** So many are in view before the person asks for more. */
const FIRST = 6;

/** What was measured, and what the person can do with the answer. */
export function EvalsPage() {
  useDocumentTitle('Evals');
  const { all, isReady } = useSkillTests();
  const advice = useCodingSkills(useAllTime());
  const { findingsQuery, openFindings } = useSuggestions();
  const drafts = openFindings.filter(
    ({ drafts: kinds, drafts_off }) => !drafts_off && kinds.includes('eval')
  );
  const toTest = advice.data?.skills.filter(({ group }) => group === 'worth_a_test') ?? [];
  const waiting = all.flatMap((one) => waitingOf(one) ?? []);
  const tested = all
    .filter(({ results }) => results.some(({ verdict }) => verdict))
    .sort((a, b) => ORDER.indexOf(nowOf(a).mark) - ORDER.indexOf(nowOf(b).mark));
  const untested = toTest.filter(({ name }) => !all.some(({ tests }) => tests[0].skill === name));

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Evals</PageTitle>
      {advice.isError && !advice.data ? (
        <LoadError
          title="Could not load the tests of your skills."
          error={advice.error}
          onRetry={() => void advice.refetch()}
        />
      ) : !isReady ? (
        <Waiting className="h-[320px]" />
      ) : (
        <>
          <Answer more="An eval does the same work with a skill and without it, and compares the results.">
            {tested.length > 0
              ? `${plural(tested.length, 'skill')} tested: ${countsOf(tested)}`
              : 'No skill is tested yet'}
          </Answer>
          {waiting.length > 0 ? (
            <Block title="Not finished">
              {waiting.map((test) => (
                <Unfinished key={test.name} test={test} />
              ))}
            </Block>
          ) : null}
          {tested.length > 0 ? (
            <Block
              title="Results"
              note="How often the result was right, with the skill and without it."
            >
              {tested.map((one) => (
                <Result key={one.tests[0].name} tested={one} />
              ))}
            </Block>
          ) : null}
          {untested.length > 0 ? (
            <p className="m-0 px-1 py-1 text-fg-2">
              {untested.length === 1
                ? '1 more skill is used often and not tested.'
                : `${untested.length} more skills are used often and not tested.`}{' '}
              <Link to={PATHS.skills} className={TEXT_LINK}>
                {untested.length === 1 ? 'See it' : 'See them'} in Skills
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
  const now = results.filter(({ skill_changed, verdict }) => verdict && !skill_changed);
  if (now.length === 0)
    return {
      mark: 'unknown',
      text: 'Test it again',
      group: 'to test again',
    } as const;
  if (chipOfNow(results)?.text === 'Differs') {
    return DIFFERS;
  }
  const { advice, word } = now[0].verdict!;
  return word === 'hurts' ? REMOVE : OF_ADVICE[advice];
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

const nameOf = ({ name, skill }: CodingSkillTest) => skill ?? name;

function Name({ test }: { test: CodingSkillTest }) {
  const name = nameOf(test);
  return (
    <Link
      to={skillPath(name)}
      className="font-mono text-[12.5px] underline decoration-fg-3 underline-offset-[4px] hover:decoration-fg max-md:-my-1 max-md:inline-block max-md:py-1"
    >
      {name}
    </Link>
  );
}

/** The test of a skill that somebody has to go on with: one that runs, or the only one there is. */
const waitingOf = ({ results, tests }: TestsOfSkill) =>
  tests.find(({ state }) => state === 'started') ??
  (results.length === 0
    ? tests.find(({ state }) => state === 'invalid' || state === 'over' || state === 'ready')
    : undefined);

function Unfinished({ test }: { test: CodingSkillTest }) {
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
      title={<Name test={test} />}
      why={says}
      action={
        <Link to={skillPath(nameOf(test))} className={SECOND_ACTION}>
          {action}
        </Link>
      }
    />
  );
}

function Result({ tested }: { tested: TestsOfSkill }) {
  const { mark, text } = nowOf(tested);
  const { results, tests } = tested;
  const best = results.find(({ skill_changed, verdict }) => verdict && !skill_changed);
  return (
    <Item
      mark={mark}
      title={
        <>
          <Name test={tests[0]} />
          <span className="ml-3">{text}</span>
        </>
      }
      why={
        !best ? (
          'The skill was changed after this test.'
        ) : mark === 'repair' || mark === 'decide' ? (
          <Link to={skillPath(nameOf(tests[0]))} className={TEXT_LINK}>
            {text === DIFFERS.text ? 'See each model' : 'How to remove it'}
          </Link>
        ) : null
      }
      action={
        best?.verdict ? (
          <div className="w-[320px] max-w-full max-md:w-full">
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
