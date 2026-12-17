import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Trash2 } from 'lucide-react';
import { useRef, useState } from 'react';
import { flushSync } from 'react-dom';
import { deleteAIThread } from '../../api/client';
import { describeAIError } from './aiRunView';
import { Btn } from '../DebuggerKit';

/** Deletes the open chat after a confirmation. Give it the thread as its key. */
export function DeleteChat({
  confirmClassName = '',
  threadId,
  onDeleted,
}: {
  /** Places the confirmation, which takes more room than the button. */
  confirmClassName?: string;
  threadId: string;
  onDeleted: () => void;
}) {
  const queryClient = useQueryClient();
  const [asking, setAsking] = useState(false);
  const openerRef = useRef<HTMLButtonElement>(null);
  const deletion = useMutation({
    mutationFn: () => deleteAIThread(threadId),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: ['ai-threads'] }),
  });

  const cancel = () => {
    deletion.reset();
    flushSync(() => setAsking(false));
    openerRef.current?.focus();
  };

  if (!asking) {
    return (
      <button
        ref={openerRef}
        type="button"
        aria-label="Delete chat"
        title="Delete chat"
        className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg"
        onClick={() => setAsking(true)}
      >
        <Trash2 aria-hidden="true" className="h-4 w-4" />
      </button>
    );
  }
  return (
    <div
      role="group"
      aria-label="Delete chat"
      className={`flex flex-wrap items-center gap-2 text-xs text-fg-2 ${confirmClassName}`}
      onKeyDown={(event) => {
        // The panel around it closes on Escape too, and a pending delete cannot stop.
        if (event.key === 'Escape') {
          event.stopPropagation();
          if (!deletion.isPending) cancel();
        }
      }}
    >
      {deletion.error ? (
        <span role="alert" className="text-err">
          The chat is not deleted. {describeAIError(deletion.error)}
        </span>
      ) : (
        <span>Delete this chat and its answers?</span>
      )}
      <Btn
        // aria-disabled, not disabled, keeps the focus on the button while it waits.
        aria-disabled={deletion.isPending}
        className="aria-disabled:cursor-not-allowed aria-disabled:opacity-50"
        kind="secondary"
        size="sm"
        type="button"
        // The page can show another chat by the time of the answer. Then this does not run.
        onClick={() => {
          if (!deletion.isPending) deletion.mutate(undefined, { onSuccess: onDeleted });
        }}
      >
        Delete
      </Btn>
      <Btn
        autoFocus
        disabled={deletion.isPending}
        kind="ghost"
        size="sm"
        type="button"
        onClick={cancel}
      >
        Cancel
      </Btn>
    </div>
  );
}
