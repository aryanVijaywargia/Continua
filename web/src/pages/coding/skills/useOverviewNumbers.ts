import { useCodingSkillTests, useCodingSkillUses } from '../queries';
import { useCodingView } from '../view';

const ALL = {};

/**
 * What the overview needs beside the list of the skills. The page asks for it at the same time as for the
 * list, and only while it shows the overview.
 */
export function useOverviewNumbers(isShown: boolean) {
  const { projects, query } = useCodingView();
  // About the chosen projects alone, nobody can say that no other one uses a skill.
  const hasMoves = projects.length === 0;
  const uses = useCodingSkillUses(query, isShown);
  // A week or one agent is too little to say that no other project needs a skill.
  const allUses = useCodingSkillUses(ALL, isShown && hasMoves);
  useCodingSkillTests(isShown);
  return { uses, allUses: hasMoves ? allUses : undefined };
}

export type OverviewNumbers = ReturnType<typeof useOverviewNumbers>;
