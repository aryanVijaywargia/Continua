import type { CodingClaim, CodingFinding } from '../../../api/coding';
import { useCodingClaims, useCodingFindings } from '../queries';
import { useCodingView } from '../view';
import { FINDING_KINDS, findingTitle, isOpen } from '../words';

/** Something to change or to make: from a finding, or from a claim that no finding stands for. */
export type Suggestion = { id: string; title: string } & (
  | { finding: CodingFinding; claim?: undefined }
  | { claim: CodingClaim; finding?: undefined }
);

/** The kinds that ask for something, in the order of the pages. */
const ASKING = FINDING_KINDS.map(({ kind }) => kind).filter((kind) => kind !== 'not_seen_again');

/**
 * What the person could do next, for the chosen projects and agent. It looks at all the time that
 * Continua knows, because what comes back does so over weeks.
 */
export function useSuggestions() {
  const { query } = useCodingView();
  const scope = {
    ...(query.project ? { project: query.project } : {}),
    ...(query.agent ? { agent: query.agent } : {}),
  };
  const findingsQuery = useCodingFindings(scope);
  const claimsQuery = useCodingClaims(scope);
  const findings = findingsQuery.data?.findings ?? [];
  const claims = claimsQuery.data?.claims ?? [];
  const open: Suggestion[] = [
    ...ASKING.flatMap((kind) =>
      findings.filter((finding) => finding.kind === kind && isOpen(finding))
    ).map((finding) => ({ id: finding.id, title: findingTitle(finding), finding })),
    ...claims
      .filter(({ change, finding_id, still_true }) => change && !finding_id && still_true !== 'no')
      .map((claim) => ({ id: claim.id, title: claim.says, claim })),
  ];
  return { claimsQuery, findings, findingsQuery, open };
}
