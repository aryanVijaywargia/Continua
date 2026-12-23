import type { CodingSkillAdvice } from '../../../api/coding';
import { useCodingSkills } from '../queries';
import { useAllTime } from '../view';

/**
 * What Continua found about one skill in its files and in all sessions. It is empty for a skill
 * that comes with an agent.
 */
export function useSkillAdvice(name: string): CodingSkillAdvice | undefined {
  const { data } = useCodingSkills(useAllTime());
  return data?.skills.find((skill) => skill.name === name);
}
