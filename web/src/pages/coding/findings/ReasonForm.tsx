import { useId, useState, type FormEvent } from 'react';
import { Action, QUIET_ACTION } from '../kit';

const MAX_REASON = 500;

/** Asks why the user says no, and does not go on without a reason. */
export function ReasonForm({
  busy,
  first = '',
  label,
  onCancel,
  onSave,
}: {
  busy: boolean;
  /** The reason that is there already. */
  first?: string;
  label: string;
  onCancel: () => void;
  onSave: (reason: string) => void;
}) {
  const id = useId();
  const [reason, setReason] = useState(first);
  const [missing, setMissing] = useState(false);
  const submit = (event: FormEvent) => {
    event.preventDefault();
    const text = reason.trim();
    setMissing(!text);
    if (text) onSave(text);
  };
  return (
    <form onSubmit={submit} noValidate>
      <label htmlFor={id} className="block text-[13px] font-medium text-fg">
        {label}
      </label>
      <textarea
        id={id}
        autoFocus
        rows={3}
        maxLength={MAX_REASON}
        value={reason}
        aria-invalid={missing}
        aria-describedby={missing ? `${id}-missing` : undefined}
        onChange={(event) => {
          setReason(event.target.value);
          setMissing(false);
        }}
        className="mt-1.5 w-full resize-y rounded-[7px] border border-line-strong bg-ground px-2.5 py-2 text-[13px] text-fg outline-none focus-visible:ring-2 focus-visible:ring-accent aria-[invalid=true]:border-err"
      />
      {missing ? (
        <p id={`${id}-missing`} role="alert" className="m-0 mt-1 text-xs text-err">
          Write a reason first. A few words are enough.
        </p>
      ) : null}
      <div className="mt-2.5 flex gap-2">
        <Action type="submit" busy={busy}>
          Save the reason
        </Action>
        <button type="button" className={QUIET_ACTION} onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}
