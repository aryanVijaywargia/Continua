import { Navigate } from 'react-router-dom';
import { useCodingStatus } from './queries';

/** `/` opens the coding agents once the person has let Continua read them, else the traces. */
export function StartPage() {
  const { data, isPending } = useCodingStatus();
  if (isPending) return null;
  const reads = data?.state === 'ready' || data?.state === 'importing';
  return <Navigate to={reads ? '/agents' : '/traces'} replace />;
}
