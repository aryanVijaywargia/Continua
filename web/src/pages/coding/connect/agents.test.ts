import { describe, expect, it } from 'vitest';
import { commandFor } from './agents';

describe('commandFor', () => {
  const at = (address: string) => new URL(address);

  it('names no address when the console has the usual one', () => {
    expect(commandFor('codex', at('http://127.0.0.1:8080/agents/connect'))).toBe(
      'codex mcp add continua -- continua mcp serve --tools coding'
    );
  });

  it('names no address of another computer', () => {
    expect(commandFor('codex', at('https://continua.example.com/agents/connect'))).not.toContain(
      '--console-url'
    );
  });

  it('names the address when the console has another port', () => {
    expect(commandFor('claude_code', at('http://localhost:8081/agents/connect'))).toBe(
      'claude mcp add --scope user --transport stdio continua -- continua mcp serve --tools coding --console-url http://localhost:8081'
    );
  });
});
