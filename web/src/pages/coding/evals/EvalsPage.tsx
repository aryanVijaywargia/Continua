import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  LoadError,
  PAGE,
  PageTitle,
  Planned,
  SECOND_ACTION,
  SectionTitle,
  TD,
  TH,
  WaitingRows,
} from '../kit';
import { useSuggestions } from '../suggestions/useSuggestions';
import { draftPath, findingPath, findingTitle } from '../words';

/** What an eval is, and the ones that Continua can write today. It cannot run them yet. */
export function EvalsPage() {
  useDocumentTitle('Evals');
  const { findingsQuery, openFindings } = useSuggestions();
  const ready = openFindings
    .filter(({ drafts, drafts_off }) => !drafts_off && drafts.includes('eval'))
    .map((finding) => ({ finding, title: findingTitle(finding) }));

  return (
    <div className={PAGE}>
      <PageTitle lead="An eval is a small test that you can repeat: a task, and a check that says whether the agent got it right. Run it with a skill and without it, on each model, and you know whether the skill is worth keeping.">
        Evals
      </PageTitle>
      <div className="mt-5 grid gap-3 md:grid-cols-3">
        <Way title="Works today: Continua writes the eval">
          From something that came back in your sessions. You get a folder of files to read, change
          and keep. Harbor and the tools that read its task folders can run it.
        </Way>
        <Way planned title="Continua runs it">
          It repeats the task with the skill and without it, on the models that you pick, and shows
          the results here. It says first how many runs that is.
        </Way>
        <Way planned title="A connected agent runs it">
          Connect Claude Code or Codex and say “run the evals”. The agent does the runs, and
          Continua keeps the results.
        </Way>
      </div>
      <section aria-labelledby="ready" className="mt-9">
        <SectionTitle id="ready">Evals that Continua can write now</SectionTitle>
        <p className="m-0 mt-1 max-w-[72ch] text-[13px] leading-[1.5] text-fg-2">
          An eval belongs to one project, because it repeats a task of that project. Run it again
          when a new model comes out.
        </p>
        {findingsQuery.isError && !findingsQuery.data ? (
          <LoadError
            title="Could not load what came back in your sessions."
            error={findingsQuery.error}
            onRetry={() => void findingsQuery.refetch()}
          />
        ) : findingsQuery.isPending ? (
          <WaitingRows rows={3} />
        ) : ready.length === 0 ? (
          <p className="mt-4 border-t border-line pt-5 text-fg-2">
            None right now. Continua can write one when something comes back in several sessions of
            a project, and it has the text of those sessions.
          </p>
        ) : (
          <table className="mt-2 w-full border-separate border-spacing-0">
            <thead className="max-md:sr-only">
              <tr>
                <th scope="col" className={TH}>
                  Came from
                </th>
                <th scope="col" className={`${TH} max-md:hidden`}>
                  Project
                </th>
                <th scope="col" className={`${TH} max-md:hidden`}>
                  Results
                </th>
                <th scope="col" className={TH}>
                  <span className="sr-only">Draft</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {ready.map(({ finding, title }) => (
                <tr key={finding.id}>
                  <th scope="row" className={`${TD} text-left`}>
                    <Link to={findingPath(finding.id)} className="font-semibold hover:underline">
                      {title}
                    </Link>
                    <span className="block text-[13px] font-normal text-fg-3 md:hidden">
                      {finding.repository.name}
                    </span>
                  </th>
                  <td className={`${TD} text-fg-2 max-md:hidden`}>{finding.repository.name}</td>
                  <td className={`${TD} text-fg-3 max-md:hidden`}>
                    <Planned />
                  </td>
                  <td className={`${TD} text-right`}>
                    <Link to={draftPath(finding.id, 'eval')} className={SECOND_ACTION}>
                      See the draft
                    </Link>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
    </div>
  );
}

function Way({
  children,
  planned,
  title,
}: {
  children: ReactNode;
  planned?: boolean;
  title: string;
}) {
  return (
    <section
      className={`rounded-[10px] border px-[18px] py-4 ${planned ? 'border-dashed border-line-strong' : 'border-line-strong'}`}
    >
      <h2 className="m-0 text-sm font-bold">
        {title} {planned ? <Planned /> : null}
      </h2>
      <p className="m-0 mt-1.5 leading-[1.5] text-fg-2">{children}</p>
    </section>
  );
}
