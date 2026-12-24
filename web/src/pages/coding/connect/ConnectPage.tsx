import { useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { CopyButton } from '../../../components/CopyButton';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  Card,
  CardHead,
  Code,
  HERO,
  MAIN_ACTION,
  PAGE,
  PageTitle,
  Planned,
  QUIET_ACTION,
  Segmented,
  Sentence,
  STACK,
  TEXT_LINK,
} from '../kit';
import { useCodingStatus } from '../queries';
import { Fold, Group, Row } from '../Row';
import { Purpose } from '../simple';
import { AGENT_NAMES, LIST, PATHS } from '../words';
import { AGENTS, commandFor, type ConnectAgent } from './agents';

/** How a coding agent can ask Continua by itself. */
export function ConnectPage() {
  useDocumentTitle('Connect an agent');
  const [agent, setAgent] = useState<ConnectAgent>('claude_code');
  const { ask, file, name, prompts } = AGENTS[agent];
  const command = commandFor(agent, window.location);
  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Connect an agent</PageTitle>
      <Purpose
        of="connect"
        more="It then looks up by itself what went wrong before, so you need not read these pages."
      >
        Let your agent ask Continua
      </Purpose>
      <div className="grid items-start gap-3 min-[1417px]:grid-cols-2">
        <div className={STACK}>
          <Card labelledBy="command" className="!px-5 !pb-5 !pt-4">
            <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 pt-1">
              <h2 id="command" className={HERO}>
                1. Connect it
              </h2>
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
            <p className="max-w-[76ch] m-0 mb-3 mt-1.5 text-fg-2">
              Run this once in a terminal, for all your projects:
            </p>
            <div className="flex flex-wrap items-center gap-2.5 rounded-[8px] border border-line-strong bg-code py-2 pl-3 pr-2">
              <code className="min-w-0 flex-[1_1_220px] font-mono text-xs leading-[1.55] text-fg [overflow-wrap:anywhere]">
                {command}
              </code>
              <Copy what="the command" text={command} className={`min-w-[72px] ${MAIN_ACTION}`} />
            </div>
            <div className="mt-1.5">
              <Fold
                summary={
                  <span>
                    If the terminal does not find <Code>continua</Code>, or you use your own{' '}
                    <Code>CONTINUA_HOME</Code>
                  </span>
                }
              >
                <p className="m-0 text-fg-2">
                  Write the full path of the program after <Code>--</Code> in the place of{' '}
                  <Code>continua</Code>. If you start Continua with your own{' '}
                  <Code>CONTINUA_HOME</Code>, add <Code>--env CONTINUA_HOME=…</Code> before{' '}
                  <Code>--</Code>, so that both use the same data.
                </p>
              </Fold>
            </div>
          </Card>

          <Example name={name} ask={ask} file={file} />
        </div>
        <div className={STACK}>
          <Group title="2. Ask your agent" note={`Start ${name} again in the folder of a project.`}>
            <Row
              title={prompts ? <Code>{ask}</Code> : ask}
              help="First, for a check-up: it says what came back most, and what you can ask next."
            >
              <Copy what={`“${ask}”`} text={ask} />
            </Row>
            {QUESTIONS.map(({ prompt, text }) => (
              <Row
                key={text}
                title={text}
                help={
                  prompts && prompt ? (
                    <>
                      or <span className="font-mono">{`/mcp__continua__${prompt}`}</span>
                    </>
                  ) : null
                }
              >
                <Copy what={`“${text}”`} text={text} />
              </Row>
            ))}
          </Group>
          <Permission name={name} />
        </div>
      </div>
      <div className="grid items-start gap-3 min-[1417px]:grid-cols-2">
        <Group
          isPlain
          title="When your agent asks Continua by itself"
          note="It decides, task by task."
        >
          <Row
            title="A command failed twice"
            help="It asks how that command went before, and what worked."
          />
          <Row
            title="A command is costly or risky"
            help="It asks first if you refused it, or if it failed."
          />
          <Row
            title="Past work can help"
            help="You ask about it, or the agent looks for how something was solved before."
          />
        </Group>

        <Group isPlain title="What your agent can see and do">
          <Row
            title="Only the project it works in"
            help="Of your other projects it gets numbers, models, and the skills and servers that this project has too."
          />
          <Row
            title="What it looks up goes to its model"
            help="Continua itself sends your sessions nowhere, and masks secrets that it knows."
          />
          <Row
            title="It suggests, and you decide"
            help="Continua changes a file only when you switch something off in Suggestions, and can bring it back. For all else it tells your agent to wait for your yes, and the approvals of your agent stay as they are."
          />
          <Row
            title="Test skills on your model, and say yes to a change here"
            help="Your agent will say first how many runs a test takes."
          >
            <Planned />
          </Row>
        </Group>
      </div>
    </div>
  );
}

const FOUND = [
  '`go test ./...` failed 18 times, and in 11 of them you did not see it.',
  'The same three commands start the database in 6 of 8 sessions.',
  '34 skills were there in every session, and nobody opened them.',
];

/** What a check-up looks like in the terminal. */
function Example({ ask, file, name }: { ask: string; file: string; name: string }) {
  return (
    <section aria-labelledby="example" className="min-w-0 px-1 pt-1">
      <CardHead id="example" title="What you get" note={`an example in ${name}`} />
      <div className="rounded-[8px] border border-line bg-code px-4 py-3 font-mono text-xs leading-[1.7]">
        <p className="m-0 text-fg">
          <span className="select-none text-accent">&gt; </span>
          {ask}
        </p>
        <p className="m-0 mt-2.5 text-fg-2">Your last 44 sessions here. Three things came back:</p>
        <ol className="m-0 mt-1 list-none p-0">
          {FOUND.map((text, index) => (
            <li key={text} className="flex gap-2.5 text-fg-2">
              <span className="select-none text-warn">{index + 1}</span>
              <span>
                <Sentence>{text}</Sentence>
              </span>
            </li>
          ))}
        </ol>
        <p className="m-0 mt-2.5 text-fg-2">
          Shall I add one line to {file} for the first one, so a failed test always shows?
        </p>
      </div>
    </section>
  );
}

const QUESTIONS: ReadonlyArray<{ text: string; prompt?: string }> = [
  { text: 'What went wrong in this project lately?', prompt: 'what_went_wrong' },
  { text: 'How can I use fewer tokens here?', prompt: 'save_tokens' },
  { text: 'Which skills and servers can I switch off?', prompt: 'clean_up' },
  { text: 'How did we solve this error before?' },
];

/** What Continua may read when the agent asks for the first time. */
function Permission({ name }: { name: string }) {
  const { data: status } = useCodingStatus();
  const read = (status?.agents ?? [])
    .filter(({ consented }) => consented)
    .map((source) => AGENT_NAMES[source.agent]);
  if (read.length === 0) {
    return (
      <Group title="Say yes or no">
        <Text>
          {name} shows you a question from Continua: may it read the past sessions of this project?
          Without your yes it reads nothing. An agent that cannot show the question sends you to the{' '}
          <SettingsLink />, where you can also take a yes back. A project that you allowed before
          gets no question.
        </Text>
      </Group>
    );
  }
  return (
    <Group isPlain title="Continua looks at the project">
      <Text>
        You let Continua read the sessions of {LIST.format(read)} already, so it does not ask again.
        To end that, delete all sessions in the <SettingsLink />.
        {read.includes(name) ? null : (
          <>
            {' '}
            It does not read those of {name}, unless you allow it in the <SettingsLink />.
          </>
        )}
      </Text>
    </Group>
  );
}

function Text({ children }: { children: ReactNode }) {
  return <p className="m-0 text-fg-2">{children}</p>;
}

function SettingsLink() {
  return (
    <Link to={PATHS.settings} className={TEXT_LINK}>
      settings
    </Link>
  );
}

function Copy({
  className = `min-w-[64px] justify-center ${QUIET_ACTION}`,
  text,
  what,
}: {
  className?: string;
  text: string;
  /** Tells the buttons of the page apart for a screen reader. */
  what: string;
}) {
  return (
    <CopyButton
      bare
      value={text}
      idleLabel={
        <>
          Copy<span className="sr-only"> {what}</span>
        </>
      }
      errorLabel="Could not copy"
      className={className}
    />
  );
}
