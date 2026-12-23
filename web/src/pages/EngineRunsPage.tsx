import { useDocumentTitle } from '../hooks/useDocumentTitle';
import { JournalRuns } from './journalRuns/JournalRuns';

/** The runs of the server's engine. */
export function EngineRunsPage() {
  useDocumentTitle('Engine runs');
  return <JournalRuns />;
}
