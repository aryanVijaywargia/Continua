import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { fullName } from '../projectLook';
import {
  Card,
  CardHead,
  Chip,
  DUO,
  LoadError,
  PAGE,
  PageTitle,
  Planned,
  SECOND_ACTION,
  STACK,
  TD,
  TH,
  Waiting,
} from '../kit';
import { useSuggestions } from '../suggestions/useSuggestions';
import { draftPath, findingPath, findingTitle } from '../words';

/** The evals that Continua can write today, and what an eval is good for. It cannot run them yet. */
export function EvalsPage() {
  useDocumentTitle('Evals');
  const { findingsQuery, openFindings } = useSuggestions();
  const ready = openFindings
    .filter(({ drafts, drafts_off }) => !drafts_off && drafts.includes('eval'))
    .map((finding) => ({ finding, title: findingTitle(finding) }));

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle lead="An eval is a small test that you can repeat: a task, and a check that says whether the agent got it right.">
        Evals
      </PageTitle>
      <div className={DUO}>
        {findingsQuery.isError && !findingsQuery.data ? (
          <LoadError
            title="Could not load what came back in your sessions."
            error={findingsQuery.error}
            onRetry={() => void findingsQuery.refetch()}
          />
        ) : findingsQuery.isPending ? (
          <Waiting className="h-[240px]" />
        ) : (
          <Card labelledBy="ready">
            <CardHead
              id="ready"
              title="Evals that Continua can write now"
              note="Each repeats a task of one project"
            />
            {ready.length === 0 ? (
              <p className="m-0 text-fg-2">
                None right now. Continua can write one when something comes back in several sessions
                of a project, and it has the text of those sessions.
              </p>
            ) : (
              <table className="w-full table-fixed border-separate border-spacing-0">
                <thead className="max-md:sr-only">
                  <tr>
                    <th scope="col" className={TH}>
                      Came from
                    </th>
                    <th scope="col" className={`${TH} w-[22%] max-md:hidden`}>
                      Project
                    </th>
                    <th scope="col" className={`${TH} w-[122px]`}>
                      <span className="sr-only">Draft</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {ready.map(({ finding, title }) => (
                    <tr key={finding.id} className="hover:bg-hover">
                      <th scope="row" className={`${TD} text-left font-normal`}>
                        <Link
                          to={findingPath(finding.id)}
                          title={title}
                          className="block truncate font-medium text-fg underline-offset-[3px] hover:underline max-md:line-clamp-2 max-md:whitespace-normal"
                        >
                          {title}
                        </Link>
                        <span className="block truncate text-xs text-fg-3 md:hidden">
                          {fullName(finding.repository)}
                        </span>
                      </th>
                      <td className={`${TD} truncate text-fg-2 max-md:hidden`}>
                        {fullName(finding.repository)}
                      </td>
                      <td className={`${TD} text-right`}>
                        <Link
                          to={draftPath(finding.id, 'eval')}
                          aria-label={`See the draft: ${title}`}
                          className={SECOND_ACTION}
                        >
                          See the draft
                        </Link>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </Card>
        )}
        <Card labelledBy="use">
          <CardHead id="use" title="What you can do with an eval" />
          <ul className="m-0 list-none p-0">
            <Way mark={<Chip tone="good">Works today</Chip>} title="Continua writes it">
              You get a folder of files to read, change and keep. Harbor and the tools that read its
              task folders can run it. Run it again when a new model comes out.
            </Way>
            <Way mark={<Planned />} title="Continua runs it">
              With a skill and without it, on the models that you pick, so you know whether the
              skill is worth keeping. It says first how many runs that is.
            </Way>
            <Way mark={<Planned />} title="A connected agent runs it">
              Say “run the evals” to Claude Code or Codex. Continua keeps the results.
            </Way>
          </ul>
        </Card>
      </div>
    </div>
  );
}

function Way({ children, mark, title }: { children: ReactNode; mark: ReactNode; title: string }) {
  return (
    <li className="border-t border-line py-2.5 first:border-t-0 first:pt-1 last:pb-0">
      <span className="flex items-center justify-between gap-2">
        <span className="font-medium">{title}</span>
        {mark}
      </span>
      <p className="m-0 mt-0.5 text-xs leading-[1.5] text-fg-3">{children}</p>
    </li>
  );
}
