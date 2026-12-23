import { Link } from 'react-router-dom';
import type { CodingActivity, CodingComparison, CodingFinding } from '../../../api/coding';
import { useCodingActivity } from '../activity';
import { LegendItem } from '../charts/parts';
import { WeekLine } from '../charts/WeekLine';
import { Card, CardHead, Dot, LoadError, TD, TEXT_LINK, TH, Waiting } from '../kit';
import { fullName } from '../projectLook';
import { useAllTime } from '../view';
import {
  comparisonText,
  dayText,
  findingPath,
  findingTitle,
  PATHS,
  plural,
  sinceChangeText,
} from '../words';
import { changesOf, daysAgo, weekMarks, weekPoints, type Happening } from './history';

const WEEKS = 12;
/** A line through fewer weeks says nothing. */
const FEWEST = 3;
const CHANGES = 3;

/** The share of sessions with a problem, week by week, and what came after each change. */
export function Better({
  findings,
  happenings,
}: {
  findings: readonly CodingFinding[];
  happenings: readonly Happening[];
}) {
  const scope = useAllTime();
  const weeks = useCodingActivity({ ...scope, from: daysAgo(7 * WEEKS - 1) }, 'week');
  if (!weeks.data) {
    return weeks.isError ? (
      <LoadError
        title="Could not load the weeks."
        error={weeks.error}
        onRetry={() => void weeks.refetch()}
        retrying={weeks.isFetching}
      />
    ) : (
      <Waiting className="h-[236px]" />
    );
  }
  return (
    <Card labelledBy="better">
      <CardHead id="better" title="Is your setup getting better?">
        <span className="text-xs text-fg-3">Sessions with a problem, week by week</span>
        <Link to={PATHS.changes} className={`text-xs ${TEXT_LINK} max-md:py-2.5`}>
          What each change did
        </Link>
      </CardHead>
      <div aria-busy={weeks.isPlaceholderData} className="aria-busy:opacity-50">
        <Weeks activity={weeks.data} happenings={happenings} />
      </div>
      <Changes findings={findings} />
    </Card>
  );
}

function Weeks({
  activity,
  happenings,
}: {
  activity: CodingActivity;
  happenings: readonly Happening[];
}) {
  const points = weekPoints(activity);
  if (points.length < FEWEST) {
    const sessions = activity.values.sessions.at(-1) ?? 0;
    const bad = activity.values.with_problems.at(-1) ?? 0;
    return (
      <p className="m-0 mt-1 max-w-[76ch] text-fg-2">
        {points.length === 0
          ? `No sessions in the last ${WEEKS} weeks.`
          : `The first sessions here are less than ${FEWEST} weeks old, so there is no line yet.`}
        {sessions > 0
          ? ` In the last 7 days, ${bad} of ${plural(sessions, 'session')} had a problem.`
          : ''}
      </p>
    );
  }
  const marks = weekMarks(activity, happenings);
  const share = points.at(-1)?.share;
  return (
    <>
      <WeekLine label="Sessions with a problem in each week" marks={marks} points={points} />
      <div className="mt-2.5 flex flex-wrap items-center justify-between gap-x-3.5 gap-y-1 text-xs text-fg-3">
        <span>{plural(points.length - 1, 'week')} ago</span>
        {marks.length > 0 ? <LegendItem>A change or a new model</LegendItem> : null}
        <span>
          Last 7 days, {share === undefined ? 'no sessions' : `${Math.round(share * 100)}%`}
        </span>
      </div>
    </>
  );
}

const RESULT_COLORS: Record<CodingComparison['result'], string> = {
  not_seen: 'var(--ok)',
  seen_again: 'var(--alarm)',
  still_measuring: 'var(--fg-3)',
  cannot_compare: 'var(--fg-3)',
};

/** What the findings say about the time since the person changed something. */
function Changes({ findings }: { findings: readonly CodingFinding[] }) {
  const changes = changesOf(findings).flatMap(([finding, ...others]) => {
    const { comparison } = finding;
    const since = comparison ? comparisonText(comparison) : sinceChangeText(finding);
    return since ? [{ finding, others, since }] : [];
  });
  if (changes.length === 0) return null;
  return (
    <table className="mt-3 w-full table-fixed border-separate border-spacing-0">
      <thead>
        <tr>
          <th scope="col" className={`${TH} w-[52%]`}>
            Did your change help?
          </th>
          <th scope="col" className={TH}>
            Since then
          </th>
        </tr>
      </thead>
      <tbody>
        {changes.slice(0, CHANGES).map(({ finding, others, since }) => {
          const { comparison, decision, id, repository } = finding;
          return (
            <tr key={id}>
              <th scope="row" className={`${TD} !py-1.5 text-left font-normal`}>
                <Link
                  to={findingPath(id)}
                  title={findingTitle(finding)}
                  className="block truncate font-medium underline-offset-[3px] hover:underline max-md:py-1"
                >
                  {findingTitle(finding)}
                </Link>
                <span className="block truncate text-xs text-fg-3">
                  {fullName(repository)}, changed {dayText(new Date(decision.decided_at!))}
                  {others.length > 0 ? `, with ${others.length} more` : ''}
                </span>
              </th>
              <td className={`${TD} !py-1.5`}>
                <span className="flex items-baseline gap-2 leading-[1.35]">
                  <Dot color={comparison ? RESULT_COLORS[comparison.result] : 'var(--fg-3)'} />
                  <span className="min-w-0">{since}</span>
                </span>
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
