import { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import type {
  CodingActivity,
  CodingActivitySplit,
  CodingAgentId,
  CodingFactKind,
  CodingOverview,
} from '../../../api/coding';
import { RankedBars } from '../charts/RankedBars';
import { StackedChart } from '../charts/StackedChart';
import { focusPage } from '../focusPage';
import { Card, CardHead, QUIET_ACTION, Segmented } from '../kit';
import { sessionsPath } from '../sessionsSearch';
import { useCodingView } from '../view';
import { agentTime, NO_COST } from '../words';
import { chartSeries, chartSlots, hasCost, rankedParts, valuesOf } from './chartData';
import { chartMarks, type Happening } from './history';
import { moneyText, moneyTick, tokensText } from './amounts';
import { SPLIT_NAMES, type Question } from './question';
import { MOST_WEEKS, useChartColors } from './useHomeChart';

const TITLES: Record<Question, string> = {
  done: 'Sessions',
  wrong: 'Sessions with a problem',
  cost: 'Estimated cost',
  tokens: 'Tokens',
};
/** The lines of the chart have no part of a session, and of money no part of a cent. */
const LEAST_STEP: Record<Question, number> = { done: 1, wrong: 1, cost: 0.01, tokens: 1 };
/** The rest of a longer list opens with a click. */
const BARS = 7;

/** The picked number over the chosen time, and its largest parts. */
export function MainChart({
  activity,
  happenings,
  isOld,
  onSplit,
  overview,
  question: picked,
  split,
  splits,
}: {
  activity: CodingActivity;
  happenings: readonly Happening[];
  /** The activity is from before the last change of the filters. */
  isOld: boolean;
  onSplit: (split: CodingActivitySplit) => void;
  overview?: CodingOverview;
  question: Question;
  split: CodingActivitySplit;
  splits: readonly CodingActivitySplit[];
}) {
  const navigate = useNavigate();
  const colors = useChartColors(activity);
  // Without any known price, the tokens say how much it was.
  const question = picked === 'cost' && !hasCost(activity) ? 'tokens' : picked;
  const { slots, values } = activity;
  const write = question === 'cost' ? moneyTick : question === 'tokens' ? tokensText : countText;

  const totalText = (slot: number) => {
    const sessions = values.sessions[slot];
    if (question === 'wrong') return `${values.with_problems[slot]} of ${sessions}`;
    const value = valuesOf(question, values)[slot];
    if (question === 'cost') return value === 0 && sessions > 0 ? NO_COST : moneyTick(value);
    return write(value);
  };

  return (
    <Card labelledBy="chart" className="flex flex-col">
      <CardHead id="chart" title={TITLES[question]} note={noteOf(activity, question, overview)}>
        {splits.length > 1 ? (
          <Segmented
            label="Split by"
            value={split}
            onChange={onSplit}
            options={splits.map((value) => ({ value, label: SPLIT_NAMES[value] }))}
          />
        ) : null}
      </CardHead>
      <div
        aria-busy={isOld}
        className="grid min-h-[292px] flex-1 content-start gap-x-7 gap-y-4 transition-opacity aria-busy:opacity-50 min-[1417px]:grid-cols-[minmax(0,1fr)_288px] min-[2160px]:content-stretch"
      >
        <StackedChart
          label={`${TITLES[question]} over time`}
          marks={chartMarks(activity, happenings)}
          onPick={(slot) =>
            navigate(
              sessionsPath({
                from: slots[slot].from,
                to: slots[slot].to,
                problem: question === 'wrong' && values.with_problems[slot] > 0,
                sort: question === 'cost' ? 'estimated_cost' : undefined,
              })
            )
          }
          series={chartSeries(activity, question, colors)}
          slots={chartSlots(activity)}
          totalText={totalText}
          least={LEAST_STEP[question]}
          write={write}
        />
        <Parts
          // Each split starts with its short list.
          key={activity.split}
          activity={activity}
          overview={isOld ? undefined : overview}
          question={question}
          write={question === 'cost' ? moneyText : write}
        />
      </div>
    </Card>
  );
}

const countText = (count: number) => count.toLocaleString('en-US');

function noteOf(activity: CodingActivity, question: Question, overview?: CodingOverview): string {
  const per = `per ${activity.step}`;
  const isCut = activity.step === 'week' && activity.slots.length === MOST_WEEKS;
  const time = isCut ? `${per}, the last ${MOST_WEEKS} weeks` : per;
  if (question === 'cost' && activity.cost_is_partial) {
    return `${time}, or more: some models have no known price`;
  }
  // Without a time before, the card has it.
  if (question === 'done' && overview?.previous) {
    return `${time}, ${agentTime(overview.done.total.active_ms)}`;
  }
  return time;
}

/** The parts of the number, the largest first. A click goes on with one of them. */
function Parts({
  activity,
  overview,
  question,
  write,
}: {
  activity: CodingActivity;
  overview?: CodingOverview;
  question: Question;
  write: (value: number) => string;
}) {
  const { setAgent, setProjects } = useCodingView();
  const colors = useChartColors(activity);
  const [showsAll, setShowsAll] = useState(false);
  const { split } = activity;
  const parts = rankedParts(activity, question, colors);
  if (parts.length === 0) {
    return (
      <p className="m-0 pt-1 text-fg-3">
        {question === 'wrong'
          ? 'Continua saw no session with a problem in this time.'
          : 'Nothing to show here.'}
      </p>
    );
  }
  // A session can have several models or problems, so there the parts add up to more.
  const total =
    question === 'done'
      ? overview?.done.total.sessions
      : question === 'wrong'
        ? overview?.wrong.sessions
        : parts.reduce((sum, { value }) => sum + value, 0);

  return (
    <div className="min-w-0">
      <RankedBars
        parts={showsAll ? parts : parts.slice(0, BARS)}
        total={total}
        write={write}
        onPick={
          split === 'project'
            ? (id) => {
                setProjects([id]);
                focusPage();
              }
            : split === 'agent'
              ? (id) => {
                  setAgent(id as CodingAgentId);
                  focusPage();
                }
              : undefined
        }
        toOf={(id) =>
          split === 'model'
            ? sessionsPath({
                model: id,
                problem: question === 'wrong',
                sort: question === 'cost' ? 'estimated_cost' : undefined,
              })
            : sessionsPath({ fact: id as CodingFactKind })
        }
      />
      {parts.length > BARS ? (
        <button
          type="button"
          aria-expanded={showsAll}
          onClick={() => setShowsAll(!showsAll)}
          className={`-ml-2 mt-1 ${QUIET_ACTION}`}
        >
          {showsAll ? 'Show less' : `Show ${parts.length - BARS} more`}
        </button>
      ) : null}
    </div>
  );
}
