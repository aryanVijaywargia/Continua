import { useQuery } from '@tanstack/react-query';
import { lazy, Suspense } from 'react';
import { useParams } from 'react-router-dom';
import { serverHealthQueryOptions } from '../../hooks/useAIEnabled';
import { UUID_PATTERN } from '../../utils/projectSearchParams';
import { NotFoundPage } from '../NotFoundPage';

const InvestigatePage = lazy(async () => ({
  default: (await import('../InvestigatePage')).InvestigatePage,
}));

/** The page exists only on a server with the AI features. It loads when the user opens it. */
export function InvestigateRoute() {
  const { threadId } = useParams();
  const healthQuery = useQuery(serverHealthQueryOptions);
  const loading = <p className="m-0 px-5 py-4 text-xs text-fg-3">Loading…</p>;

  if (healthQuery.isPending) {
    return loading;
  }
  if (!healthQuery.data?.ai || (threadId && !UUID_PATTERN.test(threadId))) {
    return <NotFoundPage />;
  }
  return (
    <Suspense fallback={loading}>
      <InvestigatePage />
    </Suspense>
  );
}
