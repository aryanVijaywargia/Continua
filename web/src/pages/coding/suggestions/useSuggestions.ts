import type { CodingClaim, CodingFinding, CodingSameChange } from '../../../api/coding';
import { fullName } from '../projectLook';
import { useCodingClaims, useCodingFindings } from '../queries';
import { failsNow } from '../tools/serverWords';
import { useAllTime } from '../view';
import { AGENT_NAMES, findingTitle, isOpen, LIST, plural } from '../words';

/** One thing that a change is good for. */
export interface Reason extends CodingSameChange {
  /** Absent when it has no page of its own. */
  finding?: CodingFinding;
}

/** One change to make, with all that asks for it. */
export interface Suggestion {
  id: string;
  title: string;
  /** The strongest of the claims that ask for the change. */
  claim: CodingClaim;
  reasons: readonly [Reason, ...Reason[]];
}

const asksForSomething = (finding: CodingFinding) =>
  isOpen(finding) && finding.kind !== 'not_seen_again';

export const WHOLE_SETUP = 'Your whole setup';

/** The one project that a claim is about. */
const projectOf = ({ repository, scope }: CodingClaim) =>
  scope === 'setup' ? undefined : repository;

/** What a claim is about in words: one project, or the whole setup. */
export function placeOf(claim: CodingClaim): string {
  const project = projectOf(claim);
  return project ? fullName(project) : WHOLE_SETUP;
}

export const placeInSentence = (claim: CodingClaim) =>
  projectOf(claim) ? placeOf(claim) : 'your whole setup';

const COUNTED = { skill: 'skill', mcp_server: 'MCP server', plugin: 'plugin' };

/** "12 skills and 1 MCP server". One that is there for two agents, or in two projects, counts once. */
export function extensionCounts(things: readonly { kind: string; name: string }[]): string {
  const parts = Object.entries(COUNTED).flatMap(([kind, word]) => {
    const names = new Set(things.filter((one) => one.kind === kind).map(({ name }) => name));
    return names.size > 0 ? [plural(names.size, word)] : [];
  });
  return LIST.format(parts);
}

function titleOf(claim: CodingClaim, reasons: Suggestion['reasons']): string {
  const [{ about, finding, id }] = reasons;
  if (reasons.length > 1) {
    if (claim.kind === 'unused_extension') {
      return `Switch off ${extensionCounts(reasons.flatMap(({ extension }) => extension ?? []))} that no ${AGENT_NAMES[claim.agent]} session used`;
    }
    if (claim.kind === 'unmarked_failures') {
      return `${reasons.length} checks can fail without an error for the agent`;
    }
  }
  const first = finding ? findingTitle(finding) : id === claim.id ? claim.says : about;
  return reasons.length > 1
    ? `${first.replace(/\.$/, '')}, and ${reasons.length - 1} more like it`
    : first;
}

function suggestionOf(
  claim: CodingClaim,
  findings: readonly CodingFinding[],
  asks: (finding: CodingFinding | undefined) => boolean
): Suggestion[] {
  const { extension, finding_id, id, same_change = [], says } = claim;
  const [first, ...others] = [{ id, about: says, finding_id, extension }, ...same_change]
    .map((reason) => ({ ...reason, finding: findings.find((one) => one.id === reason.finding_id) }))
    .filter(({ finding }) => asks(finding));
  if (!first) return [];
  const reasons = [first, ...others] as const;
  return [{ id, title: titleOf(claim, reasons), claim, reasons }];
}

/** What the person decided about claims that have no finding, the last one first. */
export const useDecidedClaims = () =>
  (useCodingClaims(useAllTime(), true).data?.claims ?? []).flatMap((claim) =>
    suggestionOf(claim, [], () => true)
  );

/**
 * What the person could do next, for the chosen projects and agent, the most useful first. It
 * looks at all the time that Continua knows, because what comes back does so over weeks.
 */
export function useSuggestions() {
  const scope = useAllTime();
  const findingsQuery = useCodingFindings(scope);
  const claimsQuery = useCodingClaims(scope);
  const findings = findingsQuery.data?.findings ?? [];
  // A claim says only with its finding whether the person decided about it.
  const claims = findingsQuery.data ? (claimsQuery.data?.claims ?? []) : [];
  const withoutChange = claims.filter(
    (claim) =>
      !claim.change &&
      !claim.finding_id &&
      (claim.kind === 'failing_extension'
        ? failsNow(claim, scope.project)
        : claim.still_true !== 'no')
  );
  return {
    claimsQuery,
    findings,
    findingsQuery,
    open: claims.flatMap((claim) =>
      suggestionOf(claim, findings, (finding) =>
        finding
          ? asksForSomething(finding)
          : claim.change !== undefined &&
            claim.still_true !== 'no' &&
            // The clean-up has all of these, with the way to switch them off.
            claim.kind !== 'unused_extension'
      )
    ),
    /** What no session used, whose ids old links name. */
    unused: claims
      .filter(
        ({ change, kind, still_true }) =>
          kind === 'unused_extension' && change !== undefined && still_true !== 'no'
      )
      .flatMap(({ extension, id, same_change = [] }) =>
        [{ extension, id }, ...same_change].flatMap((one) =>
          one.extension ? [{ id: one.id, kind: one.extension.kind }] : []
        )
      ),
    openFindings: findings.filter(asksForSomething),
    /** The agents did something since the last search, and the next answer comes soon. */
    outdated: Boolean(findingsQuery.data?.outdated || claimsQuery.data?.outdated),
    /** What the sessions show about the MCP servers that fail. */
    failingServers: withoutChange.filter(isServer),
    /** What came back, and has no change that Continua can name. */
    noted: withoutChange.filter((claim) => !isServer(claim)),
  };
}

const isServer = ({ extension, kind }: CodingClaim) =>
  kind === 'failing_extension' && extension?.kind === 'mcp_server';
