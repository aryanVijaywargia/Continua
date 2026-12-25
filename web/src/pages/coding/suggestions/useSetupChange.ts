import { useState } from 'react';
import type { CodingSetupItem, CodingSetupRequest, CodingSetupResult } from '../../../api/coding';
import { folderPath } from '../projectLook';
import { useChangeCodingSetup, useCodingCleanUp } from '../queries';
import { useAllTime } from '../view';
import { AGENT_NAMES, serverName } from '../words';
import { WHOLE_SETUP } from './useSuggestions';

/** The other actions have their own buttons, see `work/SetupButton`. */
export type SetupAction = Extract<
  CodingSetupRequest['action'],
  'switch_off' | 'keep' | 'bring_back'
>;

export const SETUP_KINDS: Record<CodingSetupItem['kind'], string> = {
  advice: 'Advice',
  mcp_server: 'MCP server',
  plugin: 'Plugin',
  rule: 'Rule',
  shared_rules: 'Rules for all agents',
  shared_skills: 'Skills for all agents',
  skill: 'Skill',
};

export const setupName = ({ kind, name }: CodingSetupItem) =>
  kind === 'mcp_server'
    ? serverName(name)
    : kind === 'shared_rules'
      ? 'One file with the rules for all agents'
      : name;

/** What it is, for which projects it is there, and whose setup it is in. */
export const setupPlace = ({ agent, kind, repository }: CodingSetupItem) =>
  [
    SETUP_KINDS[kind],
    repository ? folderPath(repository) : WHOLE_SETUP,
    ...(kind === 'shared_rules' || kind === 'shared_skills' ? [] : [AGENT_NAMES[agent]]),
  ].join(' · ');

/** What can go from the setup of the person, and the way to switch it off and to bring it back. */
export function useSetupChange() {
  const cleanUp = useCodingCleanUp(useAllTime());
  const change = useChangeCodingSetup();
  const [done, setDone] = useState<{
    action: SetupAction;
    results: CodingSetupResult[];
  }>();
  const save = (action: SetupAction, ids: string[]) => {
    if (change.isPending) return;
    setDone(undefined);
    change.mutate(
      { action, ids },
      {
        onSuccess: ({ results }) => setDone({ action, results }),
        // A part of it can be done.
        onError: () => void cleanUp.refetch(),
      }
    );
  };
  return {
    busy: change.isPending,
    cleanUp,
    save,
    done,
    error: change.error,
    forget: () => setDone(undefined),
  };
}

export type SetupChange = ReturnType<typeof useSetupChange>;
