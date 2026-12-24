import { useState } from 'react';
import { Link, useOutletContext, useSearchParams } from 'react-router-dom';
import type { CodingActivitySplit, CodingStatus } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useCodingActivity } from '../activity';
import { Card, LoadError, PAGE, PageTitle, QUIET_ACTION, STACK, TEXT_LINK, Waiting } from '../kit';
import { useCodingOverview } from '../queries';
import { PartHead, Purpose } from '../simple';
import { useSuggestions } from '../suggestions/useSuggestions';
import { useAllTime, useCodingView } from '../view';
import { AGENT_NAMES, LIST, PATHS } from '../words';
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

/** The cards that stand side by side in a very wide window. */
const HALVES = 'grid items-start gap-3 [&>*]:min-w-0 min-[2160px]:grid-cols-2';

/** How well it went, what to do next, and what the agents did. No part waits for another. */
export function HomePage() {
  useDocumentTitle('Coding agents');
  const view = useCodingView();
  const scope = useAllTime();
  const { agents, projects = [] } = useOutletContext<CodingStatus>();
  const [search, setSearch] = useSearchParams();
  const question = readQuestion(search);
  const splits = splitsOf(question, view);
  const [showsMore, setShowsMore] = useState(false);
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

  const notRead = agents
    .filter((source) => source.found && !source.consented)
    .map(({ agent }) => AGENT_NAMES[agent]);

  const pick = (next: Question) => {
    // Each number starts with its own first split, and a split by project stays.
    if (next === question) return;
    if (next === 'wrong' || picked === 'problem') setPicked(undefined);
    setSearch(next === 'done' ? {} : { look: next }, { replace: true });
  };

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Home</PageTitle>
      <Purpose
        of="home"
        more="What went wrong in the chosen time, what you can do about it, and how much your agents worked and cost."
      >
        How is it going with your coding agents?
      </Purpose>
      {notRead.length > 0 ? (
        <p className="m-0 text-xs">
          <Link to={PATHS.settings} className={TEXT_LINK}>
            {projects.length > 0
              ? `Continua does not read all sessions of ${LIST.format(notRead)}`
              : `Continua can read ${LIST.format(notRead)} too`}
          </Link>
        </p>
      ) : null}
      {isEmpty ? (
        <Card label="What the agents did">
          <p className="m-0 text-fg-2">
            No sessions here. Choose a longer period at the top, or more projects.
          </p>
        </Card>
      ) : overview ? (
        <InShort overview={overview} />
      ) : overviewQuery.isError ? null : (
        <Waiting className="h-[76px]" />
      )}
      <DoNext newest={view.advanced ? newModels(days.data).at(-1) : undefined} />
      {isEmpty ? null : (
        <>
          <div className="-mb-3 mt-4">
            <PartHead
              note={
                overviewQuery.isError && !overview
                  ? undefined
                  : 'Click a number to see it in the chart.'
              }
            >
              What your agents did
            </PartHead>
          </div>
          {overviewQuery.isError && !overview ? (
            <LoadError
              title="Could not count your sessions."
              error={overviewQuery.error}
              onRetry={() => void overviewQuery.refetch()}
              retrying={overviewQuery.isFetching}
            />
          ) : (
            <Numbers
              activity={chart.isPlaceholderData ? undefined : chart.data}
              onPick={pick}
              overview={overview}
              question={question}
            />
          )}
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
          {overview && question === 'wrong' ? <Problems overview={overview} /> : null}
          {overview && (question === 'cost' || question === 'tokens') ? (
            <Cost overview={overview} onlyTokens={question === 'tokens'} />
          ) : null}
        </>
      )}
      {view.advanced ? null : (
        <button
          type="button"
          aria-expanded={showsMore}
          onClick={() => setShowsMore(!showsMore)}
          className={`w-fit max-w-full text-left !whitespace-normal ${QUIET_ACTION}`}
        >
          {showsMore ? 'Show less' : 'Show more: week by week, by hour, and the last problems'}
        </button>
      )}
      {view.advanced || showsMore ? (
        <div className={HALVES}>
          <Better findings={findings} happenings={happenings} />
          <WhenTheyWorked days={days} />
          {isEmpty ? null : (
            <div className="min-[2160px]:col-span-full">
              <NeedLook />
            </div>
          )}
        </div>
      ) : null}
      {overview && overview.not_covered.length > 0 ? (
        <p className="m-0 mt-1 max-w-[76ch] px-0.5 text-xs text-fg-3">
          What these numbers leave out: {overview.not_covered.join(' ')}
        </p>
      ) : null}
    </div>
  );
}
