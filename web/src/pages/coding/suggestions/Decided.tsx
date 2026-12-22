import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import type { CodingClaim, CodingFinding } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { Card, CardHead, Label, QUIET_ACTION, Sentence, TEXT_LINK } from '../kit';
import { useDecideCoding } from '../queries';
import {
  comparisonText,
  findingPath,
  findingTitle,
  plainSentence,
  proofPath,
  sinceChangeText,
} from '../words';
import { useOnSaved } from './saved';
import { projectOf, useDecidedClaims, WHOLE_SETUP, type Suggestion } from './useSuggestions';

const ROW = 'flex flex-wrap items-center gap-x-4 gap-y-0.5 border-t border-line py-2';

/** What came back and has no change that Continua can name. The person may know one. */
export function Noted({ claims }: { claims: readonly CodingClaim[] }) {
  return claims.length > 0 ? (
    <Card labelledBy="noted">
      <CardHead
        id="noted"
        title="Good to know"
        note="This came back too, but Continua has no change to suggest for it."
      />
      <ul className="m-0 list-none p-0">
        {claims.map((claim) => {
          const [first] = claim.proof;
          return (
            <li key={claim.id} className={ROW}>
              <span className="min-w-0 flex-[1_1_280px] leading-[1.5]">
                <Sentence>{claim.says}</Sentence>
                <span className="block text-xs text-fg-3">
                  {projectOf(claim)?.name ?? WHOLE_SETUP}
                </span>
              </span>
              {first ? (
                <Link
                  to={proofPath(first)}
                  aria-label={`Show the proof: ${plainSentence(claim.says)}`}
                  className={`text-xs ${TEXT_LINK} max-md:py-2.5`}
                >
                  Show the proof
                </Link>
              ) : null}
            </li>
          );
        })}
      </ul>
    </Card>
  ) : null;
}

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
    title: 'Did not come back',
    has: ({ decision, kind }) => decision.state === 'open' && kind === 'not_seen_again',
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

/** What needs nothing more from the person. What they changed says if it helped. */
export function Decided({ findings }: { findings: readonly CodingFinding[] }) {
  const claims = useDecidedClaims();
  const groups = GROUPS.map(({ has, state, title }) => ({
    title,
    findings: together(findings.filter(has)),
    others: claims.filter(({ claim }) => state && claim.decision?.state === state),
  })).filter((group) => group.findings.length + group.others.length > 0);
  return groups.length > 0 ? (
    <Card labelledBy="no-longer-open">
      <CardHead id="no-longer-open" title="No longer open" />
      <div className="space-y-4">
        {groups.map(({ findings, others, title }) => (
          <section key={title} aria-label={title}>
            <Label as="h3">{title}</Label>
            <ul className="m-0 mt-1.5 list-none p-0">
              {findings.map((together) => (
                <DecidedFindings key={together[0].id} findings={together} />
              ))}
              {others.map((suggestion) => (
                <DecidedClaim key={suggestion.id} suggestion={suggestion} />
              ))}
            </ul>
          </section>
        ))}
      </div>
    </Card>
  ) : null;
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

function DecidedFindings({ findings }: { findings: readonly [CodingFinding, ...CodingFinding[]] }) {
  const [{ decision, repository, review }] = findings;
  const lastSeen = findings
    .map(({ last_seen_at }) => last_seen_at)
    .sort()
    .at(-1);
  return (
    <DecidedRow
      ids={decision.state === 'open' ? [] : findings.map(({ id }) => id)}
      reason={decision.reason ?? review?.reason}
      title={findingTitle(findings[0])}
      about={
        <>
          {repository.name}, last seen <DateTime relative value={lastSeen} />
        </>
      }
    >
      {findings.map((finding) => {
        const { comparison, id } = finding;
        const since = comparison ? comparisonText(comparison) : sinceChangeText(finding);
        return (
          <Link
            key={id}
            to={findingPath(id)}
            className="group block py-0.5 [overflow-wrap:anywhere] max-md:py-1.5"
          >
            <span className="block font-medium underline-offset-[3px] group-hover:underline">
              {findingTitle(finding)}
            </span>
            {since ? <span className="block text-fg-2">{since}</span> : null}
          </Link>
        );
      })}
    </DecidedRow>
  );
}

function DecidedClaim({ suggestion: { claim, reasons, title } }: { suggestion: Suggestion }) {
  return (
    <DecidedRow
      ids={reasons.map(({ id }) => id)}
      reason={claim.decision?.reason}
      title={plainSentence(title)}
      about={
        <>
          {projectOf(claim)?.name ?? WHOLE_SETUP}, last seen{' '}
          <DateTime relative value={claim.last_seen_at} />
        </>
      }
    >
      <span className="block font-medium [overflow-wrap:anywhere]">
        <Sentence>{title}</Sentence>
      </span>
    </DecidedRow>
  );
}

/** Something that is decided, with the way to take the decision about `ids` back. */
function DecidedRow({
  about,
  children,
  ids,
  reason,
  title,
}: {
  about: ReactNode;
  children: ReactNode;
  ids: string[];
  reason?: string;
  title: string;
}) {
  const decide = useDecideCoding();
  const onSaved = useOnSaved();
  const open = { ids, state: 'open' } as const;
  return (
    <li className={ROW}>
      <div className="min-w-0 flex-[1_1_280px] leading-[1.45]">
        {children}
        {reason ? (
          <span className="block text-fg-2 [overflow-wrap:anywhere]">Your reason: {reason}</span>
        ) : null}
        <span className="block text-xs text-fg-3">{about}</span>
        {decide.isError ? (
          <span role="alert" className="block text-err">
            {decide.error.message}
          </span>
        ) : null}
      </div>
      {ids.length > 0 ? (
        <button
          type="button"
          aria-label={`Take this back: ${title}`}
          aria-disabled={decide.isPending || undefined}
          className={`-mx-2 ${QUIET_ACTION}`}
          onClick={() => {
            if (!decide.isPending) decide.mutate(open, { onSuccess: () => onSaved(open) });
          }}
        >
          Take this back
        </button>
      ) : null}
    </li>
  );
}
