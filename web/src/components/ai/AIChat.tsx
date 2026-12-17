import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type RefObject } from 'react';
import { Link } from 'react-router-dom';
import {
  fetchAISettings,
  type AIRunContext,
  type AIRunMode,
  type AISettings,
} from '../../api/client';
import { buildProjectPath } from '../../utils/projectSearchParams';
import { Btn } from '../DebuggerKit';
import { AIComposer } from './AIComposer';
import { AIQuestion, AIRun, Working } from './AIRun';
import { AISetupCard } from './AISetupCard';
import { describeAIError, describeRun } from './aiRunView';
import { AI_SETTINGS_KEY, missingSetup } from './aiSetup';
import type { OpenTrace } from './EvidenceChip';
import type { AIChat as Chat } from './useAIChat';

/** How near to its end, in pixels, the list has to be to follow new text. */
const FOLLOW_DISTANCE = 48;

/**
 * A chat with its questions, answers and composer. Without a usable model it
 * shows what to set up in place of the composer.
 */
export function AIChat({
  chat,
  context,
  note,
  openTrace,
  projectId,
  starters,
}: {
  chat: Chat;
  /** What the user looks at. It goes with each question. */
  context?: AIRunContext;
  /** Names the context under the question field. */
  note?: string;
  openTrace: OpenTrace;
  projectId?: string;
  /** The questions that an empty chat offers. */
  starters: string[];
}) {
  const queryClient = useQueryClient();
  const settingsKey = [...AI_SETTINGS_KEY, projectId ?? null];
  const settingsQuery = useQuery({ queryKey: settingsKey, queryFn: fetchAISettings });
  const settings = settingsQuery.data;
  const [pickedMode, setPickedMode] = useState<AIRunMode>('fast');
  const runs = useMemo(
    () => chat.runs.map(({ id, events }) => ({ id, view: describeRun(events) })),
    [chat.runs]
  );
  const lastRun = runs.at(-1);
  const running = lastRun?.view.running ?? false;
  const missing = settings && missingSetup(settings);
  const canPlan = settings?.capabilities?.tools ?? false;
  const mode = canPlan ? pickedMode : 'fast';
  const canAsk = settings !== undefined && !missing && !chat.busy;
  const listRef = useFollowedList([chat.runs, chat.pending, chat.error, missing]);

  const ask = (message: string, askedMode: AIRunMode) =>
    void chat.ask({ message, mode: askedMode, context });
  // A button that asks goes away with the click, so the focus moves to the conversation.
  const askFromList = (message: string, askedMode: AIRunMode) => {
    ask(message, askedMode);
    listRef.current?.focus();
  };

  const { pending } = chat;
  return (
    <>
      <div
        ref={listRef}
        role="region"
        aria-label="Conversation"
        // A keyboard user scrolls it with the arrow keys.
        tabIndex={0}
        className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-4 py-4"
      >
        {runs.map(({ id, view }) => (
          <AIRun
            key={id}
            openTrace={openTrace}
            view={view}
            onAskAgain={
              id === lastRun?.id && canAsk && !pending
                ? () => askFromList(view.question, view.mode)
                : undefined
            }
          />
        ))}
        {pending ? <AIQuestion text={pending.message} /> : null}
        {chat.busy && !running ? <Working /> : null}
        {chat.reconnecting ? (
          <p className="m-0 text-xs text-warn">The connection is lost. Connecting again…</p>
        ) : null}
        {chat.error && !missing ? (
          <ErrorBox
            message={chat.error}
            onRetry={
              chat.busy
                ? undefined
                : () => (pending ? askFromList(pending.message, pending.mode) : void chat.reload())
            }
          />
        ) : null}
        {settings && missing ? (
          <AISetupCard
            missing={missing}
            projectId={projectId}
            settings={settings}
            onChange={(next) => queryClient.setQueryData<AISettings>(settingsKey, next)}
          />
        ) : null}
        {settingsQuery.error && !settings ? (
          <ErrorBox
            message={`The AI settings did not load. ${describeAIError(settingsQuery.error)}`}
            onRetry={() => void settingsQuery.refetch()}
          />
        ) : null}
        {canAsk && !lastRun && !pending && !chat.error ? (
          <div className="flex flex-col items-start gap-2">
            <p className="m-0 text-xs text-fg-2">
              Ask about this data. Each answer links to its evidence.
            </p>
            {starters.map((starter) => (
              <button
                key={starter}
                type="button"
                className="rounded-[3px] border border-line-strong bg-panel px-3 py-1.5 text-left text-[13px] text-fg hover:bg-hover"
                onClick={() => askFromList(starter, mode)}
              >
                {starter}
              </button>
            ))}
          </div>
        ) : null}
      </div>
      <Announcer
        // The box of chat.error is an alert, which the screen reader reads by itself.
        outcome={chat.error ? '' : (lastRun?.view.end?.text ?? 'The answer is ready.')}
        reconnecting={chat.reconnecting}
        working={running || (pending !== null && chat.busy)}
      />
      {settings && !missing ? (
        <div className="flex flex-col gap-2 border-t border-line px-4 py-3">
          {canPlan ? null : <DigestOnlyNote projectId={projectId} settings={settings} />}
          <AIComposer
            canPlan={canPlan}
            disabled={!canAsk}
            mode={mode}
            note={note}
            onModeChange={setPickedMode}
            onSend={(message) => ask(message, mode)}
            onStop={running && lastRun ? () => void chat.stop(lastRun.id) : undefined}
          />
        </div>
      ) : null}
    </>
  );
}

/** Keeps the end of the list in view while it grows, unless the user scrolled up. */
function useFollowedList(contents: unknown[]): RefObject<HTMLDivElement> {
  const ref = useRef<HTMLDivElement>(null);
  const follows = useRef(true);

  useEffect(() => {
    const list = ref.current!;
    const onScroll = () => {
      follows.current =
        list.scrollHeight - list.scrollTop - list.clientHeight < FOLLOW_DISTANCE;
    };
    list.addEventListener('scroll', onScroll, { passive: true });
    return () => list.removeEventListener('scroll', onScroll);
  }, []);

  useLayoutEffect(() => {
    if (follows.current) {
      ref.current!.scrollTop = ref.current!.scrollHeight;
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, contents);

  return ref;
}

/**
 * Tells a screen reader when the work starts and how it ends. The answer itself
 * is not in a live region, which would read each piece of it.
 */
function Announcer({
  outcome,
  reconnecting,
  working,
}: {
  outcome: string;
  reconnecting: boolean;
  working: boolean;
}) {
  const [worked, setWorked] = useState(false);
  useEffect(() => {
    if (working) {
      setWorked(true);
    }
  }, [working]);

  let message = '';
  if (reconnecting) {
    message = 'The connection is lost. Connecting again.';
  } else if (working) {
    message = 'Working on the answer.';
  } else if (worked) {
    message = outcome;
  }
  return (
    <p role="status" className="sr-only">
      {message}
    </p>
  );
}

function DigestOnlyNote({ projectId, settings }: { projectId?: string; settings: AISettings }) {
  return (
    <p className="m-0 text-xs text-warn">
      {settings.capabilities?.tested_at ? (
        'This model does not call tools, so it answers only from a summary of what is open here.'
      ) : (
        <>
          Continua does not know yet if this model calls tools, so it answers only from a summary
          of what is open here.{' '}
          <Link className="font-medium underline" to={buildProjectPath('/settings', projectId)}>
            Test the connection
          </Link>
        </>
      )}
    </p>
  );
}

function ErrorBox({ message, onRetry }: { message: string; onRetry?: () => void }) {
  return (
    <div
      role="alert"
      className="flex flex-wrap items-center gap-2 rounded-[3px] border border-err-line bg-err-bg px-3 py-2 text-xs text-err"
    >
      <span className="min-w-0 flex-1 basis-40 [overflow-wrap:anywhere]">{message}</span>
      {onRetry ? (
        <Btn kind="secondary" size="sm" type="button" onClick={onRetry}>
          Try again
        </Btn>
      ) : null}
    </div>
  );
}
