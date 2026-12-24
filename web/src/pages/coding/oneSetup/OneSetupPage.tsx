/** Which rules of a project reach which of its agents, and one file with the rules for all of them. */

import { useId, useState, type ReactNode } from 'react';
import { Check } from 'lucide-react';
import { useNavigate, useParams } from 'react-router-dom';
import { ApiError } from '../../../api/client';
import type { CodingSharedChoices, CodingSharedSetup } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  BackLink,
  Card,
  CardHead,
  Code,
  InBar,
  LoadError,
  PAGE,
  SectionTitle,
  STACK,
  Waiting,
} from '../kit';
import { NotHere } from '../NotHere';
import { fullName } from '../projectLook';
import { useSharedSetup, useSharedSetups } from '../queries';
import { LookUp } from '../simple';
import { AGENT_NAMES, LIST, oneSetupPath, PATHS, plural } from '../words';
import { SetupButton } from '../work/SetupButton';
import { FilesAfter } from './FilesAfter';
import { RuleText, TWO } from './parts';
import { Rules } from './Rules';
import { agentWords } from './useOpenSetups';

export function OneSetupPage() {
  const { project = '' } = useParams();
  useDocumentTitle('One setup for all agents');
  const { data: setup, error, isError, refetch } = useSharedSetup(project);
  if (!setup && isError && error instanceof ApiError && error.status === 404) {
    return (
      <NotHere title="Nothing to share here" linkLabel="Suggestions" linkTo={PATHS.suggestions}>
        Continua compares the rules of a project when Claude Code and another agent that reads
        AGENTS.md, such as Codex, both had two sessions there in the last 60 days.
      </NotHere>
    );
  }
  return (
    <div className={`${PAGE} ${STACK}`}>
      <InBar>
        <BackLink to={PATHS.suggestions}>Suggestions</BackLink>
      </InBar>
      {setup ? (
        // The choices are about the rules of one project.
        <Setup key={project} setup={setup} />
      ) : isError ? (
        <LoadError
          title="Could not read the rules of this project."
          error={error}
          onRetry={() => void refetch()}
        />
      ) : (
        <Waiting className="h-[430px]" />
      )}
    </div>
  );
}

const CLAUDE = AGENT_NAMES.claude_code;
const hasNothingToDo = ({ state, trouble }: CodingSharedSetup) =>
  trouble !== undefined || state === 'tool' || state === 'shared' || state === 'gone';

function Setup({ setup }: { setup: CodingSharedSetup }) {
  const [choices, setChoices] = useState<CodingSharedChoices>({});
  return (
    <>
      <div className="flex flex-wrap items-end gap-x-6 gap-y-3 px-1 pb-1 pt-2">
        <div className="min-w-0 flex-[1_1_380px]">
          <h1 className="m-0 text-[21px] font-semibold leading-[1.3] tracking-[-0.015em] text-fg [overflow-wrap:anywhere] [text-wrap:balance]">
            {titleOf(setup)}
          </h1>
          <p className="m-0 mt-1 max-w-[76ch] text-fg-2 [text-wrap:pretty]">
            {usedText(setup)} {whyOf(setup)}
          </p>
        </div>
        <ProjectChoice setup={setup} />
      </div>
      {setup.kept ? (
        <Card label="Your decision" className="flex flex-wrap items-center gap-x-4 gap-y-2">
          <span className="min-w-0 flex-[1_1_280px] text-fg-2">
            You wanted to leave the files as they are, so Continua does not suggest it any more.
          </span>
          <SetupButton
            action="bring_back"
            ids={[setup.kept]}
            label="Suggest it again"
            done="Continua suggests it again."
          />
        </Card>
      ) : null}
      {hasNothingToDo(setup) ? (
        <Resting setup={setup} />
      ) : (
        <div className={TWO}>
          <Rules choices={choices} onChoose={setChoices} setup={setup} />
          <FilesAfter choices={choices} onSaved={() => setChoices({})} setup={setup} />
        </div>
      )}
      <AlsoThere setup={setup} />
    </>
  );
}

const usedText = ({ agents }: CodingSharedSetup) =>
  `In the last 60 days you used ${LIST.format(
    agents.map(
      ({ agent, sessions }, index) =>
        `${AGENT_NAMES[agent]} in ${index === 0 ? plural(sessions, 'session') : sessions}`
    )
  )} here.`;

function titleOf(setup: CodingSharedSetup): string {
  const { repository, rules = [], state, trouble } = setup;
  const name = fullName(repository);
  const { isOne, others } = agentWords(setup);
  if (state === 'tool') return `${name} already has one setup`;
  if (state === 'shared') {
    return setup.only_claude + setup.only_others === 0
      ? `Your agents follow the same rules in ${name}`
      : `Your agents share one file with rules in ${name}`;
  }
  if (state === 'gone') return `The shared rules of ${name} are gone`;
  if (trouble) return `Continua can’t share the rules in ${name}`;
  if (state === 'only_claude') return `${others} ${isOne ? 'gets' : 'get'} no rules in ${name}`;
  if (state === 'only_shared') return `${CLAUDE} gets no rules in ${name}`;
  if (state === 'drifted') {
    const added = rules.filter(({ in_shared, place }) => !in_shared && place === 'all').length;
    return `${plural(added, 'new rule')} ${added === 1 ? 'reaches' : 'reach'} only ${CLAUDE} in ${name}`;
  }
  return setup.only_claude + setup.only_others === 0
    ? `Your agents have the same rules two times in ${name}`
    : `Your agents follow different rules in ${name}`;
}

function whyOf(setup: CodingSharedSetup): string {
  const { all, claude_file, only_claude, only_others, state, trouble } = setup;
  const { isOne, others } = agentWords(setup);
  if (state === 'tool') return `${setup.tool} shares the files between them.`;
  if (state === 'gone') {
    return `${claude_file} loads AGENTS.md, and that file is not there. So none of your agents gets its rules.`;
  }
  if (trouble) return '';
  switch (state) {
    case 'only_claude':
      return `The rules are in ${claude_file}, and ${others} ${isOne ? 'does' : 'do'} not read that file.`;
    case 'only_shared':
      return `The rules are in AGENTS.md, and ${CLAUDE} does not read that file here.`;
    case 'drifted':
      return `Your agents shared one file, and then somebody wrote more rules into ${claude_file}.`;
    case 'two_files': {
      const alone = only_claude + only_others;
      return alone === 0
        ? 'Nothing keeps the two files the same, so the next change reaches only a part of them.'
        : `Of ${plural(all + alone, 'rule')}, ${alone} ${alone === 1 ? 'does' : 'do'} not reach all of them.`;
    }
    default:
      return '';
  }
}

const TROUBLES: Record<NonNullable<CodingSharedSetup['trouble']>, ReactNode> = {
  override: (
    <>
      This project has an <Code>AGENTS.override.md</Code>. Codex reads it in the place of{' '}
      <Code>AGENTS.md</Code>, so Codex would not see rules that go into the shared file. Move what
      is in it into <Code>AGENTS.md</Code> and delete it. Then come back to this page.
    </>
  ),
  link: (
    <>
      One of the files is a link to another place. A change here would change that place too, so
      Continua leaves it alone.
    </>
  ),
  form: (
    <>
      One of the files has something that Continua cannot take apart safely, so it leaves both
      alone. It can be a block of code or a comment that never ends, a comment in the middle of a
      text over several lines, settings between <Code>---</Code> at the start, or lines that end in
      two ways. A very long file is left alone too.
    </>
  ),
  secret: (
    <>
      A heading in <Code>CLAUDE.md</Code> has a key or a password in it. A heading goes where its
      rules go, so Continua leaves the file alone. Take the key out of it, then come back to this
      page.
    </>
  ),
};

/** For a project where Continua changes nothing now. */
function Resting({ setup }: { setup: CodingSharedSetup }) {
  const { all, claude_file, only_claude, only_others, saved, state, tool, trouble } = setup;
  if (state === 'tool') {
    return (
      <Card label={tool}>
        <SectionTitle>Continua leaves these files alone</SectionTitle>
        <p className="m-0 mt-1 max-w-[76ch] leading-[1.5] text-fg-2">
          {tool} writes the instructions of your agents in this project. If Continua changed them
          too, the two would overwrite each other. Change them with {tool}.
        </p>
      </Card>
    );
  }
  if (state === 'gone') {
    return (
      <Card label="What to do">
        <SectionTitle>
          {saved ? 'Get your rules back' : 'Put the file back, or stop loading it'}
        </SectionTitle>
        <p className="m-0 mt-1 max-w-[76ch] leading-[1.5] text-fg-2">
          {saved ? (
            'Continua still has the files from before it shared the rules, and can put them back. Or put AGENTS.md back yourself, for example from Git.'
          ) : (
            <>
              Put <Code>AGENTS.md</Code> back, for example from Git, or take the line that loads it
              out of <Code>{claude_file}</Code>.
            </>
          )}
        </p>
        <Undo saved={saved} />
      </Card>
    );
  }
  if (trouble && state !== 'shared') {
    return (
      <Card label="Why not">
        <SectionTitle>Why Continua leaves these files alone</SectionTitle>
        <p className="m-0 mt-1 max-w-[76ch] leading-[1.5] text-fg-2">{TROUBLES[trouble]}</p>
        <Undo saved={saved} />
      </Card>
    );
  }
  const alone = (setup.rules ?? []).filter(({ place }) => place === 'claude');
  return (
    <Card label="How it is now">
      <CardHead
        title={LIST.format([
          `${plural(all, 'rule')} for all agents`,
          ...(only_claude > 0 ? [`${only_claude} only for ${CLAUDE}`] : []),
          ...(only_others > 0 ? [`${only_others} only for ${agentWords(setup).others}`] : []),
        ])}
      />
      <ul className="m-0 flex list-none flex-col gap-2.5 p-0 leading-[1.5] text-fg-2">
        <Point>
          Write each new rule into <Code>AGENTS.md</Code>. All your agents read it at the start of a
          session.
        </Point>
        {saved ? (
          <>
            <Point>
              When somebody writes a rule only into <Code>{claude_file}</Code>, you see it under
              Suggestions.
            </Point>
            <Point>
              Continua put the rules into one file <DateTime relative value={saved.at} />. It did
              not commit the change.
            </Point>
          </>
        ) : null}
      </ul>
      {alone.length > 0 ? (
        <details className="mt-3">
          <summary className="cursor-pointer font-medium text-fg-2 hover:text-fg max-md:py-2">
            {plural(alone.length, 'rule')} only for {CLAUDE}
          </summary>
          <ul className="m-0 mt-1 list-none divide-y divide-line p-0">
            {alone.map(({ id, text }) => (
              <li key={id} className="py-2 leading-[1.45]">
                <RuleText>{text}</RuleText>
              </li>
            ))}
          </ul>
        </details>
      ) : null}
      <Undo saved={saved} />
    </Card>
  );
}

const Undo = ({ saved }: Pick<CodingSharedSetup, 'saved'>) =>
  saved ? (
    <div className="mt-4 flex flex-wrap gap-2">
      <SetupButton
        action="bring_back"
        ids={[saved.change]}
        label="Undo"
        done="Undone. The files are as they were before."
      />
    </div>
  ) : null;

const Point = ({ children }: { children: ReactNode }) => (
  <li className="flex gap-2.5">
    <Check aria-hidden="true" className="mt-[3px] h-3.5 w-3.5 shrink-0 text-ok" />
    <span className="max-w-[70ch]">{children}</span>
  </li>
);

/** So many folders have their name here. */
const NAMED = 5;

/** More rules of the project, which this page does not change. */
function AlsoThere({ setup: { nearby } }: { setup: CodingSharedSetup }) {
  if (!nearby) return null;
  const { folders, has_local, has_second, rule_files } = nearby;
  const more = folders.length - NAMED;
  const named = more > 1 ? folders.slice(0, NAMED) : folders;
  const lines: ReactNode[] = [];
  if (has_local) {
    lines.push(
      <>
        <Code>CLAUDE.local.md</Code> is only for you, so its rules stay there.
      </>
    );
  }
  if (has_second) {
    lines.push(
      <>
        <Code>.claude/CLAUDE.md</Code> has rules too.
      </>
    );
  }
  if (rule_files > 0) {
    lines.push(
      <>
        <Code>.claude/rules</Code> has {plural(rule_files, 'file')} with rules.
      </>
    );
  }
  if (folders.length > 0) {
    lines.push(
      <>
        {folders.length === 1 ? 'A folder has' : `${folders.length} folders have`} a CLAUDE.md and
        no AGENTS.md:{' '}
        {named.map((folder, index) => (
          <span key={folder}>
            {index > 0 ? ', ' : ''}
            <Code>{folder}</Code>
          </span>
        ))}
        {more > 1 ? ` and ${more} more` : ''}.
      </>
    );
  }
  if (lines.length === 0) return null;
  return (
    <LookUp
      title={`More rules that only ${CLAUDE} reads`}
      note="Continua does not change these. Move what all agents need into AGENTS.md yourself."
    >
      <ul className="m-0 list-none divide-y divide-line border-t border-line p-0 px-1">
        {lines.map((line, index) => (
          <li key={index} className="py-2 leading-[1.5] text-fg-2">
            {line}
          </li>
        ))}
      </ul>
    </LookUp>
  );
}

function ProjectChoice({ setup }: { setup: CodingSharedSetup }) {
  const id = useId();
  const navigate = useNavigate();
  const projects = useSharedSetups().data?.projects ?? [];
  if (projects.length < 2) return null;
  const open = projects.filter(({ is_open }) => is_open);
  const rest = projects.filter(({ is_open }) => !is_open);
  const optionsOf = (some: readonly CodingSharedSetup[]) =>
    some.map(({ repository }) => (
      <option key={repository.id} value={repository.id}>
        {fullName(repository)}
      </option>
    ));
  return (
    <div className="w-[250px] max-md:w-full">
      <label htmlFor={id} className="block text-xs font-medium text-fg-3">
        Projects with several agents
      </label>
      <select
        id={id}
        value={setup.repository.id}
        onChange={({ target }) => navigate(oneSetupPath(target.value), { replace: true })}
        className="mt-1 h-8 w-full rounded-[8px] border border-line-strong bg-raised px-2 text-fg max-md:h-10"
      >
        {open.length > 0 && rest.length > 0 ? (
          <>
            <optgroup label="Different rules">{optionsOf(open)}</optgroup>
            <optgroup label="Nothing to do">{optionsOf(rest)}</optgroup>
          </>
        ) : (
          optionsOf(projects)
        )}
      </select>
    </div>
  );
}
