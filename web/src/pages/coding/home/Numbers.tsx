import type { CodingActivity, CodingOverview } from '../../../api/coding';
import { NumberCard, NumberCards, PartsBar, TrendLine } from '../charts/NumberCard';
import { useCodingView, type Period } from '../view';
import { agentTime, allTokens, NOT_KNOWN } from '../words';
import { moneyText, tokensText } from './amounts';
import { hasCost, valuesOf } from './chartData';
import { differenceText, problemShareText } from './compare';
import { QUESTIONS, type Question } from './question';

const NAMES: Record<Question, string> = {
  done: 'Sessions',
  wrong: 'With a problem',
  cost: 'Estimated cost',
  tokens: 'Tokens',
};

interface Text {
  value: string;
  note: string;
  isGood?: boolean;
}
/** Holds the lines of a number that is not here yet. */
const NOTHING: Text = { value: '\u00a0', note: '\u00a0' };

/** The four numbers of the chosen time. A click shows one in the large chart. */
export function Numbers({
  activity,
  onPick,
  overview,
  question,
}: {
  activity?: CodingActivity;
  onPick: (question: Question) => void;
  /** The cards keep their place until it is here. */
  overview?: CodingOverview;
  question: Question;
}) {
  const { period } = useCodingView();
  return (
    <div aria-busy={!overview}>
      <NumberCards label="What the chart shows">
        {QUESTIONS.map((id) => {
          const { isGood, note, value } = overview ? TEXTS[id](overview, period) : NOTHING;
          return (
            <NumberCard
              key={id}
              name={NAMES[id]}
              value={value}
              note={note}
              noteTone={isGood ? 'text-ok' : undefined}
              onPick={() => onPick(id)}
              picked={id === question}
            >
              {overview ? <Picture activity={activity} overview={overview} question={id} /> : null}
            </NumberCard>
          );
        })}
      </NumberCards>
    </div>
  );
}

/** Whether no session is of an agent that says how its calls ended. */
const hasNoResults = ({ sessions, without_results }: CodingOverview['done']['total']) =>
  sessions > 0 && sessions === without_results;

const cents = (usd: number) => Math.round(usd * 100) / 100;

const TEXTS: Record<Question, (overview: CodingOverview, period: Period) => Text> = {
  done: ({ done: { total }, previous }, period) => ({
    value: total.sessions.toLocaleString('en-US'),
    note:
      (previous && differenceText(total.sessions, previous.sessions, period)) ??
      agentTime(total.active_ms),
  }),
  wrong: ({ done, previous, wrong }, period) => {
    if (hasNoResults(done.total)) return { value: NOT_KNOWN, note: 'The agent keeps no results' };
    const { sessions, without_results } = done.total;
    const now = { sessions, with_problems: wrong.sessions, without_results };
    const { isBetter, text } = problemShareText(now, previous, period);
    return { value: wrong.sessions.toLocaleString('en-US'), note: text, isGood: isBetter };
  },
  cost: ({ done, previous }, period) => {
    const cost = done.total.estimated_cost;
    if (!cost) return { value: NOT_KNOWN, note: 'No list price for these models' };
    const value = moneyText(cost.usd);
    if (cost.partial) return { value, note: 'or more, some prices are not known' };
    const before = previous?.estimated_cost;
    // What has no price can be a small part of one time and a large part of the other.
    const isLike = before && !before.partial;
    return {
      value,
      note:
        (isLike && differenceText(cents(cost.usd), cents(before.usd), period, moneyText)) ||
        'From list prices',
    };
  },
  tokens: ({ spent: { tokens } }) => {
    const all = allTokens(tokens);
    if (all === 0) return { value: NOT_KNOWN, note: 'No token counts in the histories' };
    const share = Math.round((100 * tokens.cache_read) / all);
    return { value: tokensText(all), note: `${share}% is the same chat, read again` };
  },
};

/** The way of a number over the time, or what it is made of. */
function Picture({
  activity,
  overview: { done, spent },
  question,
}: {
  activity?: CodingActivity;
  overview: CodingOverview;
  question: Question;
}) {
  if (question === 'tokens') {
    const { cache_read, cache_write, input, output } = spent.tokens;
    return allTokens(spent.tokens) > 0 ? (
      <PartsBar parts={[cache_read, cache_write, input, output]} />
    ) : null;
  }
  if (!activity || (question === 'cost' && !hasCost(activity))) return null;
  if (question === 'wrong' && hasNoResults(done.total)) return null;
  // The hours of today that are still to come are no fall to nothing.
  const now = Date.now();
  const past = activity.slots.filter(({ from }) => Date.parse(from) <= now).length;
  const values = valuesOf(question, activity.values).slice(0, past);
  if (values.length < 2) return null;
  return (
    <TrendLine color={question === 'wrong' ? 'var(--alarm)' : 'var(--series-1)'} values={values} />
  );
}
