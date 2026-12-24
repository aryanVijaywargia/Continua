/** Who gets what: the rules, skills, hooks and MCP servers of a project, for each agent that works in it. */

import { useId, useState } from 'react';
import { BookOpen, FileText, Plug, ShieldCheck, type LucideIcon } from 'lucide-react';
import { useNavigate, useParams } from 'react-router-dom';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { BackLink, Bar, Card, InBar, PAGE, SectionTitle, STACK } from '../kit';
import { AGENT_NAMES, PATHS, plural } from '../words';
import { rulesAfter } from './files';
import { Hooks, Servers } from './HooksAndServers';
import { Instructions } from './Instructions';
import { SavedNotice } from './parts';
import { AGENTS, SETUP_PROJECTS, type Agent, type SetupProject } from './sample';
import { Skills } from './Skills';
import { change, oneSetupPath, useProjectState, type ProjectState } from './store';

type PartId = 'rules' | 'skills' | 'hooks' | 'servers';

export function OneSetupPage() {
  const { project: id } = useParams();
  const project = SETUP_PROJECTS.find((one) => one.id === id) ?? SETUP_PROJECTS[0];
  return <Page key={project.id} project={project} />;
}

const NAMES = AGENTS.map((agent) => AGENT_NAMES[agent]).join(' and ');

function Page({ project }: { project: SetupProject }) {
  useDocumentTitle('One setup for all agents');
  const state = useProjectState(project.id);
  const [part, setPart] = useState<PartId>('rules');
  const show = (next: PartId) => {
    setPart(next);
    setNotice(undefined);
  };
  const [notice, setNotice] = useState<{ text: string; undo?: () => void }>();
  const parts = partsOf(project, state);
  const undone = () => setNotice({ text: 'Undone. It is as it was before.' });
  const undoRules = () => {
    change(project.id, { isSaved: false });
    undone();
  };
  const undoSkills = () => {
    change(project.id, { areSkillsSaved: false });
    undone();
  };
  const [title, more] = headline(project, state);
  return (
    <div className={`${PAGE} ${STACK}`}>
      <InBar>
        <BackLink to={PATHS.suggestions}>Suggestions</BackLink>
      </InBar>
      <div className="flex flex-wrap items-end gap-x-6 gap-y-3 px-1 pb-1 pt-2">
        <div className="min-w-0 flex-[1_1_380px]">
          <h1 className="m-0 text-[21px] font-semibold leading-[1.3] tracking-[-0.015em] text-fg [text-wrap:balance]">
            {title}
          </h1>
          <p className="m-0 mt-1 max-w-[76ch] text-fg-2 [text-wrap:pretty]">{more}</p>
        </div>
        <ProjectChoice project={project} />
      </div>
      {project.kind === 'tool' ? (
        <Card label="agentsync">
          <SectionTitle>Continua leaves these files alone</SectionTitle>
          <p className="m-0 mt-1 max-w-[76ch] leading-[1.5] text-fg-2">
            The project has the file .agents/agentsync.toml, so agentsync writes the instructions,
            skills and MCP settings for your agents. If Continua changed them too, the two would
            overwrite each other. To change something, change it in .agents and run{' '}
            <code className="font-mono text-[12px] text-fg">agentsync apply</code>.
          </p>
        </Card>
      ) : (
        <>
          <div
            role="group"
            aria-label="Parts of the setup"
            className="grid grid-cols-2 gap-2 md:gap-3 min-[1240px]:grid-cols-4"
          >
            {parts.map((one) => (
              <PartCard
                key={one.id}
                part={one}
                isShown={one.id === part}
                onShow={() => show(one.id)}
              />
            ))}
          </div>
          {part === 'rules' ? (
            <Instructions
              project={project}
              state={state}
              onUndo={undoRules}
              onSkills={
                project.skills.length > 0 && !state.areSkillsSaved
                  ? () => show('skills')
                  : undefined
              }
              onSaved={() =>
                setNotice({
                  text: `Saved. ${NAMES} follow the same rules now.`,
                  undo: undoRules,
                })
              }
            />
          ) : part === 'skills' ? (
            <Skills
              project={project}
              state={state}
              onUndo={undoSkills}
              onSaved={(count) =>
                setNotice({
                  text: `Saved. Both agents share ${plural(count, 'skill')} now.`,
                  undo: undoSkills,
                })
              }
            />
          ) : part === 'hooks' ? (
            <Hooks project={project} />
          ) : (
            <Servers project={project} />
          )}
        </>
      )}
      {notice ? (
        <SavedNotice key={notice.text} onClose={() => setNotice(undefined)} onUndo={notice.undo}>
          {notice.text}
        </SavedNotice>
      ) : null}
    </div>
  );
}

function headline(project: SetupProject, state: ProjectState): [title: string, more: string] {
  const { kind, name, rules, sessions } = project;
  const used = `You used Claude Code in ${plural(sessions.claude_code, 'session')} here, and Codex in ${sessions.codex}.`;
  if (kind === 'tool')
    return [`${name} already has one setup`, `${used} Another tool shares the files between them.`];
  if (state.isSaved) return [`Your agents follow the same rules in ${name}`, used];
  const alone = rules.filter(({ gets }) => gets.length === 1).length;
  if (kind === 'one_file') {
    return [
      `Codex gets no rules in ${name}`,
      `${used} The rules are in CLAUDE.md, and Codex does not read that file.`,
    ];
  }
  if (kind === 'drift') {
    return [
      `${alone} new rules reach only Claude Code in ${name}`,
      `${used} Your agents shared one file, and then somebody wrote these into CLAUDE.md.`,
    ];
  }
  return [
    `Your agents follow different rules in ${name}`,
    `${used} Of your ${rules.length} rules, ${alone} reach only one of them.`,
  ];
}

interface Part {
  id: PartId;
  icon: LucideIcon;
  title: string;
  /** How many each agent gets. */
  gets: Record<Agent, number>;
  of: number;
  says: string;
  tone: 'open' | 'done' | 'plain';
}

function partsOf(project: SetupProject, state: ProjectState): Part[] {
  const count = <T,>(all: readonly T[], has: (one: T, agent: Agent) => boolean) => ({
    claude_code: all.filter((one) => has(one, 'claude_code')).length,
    codex: all.filter((one) => has(one, 'codex')).length,
  });
  const { hooks, rules, servers, skills, twoSkills } = project;
  const alone = rules.filter(({ gets }) => gets.length === 1).length;
  const after = rulesAfter(project, state).filter(({ place }) => place === 'both').length;
  const picked = twoSkills.filter(({ name }) => (state.skillPicks[name] ?? 'keep') !== 'keep');
  const shares = (name: string, stays?: string) =>
    state.areSkillsSaved && !stays && !state.leftSkills.includes(name);
  const canShare = skills.filter(({ stays }) => !stays).length;
  const missing = servers.filter(({ gets }) => gets.length === 1).length;
  const protect = hooks.filter(({ prompt }) => prompt).length;
  return [
    {
      id: 'rules',
      icon: FileText,
      title: 'Instructions',
      gets: state.isSaved
        ? { claude_code: after, codex: after }
        : count(rules, ({ gets }, agent) => gets.includes(agent)),
      of: state.isSaved ? after : rules.length,
      says: state.isSaved ? 'Shared' : `${alone} reach only one agent`,
      tone: state.isSaved ? 'done' : 'open',
    },
    {
      id: 'skills',
      icon: BookOpen,
      title: 'Skills',
      gets: count(
        [...skills, ...twoSkills.map(({ name }) => ({ name, has: undefined, stays: undefined }))],
        ({ has, name, stays }, agent) => !has || has === agent || shares(name, stays)
      ),
      of: skills.length + twoSkills.length,
      says:
        skills.length + twoSkills.length === 0
          ? 'None here'
          : state.areSkillsSaved
            ? `Shared${picked.length < twoSkills.length ? ', 1 is different' : ''}`
            : `${canShare} can be shared`,
      tone:
        skills.length + twoSkills.length === 0 ? 'plain' : state.areSkillsSaved ? 'done' : 'open',
    },
    {
      id: 'hooks',
      icon: ShieldCheck,
      title: 'Hooks',
      gets: { claude_code: hooks.length, codex: 0 },
      of: hooks.length,
      says: hooks.length === 0 ? 'None here' : `${protect} protect only Claude Code`,
      tone: hooks.length === 0 ? 'plain' : 'open',
    },
    {
      id: 'servers',
      icon: Plug,
      title: 'MCP servers',
      gets: count(servers, ({ gets }, agent) => gets.includes(agent)),
      of: servers.length,
      says:
        servers.length === 0
          ? 'None here'
          : missing === 0
            ? 'The same in both'
            : `${missing} only in Claude Code`,
      tone: 'plain',
    },
  ];
}

const TONES = { open: 'text-warn', done: 'text-ok', plain: 'text-fg-3' };

/** Shows a part of the setup, and at a glance how much of it each agent gets. */
function PartCard({
  isShown,
  onShow,
  part: { gets, icon: Icon, of, says, title, tone },
}: {
  isShown: boolean;
  onShow: () => void;
  part: Part;
}) {
  return (
    <button
      type="button"
      aria-pressed={isShown}
      onClick={onShow}
      className={`flex min-w-0 flex-col rounded-[10px] border px-3 py-2.5 text-left tabular-nums ${
        isShown ? 'border-fg-3 bg-sel' : 'border-line bg-panel hover:bg-hover'
      }`}
    >
      <span className="flex items-center gap-2">
        <Icon aria-hidden="true" strokeWidth={1.75} className="h-4 w-4 shrink-0 text-fg-2" />
        <span className="font-semibold">{title}</span>
      </span>
      <span className={`block text-xs font-medium ${TONES[tone]}`}>{says}</span>
      <span className="mt-auto block space-y-1.5 pt-2">
        {AGENTS.map((agent, index) => (
          <span key={agent} className="block">
            <span className="flex justify-between gap-2 text-xs leading-[1.5] text-fg-2">
              <span className="truncate">{AGENT_NAMES[agent]}</span>
              <span className="whitespace-nowrap">{of > 0 ? `${gets[agent]} of ${of}` : '–'}</span>
            </span>
            <Bar
              color={gets[agent] > 0 ? `var(--series-${index + 1})` : 'transparent'}
              share={of > 0 ? gets[agent] / of : 0}
            />
          </span>
        ))}
      </span>
    </button>
  );
}

function ProjectChoice({ project }: { project: SetupProject }) {
  const id = useId();
  const navigate = useNavigate();
  return (
    <div className="w-[230px] max-md:w-full">
      <label htmlFor={id} className="block text-xs font-medium text-fg-3">
        Projects with both agents
      </label>
      <select
        id={id}
        value={project.id}
        onChange={({ target }) => navigate(oneSetupPath(target.value), { replace: true })}
        className="mt-1 h-8 w-full rounded-[8px] border border-line-strong bg-raised px-2 text-fg max-md:h-10"
      >
        {SETUP_PROJECTS.map(({ id: value, name }) => (
          <option key={value} value={value}>
            {name}
          </option>
        ))}
      </select>
    </div>
  );
}
