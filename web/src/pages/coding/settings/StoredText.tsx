import { useState } from 'react';
import type { CodingStatus } from '../../../api/coding';
import { formatBytes } from '../../../utils/format';
import { ConfirmDialog } from '../ConfirmDialog';
import { SECOND_ACTION, Segmented } from '../kit';
import {
  isShorter,
  useCodingCleanUp,
  useCodingRepairs,
  useDeleteCodingData,
  useUpdateCodingSettings,
} from '../queries';
import { Group, Problem, Row } from '../Row';
import { plural } from '../words';

const KEEP_CHOICES = [
  { value: '30', label: '30 days' },
  { value: '90', label: '90 days' },
  { value: '0', label: 'For ever' },
] as const;
type KeepDays = CodingStatus['settings']['keep_text_days'];

/** How long Continua keeps private text, and the way to delete all of it. */
export function StoredText({ status }: { status: CodingStatus }) {
  const { hide_text, keep_text_days } = status.settings;
  const update = useUpdateCodingSettings();
  const deletion = useDeleteCodingData();
  const [asking, setAsking] = useState<'hide' | 'shorten' | 'delete' | null>(null);
  const cleanUp = useCodingCleanUp({}, asking === 'delete');
  const changed = cleanUp.data?.done.filter(({ state }) => state === 'off') ?? [];
  const switchedOff = changed.filter(({ kind }) => kind !== 'advice');
  const repairs = useCodingRepairs().data?.repairs ?? [];
  const written =
    changed.length > switchedOff.length || repairs.some(({ state }) => state === 'saved');
  const [nextDays, setNextDays] = useState<KeepDays>(keep_text_days);
  const close = () => setAsking(null);
  const keepFor = (days: KeepDays) => {
    if (!isShorter(days, keep_text_days)) {
      update.mutate({ keep_text_days: days });
      return;
    }
    setNextDays(days);
    setAsking('shorten');
  };

  return (
    <Group
      title="What Continua keeps"
      note={`${plural(status.import?.sessions ?? 0, 'session')}, ${formatBytes(status.stored_bytes)}, in a file of its own on this computer`}
    >
      <Row
        title="Keep text for"
        help="Prompts, commands and results. Numbers and times stay until you delete them."
      >
        <Segmented
          label="Keep text for"
          options={KEEP_CHOICES}
          value={String(keep_text_days) as (typeof KEEP_CHOICES)[number]['value']}
          onChange={(value) => keepFor(Number(value) as KeepDays)}
        />
      </Row>
      <Row
        title="Store no text"
        help={
          hide_text
            ? 'On. New sessions bring only numbers, times and names of tools.'
            : 'Keep only numbers, times and names of tools.'
        }
      >
        {hide_text ? (
          <button
            type="button"
            className={SECOND_ACTION}
            onClick={() => update.mutate({ hide_text: false })}
          >
            Store text again
          </button>
        ) : (
          <button type="button" className={SECOND_ACTION} onClick={() => setAsking('hide')}>
            Delete the text and store no more
          </button>
        )}
      </Row>
      <Row
        title="Delete everything"
        help="Continua’s copy of all sessions and findings, and the results of skill tests. The files of your agents stay."
      >
        <button
          type="button"
          className={`${SECOND_ACTION} !text-err`}
          onClick={() => setAsking('delete')}
        >
          Delete all sessions
        </button>
      </Row>
      {update.isError ? <Problem>{update.error.message}</Problem> : null}
      {asking === 'hide' ? (
        <ConfirmDialog
          title="Delete the text of all sessions?"
          action="Delete the text"
          busy={update.isPending}
          error={update.error}
          onClose={close}
          onConfirm={() => update.mutate({ hide_text: true }, { onSuccess: close })}
        >
          Titles, prompts, commands and results go away, and Continua stores no new ones. Numbers
          and times stay. This cannot be undone.
        </ConfirmDialog>
      ) : null}
      {asking === 'shorten' ? (
        <ConfirmDialog
          title={`Keep text for ${nextDays} days only?`}
          action="Delete the older text"
          busy={update.isPending}
          error={update.error}
          onClose={close}
          onConfirm={() => update.mutate({ keep_text_days: nextDays }, { onSuccess: close })}
        >
          Prompts, commands and results that are older go away now. Numbers and times stay. This
          cannot be undone.
        </ConfirmDialog>
      ) : null}
      {asking === 'delete' ? (
        <ConfirmDialog
          title="Delete all sessions from Continua?"
          action="Delete all sessions"
          busy={deletion.isPending}
          error={deletion.error}
          onClose={close}
          onConfirm={() => deletion.mutate(undefined, { onSuccess: close })}
        >
          Continua deletes its copy of {plural(status.import?.sessions ?? 0, 'session')} and stops
          reading. The results of your skill tests go too. Sessions that your agents have deleted
          themselves are then gone. This cannot be undone.
          {!cleanUp.data
            ? ' What you switched off in Suggestions stays off, and Continua cannot bring it back after this.'
            : switchedOff.length > 0
              ? ` You switched off ${plural(switchedOff.length, 'thing')} in Suggestions. They stay off, and Continua cannot bring them back after this. Bring back first what you still want.`
              : ''}
          {written
            ? ' What Continua repaired or added in your files stays, and Continua cannot undo it after this.'
            : ''}
        </ConfirmDialog>
      ) : null}
    </Group>
  );
}
