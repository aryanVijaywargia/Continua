import type { CodingOverview } from '../../../api/coding';
import { formatTokens } from '../../../utils/format';
import { useCodingView, type Period } from '../view';
import {
  allTokens,
  costText,
  longDuration,
  modelName,
  plural,
  PROBLEM_WORDS,
  problemsByCount,
} from '../words';
import { BEFORE, differenceText } from './compare';
import { QUESTIONS, type Question } from './question';

interface Tile {
  question: string;
  value: string;
  unit: string;
  note: string;
  difference?: string;
}

const dollars = (difference: number) =>
  costText({ usd: difference, partial: false, prices_from: '' });

function tilesOf({ done, previous, spent, wrong }: CodingOverview, period: Period) {
  const before = BEFORE[period];
  const noHistory = before ? 'Not enough history yet to compare' : undefined;
  const { active_ms, estimated_cost, sessions } = done.total;
  const [mostSpent] = [...done.by_model].sort(
    (a, b) => (b.totals.estimated_cost?.usd ?? 0) - (a.totals.estimated_cost?.usd ?? 0)
  );
  const share = estimated_cost?.usd
    ? Math.round((100 * (mostSpent?.totals.estimated_cost?.usd ?? 0)) / estimated_cost.usd)
    : 0;
  const kind = problemsByCount(wrong.kinds)[0]?.kind;
  return {
    done: {
      question: 'What did they do?',
      value: sessions.toLocaleString('en-US'),
      unit: sessions === 1 ? 'session' : 'sessions',
      note: `${longDuration(active_ms)} of agent time in ${plural(done.by_project.length, 'project')}`,
      difference: previous ? differenceText(sessions, previous.sessions, period) : noHistory,
    },
    wrong: {
      question: 'What went wrong?',
      value: wrong.sessions.toLocaleString('en-US'),
      unit: wrong.sessions === 1 ? 'session with a problem' : 'sessions with a problem',
      note: kind ? `Most often: ${PROBLEM_WORDS[kind].short}` : 'None got stuck or ended on a failed check',
      difference: previous
        ? differenceText(wrong.sessions, previous.with_problems, period)
        : noHistory,
    },
    cost: estimated_cost
      ? {
          question: 'What did it cost?',
          value: costText({ ...estimated_cost, partial: false }),
          unit: estimated_cost.partial ? 'or more, estimated' : 'estimated',
          note: share > 0 ? `${modelName(mostSpent.model)} is ${share}% of it` : 'From list prices',
          difference: previous?.estimated_cost
            ? differenceText(
                Math.round(estimated_cost.usd * 100) / 100,
                Math.round(previous.estimated_cost.usd * 100) / 100,
                period,
                dollars
              )
            : previous && before
              ? 'No known price for the time before'
              : noHistory,
        }
      : {
          question: 'What did it cost?',
          value: formatTokens(allTokens(spent.tokens)),
          unit: 'tokens',
          note: 'No price is known for these sessions',
          difference: previous
            ? differenceText(
                allTokens(spent.tokens),
                allTokens(previous.tokens),
                period,
                formatTokens
              )
            : noHistory,
        },
  } satisfies Record<Question, Tile>;
}

/** The three questions with their short answers. The picked one has its long answer below. */
export function QuestionTiles({
  onPick,
  overview,
  question,
}: {
  onPick: (question: Question) => void;
  overview: CodingOverview;
  question: Question;
}) {
  const { period } = useCodingView();
  const tiles: Record<Question, Tile> = tilesOf(overview, period);
  return (
    <div role="group" aria-label="Pick a question" className="mt-2.5 grid gap-3 md:grid-cols-3">
      {QUESTIONS.map((id) => {
        const tile = tiles[id];
        const picked = id === question;
        return (
          <button
            key={id}
            type="button"
            aria-pressed={picked}
            onClick={() => onPick(id)}
            className={`flex flex-col items-stretch justify-start rounded-[10px] border px-[18px] py-4 text-left ${
              picked
                ? 'border-fg bg-ground shadow-[inset_0_3px_0_var(--fg)]'
                : 'border-line bg-soft hover:border-line-strong'
            }`}
          >
            <span className="block text-[13px] font-bold text-fg-2">{tile.question}</span>
            <span className="mt-2.5 flex flex-wrap items-baseline gap-x-2 gap-y-1">
              <span
                className={`text-[40px] font-extrabold leading-none tracking-[-0.025em] tabular-nums ${
                  id === 'wrong' && overview.wrong.sessions > 0 ? 'text-err' : 'text-fg'
                }`}
              >
                {tile.value}
              </span>
              <span className="font-semibold text-fg-2">{tile.unit}</span>
            </span>
            <span className="mt-2.5 block text-[13px] leading-[1.4] text-fg-2">{tile.note}</span>
            {tile.difference ? (
              <span className="mt-1.5 block text-[13px] font-medium text-fg-3">
                {tile.difference}
              </span>
            ) : null}
          </button>
        );
      })}
    </div>
  );
}
