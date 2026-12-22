import type { CodingFact, CodingFinding, CodingProblem, CodingSession } from '../../api/coding';
import { isOpen } from './words';

/**
 * Whether a finding is about what a fact of a session names: the same command, or a check that
 * failed without a mark. A finding about another command would give advice that does not help.
 */
function isAbout(
  { unmarked_failures, worked_instead }: CodingFinding,
  { kind, label }: CodingFact,
  problems: readonly CodingProblem[] | undefined
): boolean {
  if (kind === 'failed_again') return Boolean(label) && worked_instead?.failed_command === label;
  if (kind !== 'unmarked_failures' || !unmarked_failures) return false;
  return (
    // A list of sessions does not name the checks. Then the page says what the finding is about.
    !problems ||
    problems.some(
      (problem) =>
        problem.kind === 'unmarked_failure' && problem.title?.includes(unmarked_failures.check)
    )
  );
}

/** The open finding about a problem of a session, in its project and for its agent. */
export const findingFor = (
  fact: CodingFact,
  { agent, repository }: Pick<CodingSession, 'agent' | 'repository'>,
  findings: readonly CodingFinding[],
  problems?: readonly CodingProblem[]
) =>
  findings.find(
    (finding) =>
      finding.agent === agent &&
      finding.repository.id === repository.id &&
      isOpen(finding) &&
      isAbout(finding, fact, problems)
  );
