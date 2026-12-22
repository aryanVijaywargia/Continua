import { Navigate } from 'react-router-dom';
import { useCodingStatus } from './queries';

/** `/` opens the coding agents once the person has let Continua read them, else the traces. */
export function StartPage() {
  const { data, failureCount } = useCodingStatus();
  // The first failure is enough: the traces need no answer about the coding agents.
  if (!data && failureCount === 0) return null;
  const reads = data?.state === 'ready' || data?.state === 'importing';
  return <Navigate to={reads ? '/agents' : '/traces'} replace />;
}
