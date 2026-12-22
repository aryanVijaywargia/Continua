import type { CodingCost, CodingOverview, CodingSpentOn, CodingTotals } from '../../../api/coding';
import { formatTokens } from '../../../utils/format';
import { Bar, NUMBER, SectionTitle, TD, TH } from '../kit';
import { useSomeCodingSessions } from '../queries';
import { SessionsTable } from '../SessionsTable';
import { useCodingView } from '../view';
import { allTokens, costText, modelName, plural, PURPOSE_WORDS } from '../words';
import { CHART_HEIGHT, ColumnChart, Tooltip } from './ColumnChart';
import { columnsOf } from './columns';

const COSTLY = 8;
const COSTLY_TITLE = ['The sessions with the most output', 'The most expensive sessions'];
/** From this part of the cost, long conversations are worth a sentence. */
const LONG_SHARE = 0.1;
/** With more columns, the amounts over them would be on top of each other. */
const AMOUNTS = 10;

/** What the sessions cost by list prices, or their tokens when no price is known. */
export function Cost({ overview: { done, spent } }: { overview: CodingOverview }) {
  const { advanced, period, query } = useCodingView();
  const { estimated_cost } = done.total;
  const priced = estimated_cost !== undefined;
  const costly = useSomeCodingSessions(
    {
      ...query,
      sort: priced ? 'estimated_cost' : 'output_tokens',
      limit: COSTLY,
    },
    advanced
  ).data;
  const value = (part: CodingTotals) =>
    priced ? (part.estimated_cost?.usd ?? 0) : allTokens(part.tokens);
  const text = (part: CodingTotals) =>
    priced ? costText(part.estimated_cost) : formatTokens(allTokens(part.tokens));
  const total = Math.max(1e-9, value(done.total));
  const share = (part: CodingTotals) =>
    priced && !part.estimated_cost ? null : value(part) / total;
  const by = priced ? 'Est. cost' : 'Tokens';
  const models = [...done.by_model].sort((a, b) => value(b.totals) - value(a.totals));
  const projects = [...done.by_project].sort((a, b) => value(b.totals) - value(a.totals));

  return (
    <>
      <section aria-labelledby="cost" className="mt-7">
        <SectionTitle id="cost">{priced ? 'Estimated cost' : 'Tokens'}</SectionTitle>
        <p className="m-0 mt-1 max-w-[76ch] text-[13px] leading-[1.5] text-fg-2">
          {priced
            ? 'From the token counts in the logs and public list prices. If you pay for a plan, your bill is another one.'
            : 'Continua knows no list price for the models of these sessions, so it shows their tokens.'}
          {spent.sessions_without_tokens > 0
            ? ` ${plural(spent.sessions_without_tokens, 'session')} ${spent.sessions_without_tokens === 1 ? 'has' : 'have'} no token counts and ${spent.sessions_without_tokens === 1 ? 'is' : 'are'} left out.`
            : ''}
        </p>
        {period === 'today' ? null : <Chart days={done.by_day} priced={priced} />}
      </section>
      <Purposes spent={spent} cost={estimated_cost} />
      <div className="mt-9 grid gap-x-11 gap-y-8 lg:grid-cols-2">
        <section aria-labelledby="cost-model" className="min-w-0">
          <SectionTitle id="cost-model">By model</SectionTitle>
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
        </section>
        <section aria-labelledby="cost-project" className="min-w-0">
          <SectionTitle id="cost-project">By project</SectionTitle>
          <ShareTable
            by={by}
            first="Project"
            rows={projects.map(({ repository, totals }) => ({
              key: repository.id,
              name: repository.name,
              value: text(totals),
              share: share(totals),
            }))}
          />
        </section>
      </div>
      {advanced && costly && costly.sessions.length > 0 ? (
        <section aria-labelledby="costly" className="mt-9">
          <div className="mb-2">
            <SectionTitle id="costly">{COSTLY_TITLE[Number(priced)]}</SectionTitle>
          </div>
          <SessionsTable label={COSTLY_TITLE[Number(priced)]} sessions={costly.sessions} />
        </section>
      ) : null}
    </>
  );
}

/** What the tokens were for, the largest part first. */
function Purposes({
  cost,
  spent,
}: {
  /** Absent when nothing has a known price. */
  cost?: CodingCost;
  spent: CodingOverview['spent'];
}) {
  const value = ({ tokens, usd }: CodingSpentOn) => (cost ? (usd ?? 0) : tokens);
  const text = ({ tokens, usd }: CodingSpentOn) => {
    if (!cost) return formatTokens(tokens);
    return costText(usd === undefined ? undefined : { ...cost, usd });
  };
  const total = spent.by_purpose.reduce((sum, part) => sum + value(part.spent), 0);
  if (total === 0) return null;
  const parts = spent.by_purpose
    .filter((part) => part.spent.tokens > 0)
    .sort((a, b) => value(b.spent) - value(a.spent));
  const long = value(spent.long_conversations) / total;
  return (
    <section aria-labelledby="cost-purpose" className="mt-9">
      <SectionTitle id="cost-purpose">Where your tokens went</SectionTitle>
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
        <p className="m-0 mt-3 max-w-[76ch] leading-[1.5]">
          Answers in conversations of more than 200,000 tokens took{' '}
          <strong>
            {text(spent.long_conversations)} ({Math.round(long * 100)}%)
          </strong>
          . Each of them reads the whole conversation again. When a new task does not need it, a new
          session keeps the answers small.
        </p>
      ) : null}
    </section>
  );
}

function Chart({ days, priced }: { days: CodingOverview['done']['by_day']; priced: boolean }) {
  const { period } = useCodingView();
  const columns = columnsOf(period, days);
  const value = ({ tokens, usd }: { tokens: number; usd: number }) => (priced ? usd : tokens);
  const most = Math.max(1e-9, ...columns.map(value));
  return (
    <ColumnChart columns={columns} label={priced ? 'Estimated cost over time' : 'Tokens over time'}>
      {(column, place) => {
        if (value(column) === 0) return null;
        const amount = priced
          ? costText({ usd: column.usd, partial: false, prices_from: '' })
          : formatTokens(column.tokens);
        return (
          <span
            tabIndex={0}
            role="img"
            aria-label={`${column.name}: ${amount}`}
            className="group/mark relative block"
          >
            {columns.length <= AMOUNTS ? (
              <span className="-mx-4 block pb-1 text-center text-xs tabular-nums text-fg-2">
                {amount}
              </span>
            ) : (
              <Tooltip place={place}>
                <strong className="block">{column.name}</strong>
                {amount}
              </Tooltip>
            )}
            <span
              className="block min-h-[2px] rounded-t-[3px] bg-block"
              style={{ height: (CHART_HEIGHT * value(column)) / most }}
            />
          </span>
        );
      }}
    </ColumnChart>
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
    <table className="mt-2 w-full border-separate border-spacing-0">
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
            <th scope="row" className={`${TD} text-left font-semibold [overflow-wrap:anywhere]`}>
              {name}
              {why ? (
                <span className="mt-0.5 block text-[13px] font-normal leading-[1.45] text-fg-2">
                  {why}
                </span>
              ) : null}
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
