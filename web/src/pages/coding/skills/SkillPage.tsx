import { useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import type { CodingExtension, CodingSkillAdvice } from '../../../api/coding';
import {
  BackLink,
  Card,
  InBar,
  Label,
  LoadError,
  MAIN_ACTION,
  PAGE,
  QUIET_ACTION,
  Sentence,
  STACK,
  TEXT_LINK,
  Waiting,
} from '../kit';
import { NotHere } from '../NotHere';
import { useCodingSkills } from '../queries';
import { isOfPlugin, SERVERS_OFF } from '../suggestions/toDo';
import { SessionsWith } from '../sessions/SessionsWith';
import { CopyForAgent, Fold } from '../simple';
import { useAllTime } from '../view';
import {
  AGENT_NAMES,
  modelName,
  plural,
  proofPath,
  skillsPath,
  SWITCH_OFF,
  toDoPath,
} from '../words';
import { MissedRequests } from './MissedRequests';
import { OnEachModel } from './SkillModelsOf';
import { Command, PRICE, ResultPicture, SkillResults, WithTest } from './SkillTests';
import { askForTest, faultsOf, requestFor, usedText } from './skillWords';
import {
  ADVICE,
  answerOf,
  isOutdated,
  useSkillTests,
  waitingOf,
  type SkillResult,
  type TestAnswer,
  type TestsOfSkill,
} from './testWords';
import { ConnectLink } from '../work/ConnectHelper';
import { priceOf, useHelper } from '../work/helper';
import { RepairButton, RepairPanel, SkillNotInGit } from '../work/Repair';
import { repairKindOf, useRepairOf } from '../work/repairs';
import { SetupButton } from '../work/SetupButton';
import { WritesInto } from '../work/WritesInto';
import { slotsOf, usesIn } from './uses';
import { useEver } from './useEver';
import { useKeepList } from '../useKeepList';
import { useShow } from '../useShow';
import { Spark } from './UseList';

/** What is so for one skill, and the one thing to do. The proof is behind closed lines. */
export function SkillPage({ isBeside = false, name }: { isBeside?: boolean; name: string }) {
  const show = useShow();
  const keep = useKeepList();
  const list = useCodingSkills(useAllTime());
  const { everOf, isPending } = useEver();
  const { failed, isReady, of } = useSkillTests();
  const advice = list.data?.skills.find((skill) => skill.name === name);
  const ever = everOf({ kind: 'skill', name });
  const found = of(name);
  const isWaiting = list.isPending || isPending || !isReady;

  if (!isWaiting && !advice && !ever && found.tests.length === 0) {
    return (
      <NotHere title={name} linkLabel="Skills" linkTo={keep(skillsPath(show))}>
        No session that you are looking at has this skill. Choose more projects at the top.
      </NotHere>
    );
  }
  const Title = isBeside ? 'h2' : 'h1';
  const page = failed ? (
    <LoadError
      title="Could not load what is known about this skill."
      error={failed.error}
      onRetry={failed.retry}
    />
  ) : isWaiting ? (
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
        <Fold isPlain title="The test" note={noteOf(found.results[0])}>
          <SkillResults advice={advice} results={found.results} tests={found.tests} />
        </Fold>
      ) : null}
      {ever || advice?.seen.length ? (
        <Fold isPlain title="How it is used" note={advice ? usedText(advice) : undefined}>
          {ever && ever.uses > 0 ? <UseOverTime ever={ever} /> : null}
          {advice ? <OnEachModel seen={advice.seen} /> : null}
          {ever && ever.uses > 0 ? <SessionsWith extension={ever} /> : null}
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
        <BackLink to={keep(skillsPath(show))}>Skills</BackLink>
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
      <h2 className="m-0 mt-1.5 text-[21px] font-semibold leading-[1.3] tracking-[-0.015em]">
        {title}
      </h2>
      {why ? (
        <div className="mt-1.5 max-w-[70ch] text-[15px] leading-[1.5] text-fg-2 [overflow-wrap:anywhere]">
          {why}
        </div>
      ) : null}
      {children}
    </>
  );
}

const PromptText = ({ text }: { text: string }) => (
  <p className="m-0 mt-1.5 whitespace-pre-line rounded-[8px] border border-line bg-soft px-3 py-2.5 text-xs leading-[1.5] text-fg-2 [overflow-wrap:anywhere]">
    {text}
  </p>
);

/** What Continua can do itself, and the prompt for the person who wants another agent to do it. */
function Do({ children, note, text }: { children: ReactNode; note: ReactNode; text: string }) {
  const [isOpen, setIsOpen] = useState(false);
  return (
    <div className="mt-4 max-w-[640px]">
      <div className="flex flex-wrap items-center gap-2">
        {children}
        <button
          type="button"
          aria-expanded={isOpen}
          className={QUIET_ACTION}
          onClick={() => setIsOpen(!isOpen)}
        >
          Use another agent
        </button>
      </div>
      <p className="m-0 mt-2 text-xs leading-[1.5] text-fg-3">{note}</p>
      {isOpen ? (
        <div className="mt-3">
          <Label as="h3">Paste this to your agent</Label>
          <PromptText text={text} />
          <div className="mt-2.5">
            <CopyForAgent text={text} />
          </div>
        </div>
      ) : null}
    </div>
  );
}

/** Lets the agent of the person repair the skill here, or gives them the words for it. */
function RepairIt({ kind, name, text }: { kind: string; name: string; text: string }) {
  const { helper, isReady, name: helperName } = useHelper();
  const repair = useRepairOf([name]);
  const canDo = repairKindOf(kind);
  if (repair) {
    return (
      <RepairPanel repair={repair}>
        <CopyForAgent quiet text={text} />
      </RepairPanel>
    );
  }
  if (helper && isReady && canDo) {
    return (
      <Do
        note={
          <>
            {`${helperName} does the work and shows you the change before it is saved. ${priceOf(helper)}`}
            <SkillNotInGit name={name} />
          </>
        }
        text={text}
      >
        <RepairButton main kind={canDo} label="Repair it" skills={[name]} />
      </Do>
    );
  }
  return (
    <div className="mt-4 max-w-[640px]">
      <Label as="h3">Paste this to your agent</Label>
      <PromptText text={text} />
      <div className="mt-3 flex flex-wrap items-center gap-2">
        <CopyForAgent main text={text} />
        {helper && !isReady && canDo ? <ConnectLink helper={helper} /> : null}
      </div>
    </div>
  );
}

const SwitchOff = ({
  files = [],
  main = false,
  name,
  text,
}: {
  /** Those that change. */
  files?: readonly string[];
  main?: boolean;
  name: string;
  text: string;
}) => (
  <Do
    note={
      <>
        New sessions start without it, in all your projects. Its files stay, and you can bring it
        back. <WritesInto files={files} />
      </>
    }
    text={text}
  >
    <SetupButton
      action="switch_off_skills"
      done={`${name} is switched off.`}
      ids={[name]}
      label="Switch it off"
      main={main}
    />
  </Do>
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
  const answer = answerOf(results);
  const started = tests.find(({ state }) => state === 'started');
  if (advice && fact && advice.group === 'fix') {
    const several = new Set(advice.facts.map(({ agent }) => agent)).size > 1;
    const removal = removalOf(answer);
    const waitsFor = waitingOf({ results, tests });
    return (
      <>
        <Says
          title="This skill needs a repair."
          why={faultsOf(advice).map(({ agent, proof, says }) => (
            <p key={agent + says} className="m-0 mt-1 first:mt-0">
              {several ? `${AGENT_NAMES[agent]}: ` : ''}
              <Sentence>{says}</Sentence>{' '}
              {proof?.[0] ? (
                <Link to={proofPath(proof[0])} className={`whitespace-nowrap text-sm ${TEXT_LINK}`}>
                  See it in a session
                </Link>
              ) : null}
            </p>
          ))}
        >
          <RepairIt kind={fact.kind} name={name} text={requestFor(fact.kind, [advice])} />
        </Says>
        {removal ? (
          <div className="mt-6 border-t border-line pt-4">
            <p className="m-0 max-w-[70ch] leading-[1.5]">
              Or do without it. {WHYS[answer!.from.verdict.word]}
            </p>
            <SwitchOff files={advice.off_files} name={name} text={requestFor(removal, [advice])} />
          </div>
        ) : null}
        {waitsFor ? (
          <div className="mt-6 max-w-[70ch] border-t border-line pt-4 leading-[1.5] text-fg-2">
            <WithTest test={waitsFor} />
          </div>
        ) : null}
      </>
    );
  }
  if (answer) return <Tested advice={advice} answer={answer} results={results} />;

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
  if (isOutdated(results)) {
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
            ? `It was opened ${plural(uses, 'time')}. It comes with your agent, is switched off, or is gone.`
            : 'It comes with your agent, is switched off, or is gone.'
        }
      />
    );
  }
  if (fact.kind === 'unused') {
    return (
      <Says title="No session used this skill." why={<Sentence>{fact.do ?? fact.says}</Sentence>}>
        {advice.clean_up ? (
          <Actions>
            <Link
              to={
                isOfPlugin(advice) ? toDoPath('tools', SERVERS_OFF) : toDoPath('skills', SWITCH_OFF)
              }
              className={MAIN_ACTION}
            >
              {isOfPlugin(advice) ? 'Switch the plugin off' : 'Switch it off'}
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
            Continua can’t test it yet, because it is a command, or belongs to a plugin or to Codex.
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
  hurts: 'Switch this skill off.',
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

/** The words for the agent when the skill can go. */
const removalOf = (answer?: TestAnswer) =>
  answer?.is === 'hurts' ? 'test_hurts' : answer?.is === 'not_needed' ? 'test_not_needed' : null;

function Tested({
  advice,
  answer,
  results,
}: {
  advice?: CodingSkillAdvice;
  answer: TestAnswer;
  results: readonly SkillResult[];
}) {
  const { label, verdict } = answer.from;
  const removal = removalOf(answer);
  return (
    <Says
      title={answer.is === 'differs' ? 'It depends on the model.' : TITLES[answer.is]}
      why={
        answer.is === 'differs'
          ? results.map((result) =>
              result.verdict && !result.skill_changed ? (
                <div key={result.label}>
                  {result.label}: {ADVICE[result.verdict.advice]}
                </div>
              ) : null
            )
          : WHYS[answer.is] || verdict.says[0]
      }
    >
      <div className="mt-4 max-w-[560px]">
        <Label as="h3" className="mb-1.5">
          {verdict.small ? 'Tasks of the test' : 'Runs with a right result'}
          {results.length > 1 ? `, ${label}` : ''}
        </Label>
        <ResultPicture verdict={verdict} />
      </div>
      {removal && advice ? (
        <SwitchOff
          main
          files={advice.off_files}
          name={advice.name}
          text={requestFor(removal, [advice])}
        />
      ) : null}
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
