import { useLocation } from 'react-router-dom';
import { NotFoundState } from '../components/ui/PageState';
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
    <NotFoundState
      title="Page not found"
      description={
        <>
          No console page matches <code className="font-mono">{location.pathname}</code>.
        </>
      }
      linkLabel="Go to Traces"
      linkTo={buildProjectPath('/traces', projectId)}
    />
  );
}
