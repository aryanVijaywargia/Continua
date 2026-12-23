export type ConnectAgent = 'claude_code' | 'codex';

export const AGENTS: Record<
  ConnectAgent,
  {
    name: string;
    add: string;
    /** What starts the first check-up. */
    ask: string;
    /** Its instructions in a project. */
    file: string;
    /** Whether the agent shows the prompts of an MCP server as commands. */
    prompts: boolean;
  }
> = {
  claude_code: {
    name: 'Claude Code',
    add: 'claude mcp add --scope user --transport stdio continua',
    ask: '/mcp__continua__check_up',
    file: 'CLAUDE.md',
    prompts: true,
  },
  codex: {
    name: 'Codex',
    add: 'codex mcp add continua',
    ask: 'Do a Continua check-up of this project.',
    file: 'AGENTS.md',
    prompts: false,
  },
};

/** The port of the links in the answers, when nothing says another one. */
const USUAL_PORT = '8080';

/** The command that adds Continua to an agent. The links in the answers lead to this console. */
export function commandFor(
  agent: ConnectAgent,
  { hostname, origin, port }: Pick<Location, 'hostname' | 'origin' | 'port'>
): string {
  // An agent reads the sessions of its own computer, so another host has no address for it.
  const isHere = ['127.0.0.1', 'localhost', '[::1]'].includes(hostname);
  const console = isHere && port !== USUAL_PORT ? ` --console-url ${origin}` : '';
  return `${AGENTS[agent].add} -- continua mcp serve --tools coding${console}`;
}
