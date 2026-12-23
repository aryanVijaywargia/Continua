import type { CodingRepair, CodingRepairRequest } from '../../../api/coding';
import { useCodingRepairs } from '../queries';

export type RepairKind = CodingRepairRequest['kind'];
const KINDS: readonly string[] = [
  'gone',
  'command_fails',
  'no_description',
] satisfies readonly RepairKind[];

/** Can an agent do this one here? The others need more than the files of the skill. */
export const canRepair = (kind: string): kind is RepairKind => KINDS.includes(kind);

/** What goes on with these skills now. A repair that the person has decided about is over. */
export function useRepairOf(skills: readonly string[]): CodingRepair | undefined {
  const newest = useCodingRepairs().data?.repairs.find((repair) =>
    repair.skills.some((skill) => skills.includes(skill))
  );
  return newest && ['working', 'ready', 'failed'].includes(newest.state) ? newest : undefined;
}
