import type { CodingOverview, CodingWeek } from '../../../api/coding';
import { Label } from '../kit';
import { modelName } from '../words';

const BAR_HEIGHT = 56;
/** The bars fill their room at this share, so a small one does not look like a disaster. */
const FULL_SHARE = 0.4;

const dayMonth = (date: Date) =>
  `${date.getDate()} ${date.toLocaleDateString('en-US', { month: 'short' })}`;

/** The weeks end now, so the last one is not over at the end of a day. */
function weekName({ from, to }: CodingWeek, isLast: boolean): string {
  const first = new Date(from);
  if (isLast) return `since ${dayMonth(first)}`;
  const last = new Date(to);
  const start = first.getMonth() === last.getMonth() ? `${first.getDate()}` : dayMonth(first);
  return `${start} to ${dayMonth(last)}`;
}

/** The share of sessions with a problem in each of the last four weeks. */
export function Weeks({ overview: { done, weeks } }: { overview: CodingOverview }) {
  if (!weeks.some(({ sessions }) => sessions > 0)) return null;
  const shares = weeks.map((week) => week.with_problems / Math.max(1, week.sessions));
  const full = Math.max(FULL_SHARE, ...shares);
  /** In the first week that Continua knows, every model would be a new one. */
  const firstWeek = weeks.findIndex(({ sessions }) => sessions > 0);
  const newModels = (week: CodingWeek, index: number) =>
    index <= firstWeek
      ? []
      : done.by_model.filter(
          ({ first_seen_at }) =>
            Date.parse(first_seen_at) >= Date.parse(week.from) &&
            Date.parse(first_seen_at) < Date.parse(week.to)
        );

  return (
    <section aria-labelledby="weeks" className="mt-6">
      <Label>
        <span id="weeks">Is it getting better? Sessions with a problem</span>
      </Label>
      <ol className="m-0 mt-2.5 flex list-none items-start gap-3 p-0">
        {weeks.map((week, index) => {
          const isLast = index === weeks.length - 1;
          return (
            <li key={week.from} className="min-w-0 flex-1">
              <div className="flex h-20 flex-col justify-end">
                <span
                  className={`pb-1 text-[13px] tabular-nums ${isLast ? 'font-extrabold text-fg' : 'font-semibold text-fg-3'}`}
                >
                  {week.sessions === 0 ? 'none' : `${Math.round(shares[index] * 100)}%`}
                </span>
                <span
                  aria-hidden="true"
                  className={`block rounded-t-[3px] ${isLast ? 'bg-block' : 'bg-bar'}`}
                  style={{
                    height: Math.max(
                      week.with_problems > 0 ? 3 : 0,
                      (shares[index] / full) * BAR_HEIGHT
                    ),
                  }}
                />
              </div>
              <div className="border-t border-line-strong pt-[5px] text-xs leading-[1.35] text-fg-2">
                {weekName(week, isLast)}
              </div>
              <div className="text-xs leading-[1.35] text-fg-3">
                {week.sessions === 0
                  ? 'no sessions'
                  : `${week.with_problems} of ${week.sessions} sessions`}
              </div>
              {newModels(week, index).map(({ model }) => (
                <div key={model} className="mt-1 text-xs font-semibold leading-[1.3] text-accent">
                  <span aria-hidden="true">◆</span> New: {modelName(model)}
                </div>
              ))}
            </li>
          );
        })}
      </ol>
    </section>
  );
}
