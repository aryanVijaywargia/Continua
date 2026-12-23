import type { CodingRepair, CodingRepairRequest } from '../../../api/coding';
import { useCodingRepairs } from '../queries';

export type RepairKind = CodingRepairRequest['kind'];
const KINDS: Readonly<Record<string, RepairKind>> = {
  gone: 'gone',
  command_fails: 'command_fails',
  no_description: 'no_description',
  // Only the pages know this one. For the server it has no description that an agent sees.
  behind_comment: 'no_description',
};

/** The server takes no more skills for one repair. */
export const MOST_AT_ONCE = 50;

/** What an agent can repair here. The other faults need more than the files of the skill. */
export const repairKindOf = (kind: string): RepairKind | undefined => KINDS[kind];

/** What goes on with these skills now. A repair that the person has decided about is over. */
export function useRepairOf(skills: readonly string[]): CodingRepair | undefined {
  const newest = useCodingRepairs().data?.repairs.find((repair) =>
    repair.skills.some((skill) => skills.includes(skill))
  );
  return newest && ['working', 'ready', 'failed'].includes(newest.state) ? newest : undefined;
}
