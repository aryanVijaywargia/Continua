import type { Gate, GateScope } from '../../api/client';
import { JsonField } from './ActionDialog';
import { takesScope, type ApprovalTerms } from './approvalTerms';
import { formatJson } from './jsonText';

const SCOPES: readonly { scope: GateScope; label: string; help: string }[] = [
  { scope: 'once', label: 'This call', help: 'The next call asks again.' },
  {
    scope: 'run_tool_args',
    label: 'Also equal calls of this run',
    help: 'Later calls of this run with the same tool and the same arguments run and do not ask.',
  },
  {
    scope: 'run_tool',
    label: 'All calls of this run to this tool',
    help: 'They run with any arguments, when the same policy rule asks for their approval.',
  },
];

/** The edits and the scope of an approval. callArgs is undefined while the arguments load. */
export function ApprovalOptions({
  callArgs,
  error,
  gate,
  onChange,
  terms,
}: {
  callArgs: unknown;
  error: string | null;
  gate: Gate;
  onChange: (terms: ApprovalTerms) => void;
  terms: ApprovalTerms;
}) {
  const isEditing = terms.argsText !== undefined;
  return (
    <>
      <label className="flex items-center gap-2">
        <input
          type="checkbox"
          checked={isEditing}
          disabled={callArgs === undefined}
          onChange={(event) =>
            onChange({ scope: 'once', argsText: event.target.checked ? formatJson(callArgs) : undefined })
          }
        />
        Edit the arguments
      </label>
      {isEditing ? (
        <JsonField
          error={error}
          help={
            <>
              The call runs with these arguments, and the agent hears that a person edited them.
              {takesScope(gate) ? ' The approval is for this call only.' : ''}
            </>
          }
          label="Arguments to run with (JSON)"
          value={terms.argsText ?? ''}
          onChange={(argsText) => onChange({ ...terms, argsText })}
        />
      ) : takesScope(gate) ? (
        <fieldset className="m-0 grid gap-2 border-0 p-0">
          <legend className="mb-1.5 text-xs font-medium">Approve</legend>
          {SCOPES.map(({ help, label, scope }) => (
            <label key={scope} className="flex items-start gap-2">
              <input
                type="radio"
                name="scope"
                className="mt-1"
                checked={terms.scope === scope}
                value={scope}
                onChange={() => onChange({ scope })}
              />
              <span>
                <span className="font-medium">{label}</span>
                <span className="block text-xs text-fg-2">{help}</span>
              </span>
            </label>
          ))}
        </fieldset>
      ) : null}
    </>
  );
}
