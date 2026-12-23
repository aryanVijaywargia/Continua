import { useState } from 'react';
import type { UseQueryResult } from '@tanstack/react-query';
import type { CodingActivity } from '../../../api/coding';
import { useCodingHours } from '../activity';
import { DayMap, HeatLegend, HourMap, type HeatBy } from '../charts/HeatMaps';
import { Card, CardHead, LoadError, Segmented, Waiting } from '../kit';
import { useAllTime } from '../view';
import { plural } from '../words';
import { daysAgo, hourCells, mapFacts, mapWeeks } from './history';

const HOUR_DAYS = 30;
/** Fewer weeks look lost, so a short history has some empty ones before it. */
const FEWEST_WEEKS = 12;
/** Beside no more than so many weeks there is room for a few words. */
const ROOM_FOR_WORDS = 14;
/** A square with the space beside it, and the names of the weekdays. */
const SQUARE = 21;
const NAMES = 34;

/** On which days and in which hours the agents worked. */
export function WhenTheyWorked({ days }: { days: UseQueryResult<CodingActivity> }) {
  const [by, setBy] = useState<HeatBy>('sessions');
  const scope = useAllTime();
  const hours = useCodingHours({ ...scope, from: daysAgo(HOUR_DAYS - 1) });
  const weeks =
    days.data && mapWeeks(days.data, { fewest: FEWEST_WEEKS, onlyProblems: by === 'problems' });
  const what = by === 'sessions' ? 'Sessions' : 'Sessions with a problem';

  return (
    <Card labelledBy="when">
      <CardHead id="when" title="When your agents worked">
        <Segmented
          label="Color by"
          value={by}
          onChange={setBy}
          options={[
            { value: 'sessions', label: 'Sessions' },
            { value: 'problems', label: 'Problems' },
          ]}
        />
      </CardHead>
      <div className="mt-1 flex gap-x-9 gap-y-5 max-[1416px]:flex-col min-[2160px]:flex-wrap">
        <div
          aria-busy={days.isPlaceholderData}
          className="min-w-0 flex-1 aria-busy:opacity-50"
          style={{ maxWidth: weeks && NAMES + weeks.length * SQUARE }}
        >
          {weeks ? (
            <DayMap by={by} label={`${what} on each day`} weeks={weeks} />
          ) : days.isError ? (
            <LoadError
              title="Could not load the days."
              error={days.error}
              onRetry={() => void days.refetch()}
              retrying={days.isFetching}
            />
          ) : (
            <Waiting className="h-[162px] !border-0 !bg-soft" />
          )}
        </div>
        <div
          aria-busy={hours.isPlaceholderData}
          className="min-w-0 flex-1 aria-busy:opacity-50"
          style={{ maxWidth: NAMES + 24 * SQUARE }}
        >
          {hours.data ? (
            <HourMap
              by={by}
              label={`${what} in each hour of the week`}
              days={hourCells(hours.data.days)}
            />
          ) : hours.isError ? (
            <LoadError
              title="Could not load the hours."
              error={hours.error}
              onRetry={() => void hours.refetch()}
              retrying={hours.isFetching}
            />
          ) : (
            <Waiting className="h-[162px] !border-0 !bg-soft" />
          )}
        </div>
        {days.data && hours.data && weeks && weeks.length <= ROOM_FOR_WORDS ? (
          <dl className="m-0 flex flex-wrap gap-x-9 gap-y-3 min-[1417px]:w-[190px] min-[1417px]:flex-col min-[1417px]:pt-4 min-[2160px]:w-full min-[2160px]:flex-row min-[2160px]:pt-1">
            {mapFacts(days.data, hours.data.days, HOUR_DAYS).map(({ name, text }) => (
              <div key={name}>
                <dt className="text-xs text-fg-3">{name}</dt>
                <dd className="m-0 font-medium">{text}</dd>
              </div>
            ))}
          </dl>
        ) : null}
      </div>
      <div className="mt-2.5 flex flex-wrap items-center justify-between gap-x-3.5 gap-y-1 text-xs text-fg-3">
        <span>
          {weeks ? `${plural(weeks.length, 'week')} by day, and the` : 'The'} last {HOUR_DAYS} days
          by hour
        </span>
        <HeatLegend by={by} />
      </div>
    </Card>
  );
}
