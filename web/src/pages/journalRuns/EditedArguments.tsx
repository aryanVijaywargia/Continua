import type { Gate, RunStep } from '../../api/client';
import { queryErrorMessage } from '../traceDetail/queryError';
import { DiffTable } from './ArgumentDiffTable';
import { useGateEdits, useGateInput, useStepValue } from './usePayloadValue';

type Loaded = ReturnType<typeof useStepValue>;

/** What a person changed in the arguments of the call before they approved it. */
export function GateEdits({ gate }: { gate: Gate }) {
  return <EditedArguments original={useGateInput(gate)} edited={useGateEdits(gate)} />;
}

/** The arguments of the agent next to those that the step ran with. */
export function StepEdits({ step }: { step: RunStep }) {
  return (
    <EditedArguments
      original={useStepValue(step, 'input')}
      edited={useStepValue(step, 'effective_input')}
    />
  );
}

function EditedArguments({ edited, original }: { edited: Loaded; original: Loaded }) {
  const error = original.error ?? edited.error;
  if (error) {
    return (
      <p className="m-0 text-xs text-err">
        Could not load the edited arguments: {queryErrorMessage(error)}
      </p>
    );
  }
  if (original.loading || edited.loading) {
    return <p className="m-0 text-xs text-fg-2">Loading the edited arguments…</p>;
  }
  return (
    <DiffTable
      name="Edited arguments"
      left={{ label: 'The agent sent', value: original.value }}
      right={{ label: 'The call ran with', value: edited.value }}
    />
  );
}
