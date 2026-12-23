import { Link, type To } from 'react-router-dom';
import type { Gate } from '../../api/client';

/** The run that opened the gate, when it is another run: an armed fork that holds a write. */
export function GateOrigin({ gate, runTo }: { gate: Gate; runTo: (runId: string) => To }) {
  if (gate.origin_run_id === gate.run_id) {
    return null;
  }
  const link = (
    <Link className="font-mono text-accent hover:underline [overflow-wrap:anywhere]" to={runTo(gate.origin_run_id)}>
      {gate.origin_run_id}
    </Link>
  );
  return gate.kind === 'approval' ? (
    <span className="text-fg-2">
      The armed fork {link} holds this write. Bind, release, or cancel the fork to end the hold.
    </span>
  ) : (
    <span className="text-fg-2">Opened by run {link}.</span>
  );
}
