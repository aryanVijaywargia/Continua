import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import type { CodingExtension, CodingSkillAdvice } from '../../../api/coding';
import {
  BackLink,
  Card,
  InBar,
  Label,
  MAIN_ACTION,
  PAGE,
  Sentence,
  STACK,
  TEXT_LINK,
  Waiting,
} from '../kit';
import { NotHere } from '../NotHere';
import { useCodingSkills } from '../queries';
import { SessionsWith } from '../sessions/SessionsWith';
import { CopyForAgent, Fold } from '../simple';
import { useAllTime, useCodingView } from '../view';
import { AGENT_NAMES, modelName, PATHS, plural, proofPath } from '../words';
import { MissedRequests } from './MissedRequests';
import { OnEachModel } from './SkillModelsOf';
import { Command, PRICE, ResultPicture, SkillResults, WithTest } from './SkillTests';
import { askForTest, requestFor, usedText } from './skillWords';
import { ADVICE, chipOfNow, useSkillTests, type SkillResult, type TestsOfSkill } from './testWords';
import { slotsOf, usesIn } from './uses';
import { useEver } from './useEver';
import { Spark } from './UseList';

/** What is so for one skill, and the one thing to do. The proof is behind closed lines. */
export function SkillPage({ isBeside = false, name }: { isBeside?: boolean; name: string }) {
  const list = useCodingSkills(useAllTime());
  const { everOf, isPending } = useEver();
  const { period } = useCodingView();
  const { isReady, of } = useSkillTests();
  const advice = list.data?.skills.find((skill) => skill.name === name);
  const ever = everOf({ kind: 'skill', name });
  const found = of(name);
  const isWaiting = list.isPending || isPending || !isReady;

  if (!isWaiting && !advice && !ever && found.tests.length === 0) {
    return (
      <NotHere title={name} linkLabel="All skills" linkTo={PATHS.skills}>
        No session that you are looking at has this skill. Choose more projects at the top.
      </NotHere>
    );
  }
  const Title = isBeside ? 'h2' : 'h1';
  const page = isWaiting ? (
    <Waiting className="h-[380px]" />
  ) : (
    <>
      <Card label={`The skill ${name}`} className="!px-5 !pb-6 !pt-5">
        <Title className="m-0 font-mono text-[13px] font-medium text-fg-2 [overflow-wrap:anywhere]">
          {name}
        </Title>
        <Verdict advice={advice} ever={ever} found={found} name={name} />
      </Card>
      {found.results.length > 0 ? (
        <Fold title="The test" note={noteOf(found.results[0])}>
          <SkillResults advice={advice} results={found.results} tests={found.tests} />
        </Fold>
      ) : null}
      {ever || advice?.seen.length ? (
        <Fold title="How it is used" note={advice ? usedText(advice) : undefined}>
          {ever && ever.uses > 0 ? <UseOverTime ever={ever} /> : null}
          {advice ? <OnEachModel seen={advice.seen} /> : null}
          {ever && ever.uses > 0 ? (
            <SessionsWith extension={ever} isAllTime={period !== 'all'} />
          ) : null}
          {advice && advice.seen.length > 0 ? <MissedRequests heading="h3" name={name} /> : null}
        </Fold>
      ) : null}
      {advice && advice.files.length > 0 ? (
        <p className="m-0 px-1 pt-1 font-mono text-xs leading-[1.7] text-fg-3 [overflow-wrap:anywhere]">
          {advice.files.join(', ')}
        </p>
      ) : null}
    </>
  );
  if (isBeside) return <div className={STACK}>{page}</div>;
  return (
    <div className={`${PAGE} ${STACK}`}>
      <InBar>
        <BackLink to={PATHS.skills}>All skills</BackLink>
      </InBar>
      {page}
    </div>
  );
}

const noteOf = ({ model, runs }: SkillResult) => `${plural(runs, 'run')} with ${modelName(model)}`;

function UseOverTime({ ever }: { ever: CodingExtension }) {
  const slots = slotsOf([ever], 'all', undefined);
  return (
    <section aria-label="Use over time">
      <Spark color="var(--series-1)" height={48} values={usesIn(ever, slots)} />
      <div className="mt-1 flex justify-between text-[11px] text-fg-3">
        <span>{slots.slots[0]?.label}</span>
        <span>{slots.slots.at(-1)?.label}</span>
      </div>
    </section>
  );
}

/** The answer, why, and what to do. */
function Says({ children, title, why }: { children?: ReactNode; title: string; why?: ReactNode }) {
  return (
    <>
      <p className="m-0 mt-1.5 text-[21px] font-semibold leading-[1.3] tracking-[-0.015em]">
        {title}
      </p>
      {why ? (
        <div className="mt-1.5 max-w-[70ch] text-[15px] leading-[1.5] text-fg-2 [overflow-wrap:anywhere]">
          {why}
        </div>
      ) : null}
      {children}
    </>
  );
}

/** What the person says to their agent, in view before they copy it. */
const Prompt = ({ text }: { text: string }) => (
  <div className="mt-4 max-w-[640px]">
    <Label as="h3">Paste this to your agent</Label>
    <p className="m-0 mb-3 mt-1.5 whitespace-pre-line rounded-[8px] border border-line bg-soft px-3 py-2.5 text-xs leading-[1.5] text-fg-2 [overflow-wrap:anywhere]">
      {text}
    </p>
    <CopyForAgent main text={text} />
  </div>
);

const Actions = ({ children }: { children: ReactNode }) => (
  <div className="mt-4 flex flex-wrap items-center gap-x-4 gap-y-2.5">{children}</div>
);

function Verdict({
  advice,
  ever,
  found: { results, tests },
  name,
}: {
  advice?: CodingSkillAdvice;
  ever?: CodingExtension;
  found: TestsOfSkill;
  name: string;
}) {
  const fact = advice?.facts[0];
  if (advice && fact && advice.group === 'fix') {
    const several = new Set(advice.facts.map(({ agent }) => agent)).size > 1;
    return (
      <Says
        title="This skill needs a repair."
        why={
          <>
            {several ? `${AGENT_NAMES[fact.agent]}: ` : ''}
            <Sentence>{fact.says}</Sentence>
          </>
        }
      >
        {fact.proof?.[0] ? (
          <Link to={proofPath(fact.proof[0])} className={`mt-1 inline-block ${TEXT_LINK}`}>
            See it in a session
          </Link>
        ) : null}
        <Prompt text={requestFor(fact.kind, [advice])} />
      </Says>
    );
  }
  const current = results.filter(({ skill_changed, verdict }) => verdict && !skill_changed);
  if (current.length > 0) return <Tested advice={advice} results={current} />;

  const started = tests.find(({ state }) => state === 'started');
  const waiting = started ?? tests.find(({ state }) => state === 'over' || state === 'ready');
  if (waiting) {
    return (
      <Says title={started ? 'The test is not finished.' : 'The test is ready to start.'}>
        <div className="mt-1.5 max-w-[70ch] leading-[1.5] text-fg-2">
          <WithTest test={waiting} />
        </div>
      </Says>
    );
  }
  const broken = tests.find(({ state }) => state === 'invalid');
  if (broken) {
    return (
      <Says title="Its test can’t start.">
        <div className="mt-1.5 max-w-[70ch] leading-[1.5] text-fg-2">
          <WithTest test={broken} />
        </div>
      </Says>
    );
  }
  if (results.length > 0) {
    return (
      <Says
        title="Nobody knows if it still helps."
        why="The skill was changed after its test, so the result can be wrong now."
      >
        {results[0].again ? (
          <div className="mt-4 max-w-[640px]">
            <Label as="h3">Test it again in a terminal</Label>
            <Command text={results[0].again} />
          </div>
        ) : null}
      </Says>
    );
  }
  if (!advice || !fact) {
    const uses = ever?.uses ?? 0;
    return (
      <Says
        title="Nothing to do."
        why={
          uses > 0
            ? `It was opened ${plural(uses, 'time')}. It comes with your agent, or it is gone.`
            : 'It comes with your agent, or it is gone.'
        }
      />
    );
  }
  if (fact.kind === 'unused') {
    return (
      <Says title="No session used this skill." why={<Sentence>{fact.do ?? fact.says}</Sentence>}>
        {advice.clean_up ? (
          <Actions>
            <Link to={PATHS.cleanUp} className={MAIN_ACTION}>
              Switch it off in Clean up
            </Link>
          </Actions>
        ) : null}
      </Says>
    );
  }
  if (fact.kind === 'not_tested') {
    return (
      <Says
        title="Nobody knows yet if this skill helps."
        why={`${usedText(advice)}. That does not show that it helps. Only a test can.`}
      >
        {advice.can_test ? (
          <HowToTest name={name} />
        ) : (
          <p className="m-0 mt-3 max-w-[70ch] text-fg-3">
            Continua can’t test it yet, because it belongs to a plugin or to Codex.
          </p>
        )}
      </Says>
    );
  }
  return (
    <>
      <Says title="Nothing to do." why={<Sentence>{fact.says}</Sentence>} />
      {fact.kind === 'in_use' && advice.can_test ? (
        <Actions>
          <CopyForAgent text={askForTest(name)} what="write a test" />
          <span className="text-xs text-fg-3">to test if it helps</span>
        </Actions>
      ) : null}
    </>
  );
}

const TITLES: Record<NonNullable<SkillResult['verdict']>['word'], string> = {
  helps: 'Keep this skill.',
  hurts: 'Remove this skill.',
  not_needed: 'You may not need this skill.',
  cant_tell: 'The test gave no clear answer.',
  not_tested: 'The test gave no clear answer.',
};
const WHYS: typeof TITLES = {
  helps: 'In the test, the results were better with it.',
  hurts: 'In the test, the results were worse with it.',
  not_needed: 'In the test, the results were as good without it.',
  cant_tell: 'The difference was too small to say if it helps.',
  not_tested: '',
};

function Tested({
  advice,
  results,
}: {
  advice?: CodingSkillAdvice;
  results: readonly SkillResult[];
}) {
  const [best] = results;
  const verdict = best.verdict!;
  const { word } = verdict;
  const differs = chipOfNow(results)?.text === 'Differs';
  const kind = word === 'hurts' ? 'test_hurts' : word === 'not_needed' ? 'test_not_needed' : null;
  return (
    <Says
      title={differs ? 'It depends on the model.' : TITLES[word]}
      why={
        differs
          ? results.map((result) => (
              <div key={result.label}>
                {result.label}: {ADVICE[result.verdict!.advice]}
              </div>
            ))
          : WHYS[word] || verdict.says[0]
      }
    >
      <div className="mt-4 max-w-[560px]">
        <Label as="h3" className="mb-1.5">
          {verdict.small ? 'Tasks of the test' : 'Runs with a right result'}
        </Label>
        <ResultPicture verdict={verdict} />
      </div>
      {kind && advice && !differs ? <Prompt text={requestFor(kind, [advice])} /> : null}
    </Says>
  );
}

function HowToTest({ name }: { name: string }) {
  return (
    <ol className="m-0 mt-4 max-w-[640px] list-none space-y-3.5 p-0">
      <Step number={1} title="Your agent writes the test">
        <Command isWords text={askForTest(name)} />
      </Step>
      <Step number={2} title="You start it in a terminal">
        <p className="m-0 text-fg-2">
          Your agent tells you the command. It does about 8 small tasks with the skill and without
          it, which takes 8 to 24 runs. {PRICE}
        </p>
      </Step>
    </ol>
  );
}

const Step = ({
  children,
  number,
  title,
}: {
  children: ReactNode;
  number: number;
  title: string;
}) => (
  <li className="flex gap-3">
    <span
      aria-hidden="true"
      className="flex h-[22px] w-[22px] shrink-0 items-center justify-center rounded-full bg-sel text-xs font-medium"
    >
      {number}
    </span>
    <div className="min-w-0 leading-[1.5]">
      <span className="font-medium">{title}</span>
      {children}
    </div>
  </li>
);
