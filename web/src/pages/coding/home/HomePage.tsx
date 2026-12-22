import { Link2 } from 'lucide-react';
import { Link, useOutletContext, useSearchParams } from 'react-router-dom';
import type { CodingOverview, CodingStatus } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { Label, LoadError, PAGE, PageTitle, SECOND_ACTION, TEXT_LINK, Waiting } from '../kit';
import { useCodingOverview } from '../queries';
import { useScopeName } from '../useScopeName';
import { periodTitle, useCodingView } from '../view';
import { AGENT_NAMES, PATHS } from '../words';
import { Activity } from './Activity';
import { Cost } from './Cost';
import { DoNext } from './DoNext';
import { InShort } from './InShort';
import { Problems } from './Problems';
import { readQuestion } from './question';
import { QuestionTiles } from './QuestionTiles';
import { Weeks } from './Weeks';

/** The state of the person's agents: in short, what to do next, and three questions to look into. */
export function HomePage() {
  useDocumentTitle('Coding agents');
  const { period, query } = useCodingView();
  const { agents, projects = [] } = useOutletContext<CodingStatus>();
  const scopeName = useScopeName();
  const overviewQuery = useCodingOverview(query);
  const overview = overviewQuery.data;

  return (
    <div className={PAGE}>
      <PageTitle>
        {scopeName}, {periodTitle(period)}
      </PageTitle>
      {agents
        .filter((source) => source.found && !source.consented)
        .map(({ agent }) => (
          <p key={agent} className="m-0 mt-2 text-[13px]">
            <Link to={PATHS.settings} className={TEXT_LINK}>
              {projects.length > 0
                ? `Continua reads only some projects of ${AGENT_NAMES[agent]}`
                : `Continua can read ${AGENT_NAMES[agent]} too`}
            </Link>
          </p>
        ))}
      {overviewQuery.isError && !overview ? (
        <LoadError
          title="Could not count your sessions."
          error={overviewQuery.error}
          onRetry={() => void overviewQuery.refetch()}
          retrying={overviewQuery.isFetching}
        />
      ) : null}
      {/* What to do next has its own requests, and no part waits for another. */}
      <div className="mt-5 grid gap-x-[52px] gap-y-7 border-b border-line pb-7 lg:grid-cols-2">
        <div className="min-w-0">
          {overview ? (
            <>
              <InShort overview={overview} />
              <Weeks overview={overview} />
            </>
          ) : overviewQuery.isPending ? (
            <>
              <Waiting className="h-[132px]" />
              <Waiting className="mt-6 h-[128px]" />
            </>
          ) : null}
        </div>
        <DoNext weeks={overview?.weeks} />
      </div>
      {overview ? (
        <LookCloser overview={overview} />
      ) : overviewQuery.isPending ? (
        <>
          <Waiting className="mt-6 h-[176px]" />
          <Waiting className="mt-7 h-[240px]" />
        </>
      ) : null}
      <ConnectCard />
    </div>
  );
}

/** The three questions, and the long answer to the picked one. */
function LookCloser({ overview }: { overview: CodingOverview }) {
  const [search, setSearch] = useSearchParams();
  const question = readQuestion(search);
  const Answer = { done: Activity, wrong: Problems, cost: Cost }[question];
  return (
    <>
      {overview.done.total.sessions === 0 ? (
        <p className="mt-7 text-fg-2">
          No sessions here. Choose a longer period at the top, or more projects.
        </p>
      ) : (
        <>
          <Label className="mt-6">Look closer: pick a question</Label>
          <QuestionTiles
            overview={overview}
            question={question}
            onPick={(next) => setSearch(next === 'done' ? {} : { look: next }, { replace: true })}
          />
          <Answer overview={overview} />
        </>
      )}
      {overview.not_covered.length > 0 ? (
        <p className="m-0 mt-9 max-w-[76ch] text-[12.5px] leading-[1.5] text-fg-3">
          What these numbers leave out: {overview.not_covered.join(' ')}
        </p>
      ) : null}
    </>
  );
}

function ConnectCard() {
  return (
    <section className="mt-11 flex flex-wrap items-center gap-x-5 gap-y-3 rounded-[10px] border border-line-strong px-[22px] py-[18px]">
      <Link2 aria-hidden="true" strokeWidth={1.75} className="h-[22px] w-[22px] text-accent" />
      <div className="min-w-0 flex-[1_1_300px]">
        <h2 className="m-0 text-sm font-bold">Let your agent read this for you</h2>
        <p className="m-0 mt-0.5 max-w-[70ch] leading-[1.5] text-fg-2">
          Claude Code and Codex can ask Continua what went wrong before, what worked instead, and
          which skills are really used.
        </p>
      </div>
      <Link to={PATHS.connect} className={SECOND_ACTION}>
        Connect an agent
      </Link>
    </section>
  );
}
