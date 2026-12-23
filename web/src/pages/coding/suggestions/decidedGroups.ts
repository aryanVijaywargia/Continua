import type { CodingFinding } from '../../../api/coding';
import { useDecidedClaims } from './useSuggestions';

interface Group {
  title: string;
  /** Also the claims without a finding that the person decided about in this way. */
  state?: CodingFinding['decision']['state'];
  has: (finding: CodingFinding) => boolean;
}

const GROUPS: readonly Group[] = [
  {
    title: 'You made the change',
    state: 'applied',
    has: ({ decision }) => decision.state === 'applied',
  },
  {
    title: 'You said that this is wrong',
    has: ({ decision, kind, review }) =>
      decision.state === 'open' && kind !== 'not_seen_again' && review?.verdict === 'wrong',
  },
  {
    title: 'Not useful for you',
    state: 'rejected',
    has: ({ decision }) => decision.state === 'rejected',
  },
];

/** What the person decided about the suggestions. What they changed says what came after it. */
export function useDecidedGroups(
  findings: readonly CodingFinding[],
  /** The ids of what Continua did itself. It is in a list of its own, with a way to undo it. */
  done: readonly string[]
) {
  const isDone = (id: string) => done.includes(id.replace(/^claim_/, ''));
  const claims = useDecidedClaims().filter(({ reasons }) => !reasons.every(({ id }) => isDone(id)));
  return GROUPS.map(({ has, state, title }) => ({
    title,
    findings: together(findings.filter((finding) => has(finding) && !isDone(finding.id))),
    others: claims.filter(({ claim }) => state && claim.decision?.state === state),
  })).filter((group) => group.findings.length + group.others.length > 0);
}

/** One decision about several findings has one time, and is one entry. */
function together(findings: readonly CodingFinding[]): Array<[CodingFinding, ...CodingFinding[]]> {
  const groups = new Map<string, [CodingFinding, ...CodingFinding[]]>();
  for (const finding of findings) {
    const key = finding.decision.decided_at ?? finding.id;
    const group = groups.get(key);
    if (group) group.push(finding);
    else groups.set(key, [finding]);
  }
  return [...groups.values()];
}
