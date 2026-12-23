import { useState } from 'react';
import { Link, useOutletContext, useSearchParams } from 'react-router-dom';
import type { CodingActivitySplit, CodingStatus } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useCodingActivity } from '../activity';
import { Card, LoadError, PAGE, PageTitle, Planned, STACK, TEXT_LINK, Waiting } from '../kit';
import { useCodingOverview } from '../queries';
import { useSuggestions } from '../suggestions/useSuggestions';
import { useAllTime, useCodingView } from '../view';
import { AGENT_NAMES, PATHS } from '../words';
import { Better } from './Better';
import { Cost } from './Cost';
import { DoNext } from './DoNext';
import { happeningsOf, mondayAgo, newModels } from './history';
import { InShort } from './InShort';
import { MainChart } from './MainChart';
import { NeedLook } from './NeedLook';
import { Numbers } from './Numbers';
import { Problems } from './Problems';
import { readQuestion, splitsOf, type Question } from './question';
import { useHomeChart } from './useHomeChart';
import { WhenTheyWorked } from './WhenTheyWorked';

const MAP_WEEKS = 26;

/**
 * The cards below the numbers. A wide window has the suggestions beside the chart, and a smaller
 * one has them beside the line of the weeks.
 */
const GRID =
  'grid gap-3 [&>*]:min-w-0 min-[1181px]:grid-cols-[minmax(0,1.75fr)_minmax(300px,1fr)] min-[1800px]:grid-cols-12';
const WHOLE = 'min-[1181px]:col-span-full';
const HALF = 'flex flex-col [&>*]:flex-1 min-[1800px]:col-span-6';

/** What the agents did, how well it went, and what to do next. No part waits for another. */
export function HomePage() {
  useDocumentTitle('Coding agents');
  const view = useCodingView();
  const scope = useAllTime();
  const { agents, projects = [] } = useOutletContext<CodingStatus>();
  const [search, setSearch] = useSearchParams();
  const question = readQuestion(search);
  const splits = splitsOf(question, view);
  const [picked, setPicked] = useState<CodingActivitySplit>();
  const split = picked && splits.includes(picked) ? picked : splits[0];

  const overviewQuery = useCodingOverview(view.query);
  const overview = overviewQuery.data;
  const isEmpty = overview?.done.total.sessions === 0;
  const chart = useHomeChart(split);
  const days = useCodingActivity({ ...scope, from: mondayAgo(MAP_WEEKS) }, 'day');
  const { findings } = useSuggestions();
  // Only all the time goes back further than the map of the days.
  const happenings = happeningsOf(view.period === 'all' ? chart.data : days.data, findings);

  const pick = (next: Question) => {
    // Each number starts with its own first split, and a split by project stays.
    if (next === question) return;
    if (next === 'wrong' || picked === 'problem') setPicked(undefined);
    setSearch(next === 'done' ? {} : { look: next }, { replace: true });
  };

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Home</PageTitle>
      {agents
        .filter((source) => source.found && !source.consented)
        .map(({ agent }) => (
          <p key={agent} className="m-0 text-xs">
            <Link to={PATHS.settings} className={TEXT_LINK}>
              {projects.length > 0
                ? `Continua reads only some projects of ${AGENT_NAMES[agent]}`
                : `Continua can read ${AGENT_NAMES[agent]} too`}
            </Link>
          </p>
        ))}
      {isEmpty ? (
        <Card label="What the agents did">
          <p className="m-0 text-fg-2">
            No sessions here. Choose a longer period at the top, or more projects.
          </p>
        </Card>
      ) : (
        <>
          {overviewQuery.isError && !overview ? (
            <LoadError
              title="Could not count your sessions."
              error={overviewQuery.error}
              onRetry={() => void overviewQuery.refetch()}
              retrying={overviewQuery.isFetching}
            />
          ) : (
            <>
              <Numbers
                activity={chart.isPlaceholderData ? undefined : chart.data}
                onPick={pick}
                overview={overview}
                question={question}
              />
              <p className="m-0 min-h-[28px] px-0.5 py-1 text-sm leading-[1.45] text-fg-2">
                {overview ? <InShort overview={overview} /> : null}
              </p>
            </>
          )}
        </>
      )}
      <div className={GRID}>
        {isEmpty ? null : (
          <div className={`${WHOLE} flex flex-col [&>*]:flex-1 min-[1800px]:!col-span-9`}>
            {chart.data ? (
              chart.data.slots.length > 0 ? (
                <MainChart
                  activity={chart.data}
                  happenings={happenings}
                  isOld={chart.isPlaceholderData}
                  onSplit={setPicked}
                  overview={overview}
                  question={question}
                  split={split}
                  splits={splits}
                />
              ) : null
            ) : chart.isError ? (
              <LoadError
                title="Could not load the chart."
                error={chart.error}
                onRetry={() => void chart.refetch()}
                retrying={chart.isFetching}
              />
            ) : (
              <Waiting className="h-[376px]" />
            )}
          </div>
        )}
        <div
          className={`order-1 flex flex-col [&>*]:flex-1 min-[1800px]:order-none ${isEmpty ? 'min-[1800px]:col-span-12' : 'min-[1800px]:col-span-3'}`}
        >
          <DoNext newest={newModels(days.data).at(-1)} />
        </div>
        {overview && !isEmpty && question === 'wrong' ? (
          <div className={WHOLE}>
            <Problems overview={overview} />
          </div>
        ) : null}
        {overview && !isEmpty && (question === 'cost' || question === 'tokens') ? (
          <div className={`${WHOLE} ${STACK}`}>
            <Cost overview={overview} onlyTokens={question === 'tokens'} />
          </div>
        ) : null}
        <div className={HALF}>
          <Better findings={findings} happenings={happenings} />
        </div>
        <div className={`order-1 min-[1800px]:order-none ${WHOLE} ${HALF}`}>
          <WhenTheyWorked days={days} />
        </div>
        {isEmpty ? null : (
          <div className={`order-1 min-[1800px]:order-none ${WHOLE}`}>
            <NeedLook />
          </div>
        )}
      </div>
      <div className="mt-1 max-w-[110ch] space-y-1 px-0.5 text-xs text-fg-3">
        {overview && overview.not_covered.length > 0 ? (
          <p className="m-0">What these numbers leave out: {overview.not_covered.join(' ')}</p>
        ) : null}
        <p className="m-0">
          Gemini in Antigravity, Cursor, and a summary written by AI: <Planned />
        </p>
        <p className="m-0">
          Claude Code and Codex can ask Continua what went wrong before, and what worked instead.{' '}
          <Link to={PATHS.connect} className={TEXT_LINK}>
            Connect an agent
          </Link>
        </p>
      </div>
    </div>
  );
}
