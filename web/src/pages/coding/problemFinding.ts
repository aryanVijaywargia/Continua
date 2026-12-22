import type { CodingFinding, CodingFindingKind, CodingSession } from '../../api/coding';
import { isOpen, type ProblemFact } from './words';

/** The kind of finding that says what to do about a problem. */
export const FINDING_OF: Partial<Record<ProblemFact, CodingFindingKind>> = {
  unmarked_failures: 'unmarked_failures',
  failed_again: 'worked_instead',
};

/** The open finding about a problem in the project of a session, for its agent. */
export const findingFor = (
  problem: ProblemFact,
  { agent, repository }: Pick<CodingSession, 'agent' | 'repository'>,
  findings: readonly CodingFinding[]
) =>
  findings.find(
    (finding) =>
      finding.kind === FINDING_OF[problem] &&
      finding.agent === agent &&
      finding.repository.id === repository.id &&
      isOpen(finding)
  );
