import type { CodingCost, CodingOverview, CodingSpentOn, CodingTotals } from '../../../api/coding';
import { LegendItem } from '../charts/parts';
import { Bar, Card, CardHead, DUO, LoadError, NUMBER, TD, TH, Waiting } from '../kit';
import { useSomeCodingSessions } from '../queries';
import { SessionsTable } from '../SessionsTable';
import { useCodingView } from '../view';
import { allTokens, costText, modelName, plural, PURPOSE_WORDS } from '../words';
import { tokensText } from './amounts';

const COSTLY = 8;
const COSTLY_TITLE = ['The sessions with the most output', 'The most expensive sessions'];
/** From this part of the cost, long conversations are worth a sentence. */
const LONG_SHARE = 0.1;
/** The kinds of tokens in the order of the bar on the card. */
const TOKEN_KINDS = [
  { kind: 'cache_read', name: 'The same chat, read again' },
  { kind: 'cache_write', name: 'New, and kept for the next time' },
  { kind: 'input', name: 'New, read once' },
  { kind: 'output', name: 'Written by the agent' },
] as const;

/** What the sessions cost by list prices, or their tokens when no price is known. */
export function Cost({
  onlyTokens = false,
  overview: { done, spent },
}: {
  /** Shows the tokens also when there are prices. */
  onlyTokens?: boolean;
  overview: CodingOverview;
}) {
  const { advanced, query } = useCodingView();
  const { estimated_cost } = done.total;
  const priced = !onlyTokens && estimated_cost !== undefined;
  const costly = useSomeCodingSessions(
    {
      ...query,
      sort: priced ? 'estimated_cost' : 'output_tokens',
      limit: COSTLY,
    },
    advanced
  );
  const value = (part: CodingTotals) =>
    priced ? (part.estimated_cost?.usd ?? 0) : allTokens(part.tokens);
  const text = (part: CodingTotals) =>
    priced ? costText(part.estimated_cost) : tokensText(allTokens(part.tokens));
  const total = Math.max(1e-9, value(done.total));
  const share = (part: CodingTotals) =>
    priced && !part.estimated_cost ? null : value(part) / total;
  const by = priced ? 'Est. cost' : 'Tokens';
  const models = [...done.by_model].sort((a, b) => value(b.totals) - value(a.totals));

  return (
    <>
      <Card label={priced ? 'About this estimate' : 'What the tokens are'}>
        <p className="m-0 max-w-[76ch] text-fg-2">
          {priced
            ? 'From the tokens in the files of your agents and public list prices. An agent can use more than it writes there. If you pay for a plan, your bill is another one.'
            : estimated_cost
              ? 'With each answer, the model reads the whole chat again. That costs much less than new text.'
              : 'Continua knows no list price for the models of these sessions, so it shows their tokens.'}
          {spent.sessions_without_tokens > 0
            ? ` ${plural(spent.sessions_without_tokens, 'session')} ${spent.sessions_without_tokens === 1 ? 'has' : 'have'} no token counts and ${spent.sessions_without_tokens === 1 ? 'is' : 'are'} left out.`
            : ''}
        </p>
        {priced ? null : (
          <div className="mt-2.5 flex flex-wrap gap-x-5 gap-y-1 text-xs text-fg-3">
            {TOKEN_KINDS.map(({ kind, name }, index) => (
              <LegendItem key={kind} color={`var(--part-${index + 1})`}>
                {name} <span className="font-medium text-fg">{tokensText(spent.tokens[kind])}</span>
              </LegendItem>
            ))}
          </div>
        )}
      </Card>
      <div className={DUO}>
        <Purposes spent={spent} cost={priced ? estimated_cost : undefined} />
        <Card labelledBy="cost-model">
          <CardHead id="cost-model" title="By model" />
          <ShareTable
            by={by}
            first="Model"
            rows={models.map(({ model, totals }) => ({
              key: model,
              name: modelName(model),
              value: text(totals),
              share: share(totals),
            }))}
          />
        </Card>
      </div>
      {advanced && costly.data?.sessions.length !== 0 ? (
        <Card labelledBy="costly" className="!pb-1.5">
          <CardHead id="costly" title={COSTLY_TITLE[Number(priced)]} />
          {costly.data ? (
            <SessionsTable label={COSTLY_TITLE[Number(priced)]} sessions={costly.data.sessions} />
          ) : costly.isError ? (
            <LoadError
              title="Could not load these sessions."
              error={costly.error}
              onRetry={() => void costly.refetch()}
              retrying={costly.isFetching}
            />
          ) : (
            <Waiting className="mb-2.5 h-[180px] !border-0 !bg-soft" />
          )}
        </Card>
      ) : null}
    </>
  );
}

/** What the tokens were for, the largest part first. */
function Purposes({
  cost,
  spent,
}: {
  /** Absent when the tokens are what counts. */
  cost?: CodingCost;
  spent: CodingOverview['spent'];
}) {
  const value = ({ tokens, usd }: CodingSpentOn) => (cost ? (usd ?? 0) : tokens);
  const text = ({ tokens, usd }: CodingSpentOn) => {
    if (!cost) return tokensText(tokens);
    return costText(usd === undefined ? undefined : { ...cost, usd });
  };
  const total = spent.by_purpose.reduce((sum, part) => sum + value(part.spent), 0);
  if (total === 0) return null;
  const parts = spent.by_purpose
    .filter((part) => part.spent.tokens > 0)
    .sort((a, b) => value(b.spent) - value(a.spent));
  const long = value(spent.long_conversations) / total;
  return (
    <Card labelledBy="cost-purpose">
      <CardHead id="cost-purpose" title="Where your tokens went" />
      <ShareTable
        by={cost ? 'Est. cost' : 'Tokens'}
        first="What for"
        rows={parts.map(({ purpose, spent: part }) => ({
          key: purpose,
          name: PURPOSE_WORDS[purpose].name,
          why: PURPOSE_WORDS[purpose].why,
          value: text(part),
          share: cost && part.usd === undefined ? null : value(part) / total,
        }))}
      />
      {long >= LONG_SHARE ? (
        <p className="m-0 mt-3 rounded-[8px] bg-soft px-3 py-2.5">
          Answers in conversations of more than 200,000 tokens took{' '}
          <strong className="font-semibold">
            {text(spent.long_conversations)} ({Math.round(long * 100)}%)
          </strong>
          . Each of them reads the whole conversation again. When a new task does not need it, a new
          session keeps the answers small.
        </p>
      ) : null}
    </Card>
  );
}

function ShareTable({
  by,
  first,
  rows,
}: {
  by: string;
  first: string;
  rows: ReadonlyArray<{
    key: string;
    name: string;
    why?: string;
    share: number | null;
    value: string;
  }>;
}) {
  return (
    <table className="w-full border-separate border-spacing-0">
      <thead>
        <tr>
          <th scope="col" className={TH}>
            {first}
          </th>
          <th scope="col" className={`${TH} ${NUMBER}`}>
            {by}
          </th>
          <th scope="col" className={`${TH} w-[40%]`}>
            Share
          </th>
        </tr>
      </thead>
      <tbody>
        {rows.map(({ key, name, share, value, why }) => (
          <tr key={key}>
            <th scope="row" className={`${TD} text-left font-medium [overflow-wrap:anywhere]`}>
              {name}
              {why ? <span className="mb-1 block text-xs font-normal text-fg-3">{why}</span> : null}
            </th>
            <td className={`${TD} ${NUMBER}`}>{value}</td>
            <td className={TD}>
              {share === null ? null : (
                <span className="flex items-center gap-2">
                  <Bar share={share} />
                  <span className="min-w-11 whitespace-nowrap text-right tabular-nums text-fg-2">
                    {Math.round(share * 100)}%
                  </span>
                </span>
              )}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
