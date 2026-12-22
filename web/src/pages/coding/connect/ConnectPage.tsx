import { useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { CopyButton } from '../../../components/CopyButton';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  Code,
  MAIN_ACTION,
  PAGE,
  PageTitle,
  Planned,
  SectionTitle,
  Segmented,
  TEXT_LINK,
} from '../kit';
import { useCodingStatus } from '../queries';
import { AGENT_NAMES, PATHS } from '../words';
import { AGENTS, commandFor, type ConnectAgent } from './agents';

/** How a coding agent can ask Continua by itself. */
export function ConnectPage() {
  useDocumentTitle('Connect an agent');
  const { data: status } = useCodingStatus();
  const [agent, setAgent] = useState<ConnectAgent>('claude_code');
  const { ask, name, prompts } = AGENTS[agent];
  const read = (status?.agents ?? [])
    .filter(({ consented }) => consented)
    .map((source) => AGENT_NAMES[source.agent]);
  return (
    <div className={PAGE}>
      <PageTitle lead="You should not have to read logs. Your coding agent can ask Continua what went wrong before, which skills are really used and what to change. These pages show you the same things.">
        Connect an agent
      </PageTitle>
      <div className="mt-5">
        <Segmented
          label="Your coding agent"
          value={agent}
          onChange={setAgent}
          options={[
            { value: 'claude_code', label: 'Claude Code' },
            { value: 'codex', label: 'Codex' },
          ]}
        />
      </div>
      <ol className="m-0 mt-5 list-none p-0">
        <Step number={1} title="Run this once in a terminal">
          <ToCopy label="Copy the command">{commandFor(agent, window.location)}</ToCopy>
          <p className="m-0 mt-2.5 max-w-[72ch] leading-[1.5] text-fg-2">
            It adds Continua to {name} for all your projects. Your terminal has to know the program{' '}
            <Code>continua</Code>. If it does not, write the full path of the program after{' '}
            <Code>--</Code> in its place. If you start Continua with your own{' '}
            <Code>CONTINUA_HOME</Code>, add <Code>--env CONTINUA_HOME=…</Code> before{' '}
            <Code>--</Code>, so that both use the same data.
          </p>
        </Step>
        <Step number={2} title="Ask for a first check-up">
          <p className="m-0 mb-2.5 max-w-[72ch] leading-[1.5] text-fg-2">
            Start {name} again in the folder of a project, and send it this:
          </p>
          <ToCopy label="Copy the message">{ask}</ToCopy>
        </Step>
        <Step
          number={3}
          title={read.length > 0 ? 'Continua looks at the project' : 'Say yes or no'}
        >
          <p className="m-0 max-w-[72ch] leading-[1.5] text-fg-2">
            {read.length > 0 ? (
              <>
                You let Continua read the sessions of {read.join(' and ')} already, so it does not
                ask again. To end that, delete all sessions in the <SettingsLink />.
                {read.includes(name) ? null : (
                  <>
                    {' '}
                    It does not read those of {name}, unless you allow it in the <SettingsLink />.
                  </>
                )}
              </>
            ) : (
              <>
                {name} shows you a question from Continua: may it read the past sessions of this
                project? Without your yes it reads nothing. An agent that cannot show the question
                sends you to the <SettingsLink />, where you can also take a yes back. A project
                that you allowed before gets no question.
              </>
            )}{' '}
            Then your agent tells you what came back most, and what you can ask next.
          </p>
        </Step>
        <Step number={4} title="After that, ask in your own words">
          <ul className="m-0 list-none p-0">
            {QUESTIONS.map(({ prompt, text }) => (
              <li
                key={text}
                className="flex flex-wrap items-baseline gap-x-4 gap-y-0.5 border-b border-line py-2 first:pt-0 last:border-0"
              >
                <span className="min-w-0 flex-[1_1_300px]">“{text}”</span>
                {prompts && prompt ? (
                  <span className="text-[13px] text-fg-3">
                    or <Code>{`/mcp__continua__${prompt}`}</Code>
                  </span>
                ) : null}
              </li>
            ))}
          </ul>
        </Step>
      </ol>
      <section aria-labelledby="when" className="mt-8">
        <SectionTitle id="when">When your agent asks Continua by itself</SectionTitle>
        <p className="m-0 mt-1.5 max-w-[72ch] leading-[1.5] text-fg-2">
          Continua tells your agent to ask in these cases, and not at the start of every task. The
          agent decides.
        </p>
        <Facts
          facts={[
            ['A command failed twice', 'It asks how that command went before, and what worked.'],
            ['A command is costly or risky', 'It asks first if you refused it, or if it failed.'],
            [
              'Past work can help',
              'You ask about it, or the agent looks for how something was solved before.',
            ],
          ]}
        />
      </section>
      <section aria-labelledby="sees" className="mt-9">
        <SectionTitle id="sees">What your agent can see and do</SectionTitle>
        <Facts
          facts={[
            [
              'Only the project it works in',
              'Of your other projects it gets numbers, models, and the skills and servers that this project has too.',
            ],
            [
              'What it looks up goes to its model',
              'Continua itself sends your sessions nowhere, and masks secrets that it knows.',
            ],
            [
              'It suggests, and you decide',
              'Continua never changes your files. It tells your agent to wait for your yes, and the approvals of your agent stay as they are.',
            ],
          ]}
        />
      </section>
      <section aria-labelledby="later" className="mt-9">
        <h2 id="later" className="m-0 flex items-center gap-2 text-base font-bold">
          Not built yet <Planned />
        </h2>
        <p className="m-0 mt-1.5 max-w-[72ch] leading-[1.5] text-fg-2">
          Your agent tests the skills of a project on the model that you use, and says first how
          many runs that takes. And you can say yes to a change here, not only in your agent.
        </p>
      </section>
    </div>
  );
}

const QUESTIONS: ReadonlyArray<{ text: string; prompt?: string }> = [
  { text: 'What went wrong in this project lately?', prompt: 'what_went_wrong' },
  { text: 'How can I use fewer tokens here?', prompt: 'save_tokens' },
  { text: 'Which skills and servers can I switch off?', prompt: 'test_skills' },
  { text: 'How did we solve this error before?' },
];

function SettingsLink() {
  return (
    <Link to={PATHS.settings} className={TEXT_LINK}>
      settings
    </Link>
  );
}

function ToCopy({ children, label }: { children: string; label: string }) {
  return (
    <div className="flex flex-wrap items-center gap-2.5">
      <pre className="m-0 min-w-0 flex-[0_1_auto] whitespace-pre-wrap break-words rounded-[7px] border border-line bg-soft px-4 py-2.5 font-mono text-[13px] leading-[1.55]">
        {children}
      </pre>
      <CopyButton
        bare
        value={children}
        idleLabel={label}
        successLabel="Copied"
        errorLabel="Could not copy"
        className={`min-w-[150px] ${MAIN_ACTION}`}
      />
    </div>
  );
}

function Facts({ facts }: { facts: ReadonlyArray<readonly [title: string, text: string]> }) {
  return (
    <dl className="m-0 mt-3 grid gap-x-10 gap-y-5 md:grid-cols-3">
      {facts.map(([title, text]) => (
        <div key={title}>
          <dt className="font-bold">{title}</dt>
          <dd className="m-0 mt-0.5 leading-[1.5] text-fg-2">{text}</dd>
        </div>
      ))}
    </dl>
  );
}

function Step({ children, number, title }: { children: ReactNode; number: number; title: string }) {
  return (
    <li className="flex gap-4 border-t border-line py-5">
      <span
        aria-hidden="true"
        className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-fg text-sm font-bold text-ground"
      >
        {number}
      </span>
      <div className="min-w-0 flex-1">
        <h2 className="m-0 mb-2 pt-0.5 text-base font-bold">{title}</h2>
        {children}
      </div>
    </li>
  );
}
