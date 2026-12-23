import type { RunStep } from '../../api/client';
import { compactJson } from '../../utils/safeJson';
import { visibleText } from '../../utils/visibleText';
import { queryErrorMessage } from '../traceDetail/queryError';
import { argumentDiff } from './argumentDiff';
import { useStepValue } from './usePayloadValue';

/** Where the arguments of a call differ from those of a recorded step. */
export function ArgumentDiffTable({ callArgs, step }: { callArgs: unknown; step: RunStep }) {
  const recorded = useStepValue(step, 'input');
  if (callArgs === undefined || recorded.loading) {
    return <p className="m-0 text-xs text-fg-2">Loading the arguments…</p>;
  }
  if (recorded.error) {
    return (
      <p className="m-0 text-xs text-err">
        Could not load the arguments of step {step.seq}: {queryErrorMessage(recorded.error)}
      </p>
    );
  }
  const changes = argumentDiff(callArgs, recorded.value);
  if (changes.length === 0) {
    return (
      <p className="m-0 text-xs text-fg-2">
        The arguments are the same as those of step {step.seq}.
      </p>
    );
  }
  // A long value scrolls in its cell.
  const show = (value: unknown) => (
    <div className="max-h-24 overflow-y-auto">
      {value === undefined ? '—' : visibleText(compactJson(value))}
    </div>
  );
  return (
    <table aria-label="Argument diff" className="w-full border-collapse font-mono text-xs">
      <thead>
        <tr className="text-left text-fg-3">
          <th className="border-b border-line py-1 pr-2 font-normal">Path</th>
          <th className="border-b border-line py-1 pr-2 font-normal">This call</th>
          <th className="border-b border-line py-1 font-normal">Step {step.seq}</th>
        </tr>
      </thead>
      <tbody>
        {changes.map((change) => (
          <tr key={change.path} className="align-top">
            <td className="border-b border-line py-1 pr-2 text-fg-2">{visibleText(change.path)}</td>
            <td className="border-b border-line py-1 pr-2 text-accent [overflow-wrap:anywhere]">
              {show(change.call)}
            </td>
            <td className="border-b border-line py-1 text-fg-2 [overflow-wrap:anywhere]">
              {show(change.recorded)}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
