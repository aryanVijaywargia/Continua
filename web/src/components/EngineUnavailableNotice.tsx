import { Workflow } from 'lucide-react';
import { Link } from 'react-router-dom';
import { buildProjectPath } from '../utils/projectSearchParams';

/**
 * Takes the place of a Go workflow engine page on a server that stores its data
 * in SQLite (no DATABASE_URL). The runs of that server are in the journal.
 */
export function EngineUnavailableNotice({ projectId }: { projectId?: string }) {
  return (
    <section
      data-state="engine-unavailable"
      className="flex flex-col items-center gap-2.5 px-6 py-14 text-center"
    >
      <span className="inline-flex h-[38px] w-[38px] items-center justify-center rounded-full bg-code text-fg-2">
        <Workflow aria-hidden="true" className="h-[19px] w-[19px]" strokeWidth={1.5} />
      </span>
      <h2 className="font-condensed text-base font-semibold text-fg">
        This page is for the Go workflow engine
      </h2>
      <p className="max-w-[430px] text-[13px] leading-[1.6] text-fg-2">
        This server stores its data in SQLite and shows the runs that it records on the{' '}
        <Link
          className="text-accent hover:underline"
          to={buildProjectPath('/engine/runs', projectId)}
        >
          Engine runs page
        </Link>
        . Go workflows need Postgres: to run them, start the server with{' '}
        <code className="font-mono text-xs">DATABASE_URL</code> set.
      </p>
    </section>
  );
}
