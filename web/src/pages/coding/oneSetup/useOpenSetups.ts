import type { CodingAgentId, CodingSharedSetup } from '../../../api/coding';
import { useSharedSetups } from '../queries';
import { useAllTime } from '../view';
import { AGENT_NAMES, LIST } from '../words';

const NONE: readonly CodingSharedSetup[] = [];

/** The chosen projects in which a rule does not reach all agents that it is for. */
export function useOpenSetups(): readonly CodingSharedSetup[] {
  const { agent, project } = useAllTime();
  const all = useSharedSetups().data?.projects ?? NONE;
  return all.filter(
    ({ agents, is_open, repository }) =>
      is_open &&
      (!project || project.includes(repository.id)) &&
      (!agent || agents.some((one) => agent.includes(one.agent)))
  );
}

/** The agents of a project in words. All but Claude Code read AGENTS.md. */
export function agentWords({ agents }: Pick<CodingSharedSetup, 'agents'>) {
  const others = agents.map(({ agent }) => agent).filter((agent) => agent !== 'claude_code');
  const name = (agent: CodingAgentId) => AGENT_NAMES[agent];
  return {
    others: LIST.format(others.map(name)),
    /** With several others, no single name fits. */
    onlyOthers: others.length === 1 ? `Only ${name(others[0])}` : 'All but Claude Code',
    isOne: others.length === 1,
    all: others.length === 1 ? 'Both' : 'All',
  };
}

/** The folder of a project. Two copies of it can have the same name, and only the path tells them apart. */
export const folderOf = ({ repository }: Pick<CodingSharedSetup, 'repository'>): string =>
  repository.path ?? repository.name;
