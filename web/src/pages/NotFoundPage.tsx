import { Link, useLocation } from 'react-router-dom';
import { PageHeader } from '../components/ui/PageHeader';
import { useDocumentTitle } from '../hooks/useDocumentTitle';
import {
  buildProjectPath,
  getProjectIdFromSearchParams,
} from '../utils/projectSearchParams';

export function NotFoundPage() {
  useDocumentTitle('Page not found');
  const location = useLocation();
  const projectId = getProjectIdFromSearchParams(new URLSearchParams(location.search));

  return (
    <>
      <PageHeader
        title="Page not found"
        description={
          <>
            No console page matches <code className="font-mono">{location.pathname}</code>.
          </>
        }
      />
      <div className="px-6 py-5">
        <Link
          to={buildProjectPath('/traces', projectId)}
          className="inline-flex h-7 items-center rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-2.5 text-xs font-medium text-[var(--c-text-primary)] transition hover:border-[var(--c-border-strong)]"
        >
          Go to Traces
        </Link>
      </div>
    </>
  );
}
