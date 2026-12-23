import { useState } from 'react';
import { Link, type To } from 'react-router-dom';
import type { Gate, RunDetail } from '../../api/client';
import { Btn } from '../../components/DebuggerKit';
import { StatusPill } from '../../components/ui/StatusPill';
import { GateDialog } from './GateDialog';
import { GATE_CHOICES, GATE_KIND_LABELS, UNDO_GATE_CHOICES, gateToolName, isUndoGate } from './gateChoices';

/** The gates that the run's calls wait or waited on, with a Decide action for each pending one. */
export function RunGates({ run, runTo }: { run: RunDetail; runTo: (runId: string) => To }) {
  const [decidingId, setDecidingId] = useState<string | null>(null);
  // The dialog decides the gate as the last poll read it; a gate that left the run closes it.
  const deciding = run.gates.find((gate) => gate.id === decidingId);
  if (run.gates.length === 0) {
    return null;
  }
  return (
    <section aria-label="Gates" className="grid gap-1.5 text-xs">
      <h3 className="m-0 text-[11px] uppercase tracking-[0.04em] text-fg-3">Gates · {run.gates.length}</h3>
      <ul className="m-0 grid list-none gap-2 p-0">
        {run.gates.map((gate) => {
          const choices = isUndoGate(run, gate) ? UNDO_GATE_CHOICES : GATE_CHOICES[gate.kind];
          return (
            <li key={gate.id} className="grid gap-1 rounded-[3px] border border-line px-3 py-2">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-medium">
                  {isUndoGate(run, gate) ? 'Undo in doubt' : GATE_KIND_LABELS[gate.kind]}
                </span>
                <span className="font-mono text-fg-2 [overflow-wrap:anywhere]">
                  step {gate.seq} {gate.server || gate.tool ? gateToolName(gate) : ''}
                </span>
                <StatusPill className="ml-auto text-xs" status={gate.status} />
                {gate.status === 'pending' ? (
                  <Btn
                    kind="secondary"
                    size="sm"
                    type="button"
                    aria-label={`Decide gate of step ${gate.seq}`}
                    onClick={() => setDecidingId(gate.id)}
                  >
                    Decide
                  </Btn>
                ) : null}
              </div>
              {gate.decision ? (
                <span className="text-fg-2">
                  Decision:{' '}
                  {choices.find((choice) => choice.verdict === gate.decision?.verdict)
                    ?.label ?? gate.decision.verdict}
                  {gate.decision.candidate_seq !== undefined
                    ? ` (recorded step ${gate.decision.candidate_seq})`
                    : ''}
                </span>
              ) : null}
              <GateOrigin gate={gate} runTo={runTo} />
            </li>
          );
        })}
      </ul>
      {deciding ? (
        <GateDialog
          forUndo={isUndoGate(run, deciding)}
          gate={deciding}
          sourceRunId={run.source_run_id}
          onClose={() => setDecidingId(null)}
        />
      ) : null}
    </section>
  );
}

/** The run that opened the gate, when it is another run: an armed fork that holds a write. */
function GateOrigin({ gate, runTo }: { gate: Gate; runTo: (runId: string) => To }) {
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
