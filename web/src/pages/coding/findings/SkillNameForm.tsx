import { useId, useState, type FormEvent } from 'react';
import type { CodingFinding } from '../../../api/coding';
import { Action, QUIET_ACTION } from '../kit';
import { useCodingDraft, useDraftEdit } from '../queries';
import { skillName } from './draftText';

/** The names that the contract allows. */
const NAME = /^[a-z0-9][a-z0-9-]{0,63}$/;

/** Asks for the name of the skill that the user made, so its use can be counted. */
export function SkillNameForm({
  busy,
  finding,
  onCancel,
  onSave,
}: {
  busy: boolean;
  finding: CodingFinding;
  onCancel: () => void;
  onSave: (name: string) => void;
}) {
  const id = useId();
  const { data: draft } = useCodingDraft(finding.id, 'skill');
  const [edit] = useDraftEdit(finding.id, 'skill');
  const [typed, setTyped] = useState<string>();
  const [bad, setBad] = useState(false);
  const files = edit ?? draft?.files;
  const name = typed ?? (files ? skillName(files[0].text) : undefined) ?? '';
  const submit = (event: FormEvent) => {
    event.preventDefault();
    const valid = NAME.test(name);
    setBad(!valid);
    if (valid) onSave(name);
  };
  return (
    <form onSubmit={submit} noValidate>
      <label htmlFor={id} className="block text-[13px] font-medium text-fg">
        Name of the skill
      </label>
      <input
        id={id}
        autoFocus
        value={name}
        spellCheck={false}
        autoComplete="off"
        aria-invalid={bad}
        aria-describedby={bad ? `${id}-bad` : undefined}
        onChange={(event) => {
          setTyped(event.target.value);
          setBad(false);
        }}
        className="mt-1.5 h-8 w-full rounded-[7px] border border-line-strong bg-ground px-2.5 font-mono text-[13px] text-fg outline-none focus-visible:ring-2 focus-visible:ring-accent aria-[invalid=true]:border-err"
      />
      {bad ? (
        <p id={`${id}-bad`} role="alert" className="m-0 mt-1 text-xs text-err">
          Use the name from the SKILL.md: small letters, numbers and hyphens.
        </p>
      ) : null}
      <div className="mt-2.5 flex gap-2">
        <Action type="submit" busy={busy}>
          Save the name
        </Action>
        <button type="button" className={QUIET_ACTION} onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}
