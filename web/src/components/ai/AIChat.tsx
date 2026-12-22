import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from 'react';
import { Link } from 'react-router-dom';
import {
  fetchAISettings,
  type AIRunContext,
  type AIRunFilters,
  type AIRunMode,
  type AISettings,
} from '../../api/client';
import { buildProjectPath } from '../../utils/projectSearchParams';
import { Btn } from '../DebuggerKit';
import { AIComposer } from './AIComposer';
import { AIQuestion, AIRun, Working } from './AIRun';
import { AISetupCard } from './AISetupCard';
import { describeAIError, describeRun } from './aiRunView';
import { scopeFilters, splitScope, withScope, type AIQuestionScope } from './aiScope';
import { AI_SETTINGS_KEY, missingSetup } from './aiSetup';
import type { OpenRecord } from './EvidenceChip';
import { PlanUsage } from './PlanUsage';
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
  controls,
  initialDraft,
  inputRef,
  needsTools = false,
  note,
  onDraftChange,
  openRecord,
  projectId,
  scope,
  starters,
}: {
  chat: Chat;
  /** What the user looks at. It goes with each question. */
  context?: AIRunContext;
  /** What the user can set for the next question, above the question field. */
  controls?: ReactNode;
  /** The question that the user did not send before the chat closed. */
  initialDraft?: string;
  /** Gets the question field. */
  inputRef?: RefObject<HTMLTextAreaElement>;
  /** Whether a model without tool calls is of no use here. */
  needsTools?: boolean;
  /** Names the context under the question field. */
  note?: string;
  onDraftChange?: (draft: string) => void;
  /** Set on the page of a trace or a session. */
  openRecord?: OpenRecord;
  projectId?: string;
  /** The traces that the next question is about, in a chat about the project. */
  scope?: AIQuestionScope;
  /** The questions that an empty chat offers. */
  starters: string[];
}) {
  const queryClient = useQueryClient();
  const settingsKey = [...AI_SETTINGS_KEY, projectId ?? null];
  const settingsQuery = useQuery({ queryKey: settingsKey, queryFn: fetchAISettings });
  const settings = settingsQuery.data;
  const [pickedMode, setPickedMode] = useState<AIRunMode>('fast');
  const lastRun = chat.runs.at(-1);
  const lastView = useMemo(() => lastRun && describeRun(lastRun.events), [lastRun]);
  const running = lastView?.running ?? false;
  const canPlan = settings?.capabilities?.tools ?? false;
  const missing = settings && (missingSetup(settings) ?? (needsTools && !canPlan ? 'tools' : null));
  const mode = canPlan ? pickedMode : 'fast';
  const canAsk = settings !== undefined && !missing && !chat.busy;
  const { contentRef, listRef } = useFollowedList();

  const ask = (question: string, askedMode: AIRunMode, askedFilters?: AIRunFilters) => {
    const now = new Date();
    const filters = scope && (askedFilters ?? scopeFilters(scope, now));
    const message = filters ? withScope(question, filters, now) : question;
    void chat.ask({ message, mode: askedMode, context, filters });
  };
  // A button that asks goes away with the click, so the focus moves to the conversation.
  const askFromList = (question: string) => {
    ask(question, mode);
    listRef.current?.focus();
  };
  /** Asks with the scope that the question had, and with the time of now. */
  const askAgain = (message: string, askedMode: AIRunMode, filters?: AIRunFilters) => {
    ask(scope ? splitScope(message).question : message, askedMode, filters);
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
        className="min-h-0 flex-1 overflow-y-auto px-4 py-4"
      >
        <div ref={contentRef} className="flex flex-col gap-5">
          {chat.runs.map(({ id, events }) => (
            <AIRun
              key={id}
              events={events}
              openRecord={openRecord}
              onAskAgain={
                id === lastRun?.id && lastView && canAsk && !pending
                  ? () => askAgain(lastView.question, lastView.mode, lastView.filters)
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
              action={
                !chat.deleted ? 'Try again' : pending ? 'Ask in a new chat' : 'Start a new chat'
              }
              message={chat.error}
              onAction={
                chat.busy
                  ? undefined
                  : () => {
                      if (pending) {
                        askAgain(pending.message, pending.mode, pending.filters);
                      } else if (chat.deleted) {
                        chat.newChat();
                      } else {
                        void chat.reload();
                      }
                    }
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
              action="Try again"
              message={`The AI settings did not load. ${describeAIError(settingsQuery.error)}`}
              onAction={() => void settingsQuery.refetch()}
            />
          ) : null}
          {canAsk && !lastRun && !pending && !chat.error ? (
            <div className="flex flex-col items-start gap-2">
              <p className="m-0 text-xs text-fg-2">
                Ask about this data. Each answer links to its evidence. A question that you select
                here is sent at once.
              </p>
              {starters.map((starter) => (
                <button
                  key={starter}
                  type="button"
                  className="rounded-[3px] border border-line-strong bg-panel px-3 py-1.5 text-left text-[13px] text-fg hover:bg-hover"
                  onClick={(event) => {
                    // The second click of a double click in the command palette lands here.
                    if (event.detail < 2) {
                      askFromList(starter);
                    }
                  }}
                >
                  {starter}
                </button>
              ))}
            </div>
          ) : null}
        </div>
      </div>
      <Announcer
        // The box of chat.error is an alert, which the screen reader reads by itself.
        outcome={chat.error || !lastView ? '' : (lastView.end?.text ?? 'The answer is ready.')}
        reconnecting={chat.reconnecting}
        working={running || (pending !== null && chat.busy)}
      />
      {settings && !missing ? (
        <div className="flex flex-col gap-2 border-t border-line px-4 py-3">
          {canPlan ? null : <DigestOnlyNote projectId={projectId} settings={settings} />}
          {controls}
          <AIComposer
            canPlan={canPlan}
            disabled={!canAsk}
            initialDraft={initialDraft}
            inputRef={inputRef}
            mode={mode}
            note={note ?? (settings.remote_host ? `Send goes to ${settings.remote_host}` : undefined)}
            onDraftChange={onDraftChange}
            onModeChange={setPickedMode}
            onSend={(question) => ask(question, mode)}
            onStop={running && lastRun ? () => void chat.stop(lastRun.id) : undefined}
          />
          {settings.provider === 'chatgpt' ? <PlanUsage /> : null}
        </div>
      ) : null}
    </>
  );
}

/** Keeps the end of the list in view while it grows, unless the user scrolled up. */
function useFollowedList(): Record<'contentRef' | 'listRef', RefObject<HTMLDivElement>> {
  const listRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const list = listRef.current!;
    let follows = true;
    const onScroll = () => {
      follows = list.scrollHeight - list.scrollTop - list.clientHeight < FOLLOW_DISTANCE;
    };
    const observer = new ResizeObserver(() => {
      if (follows) {
        list.scrollTop = list.scrollHeight;
      }
    });
    list.addEventListener('scroll', onScroll, { passive: true });
    observer.observe(list);
    observer.observe(contentRef.current!);
    return () => {
      list.removeEventListener('scroll', onScroll);
      observer.disconnect();
    };
  }, []);

  return { contentRef, listRef };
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

function ErrorBox({
  action,
  message,
  onAction,
}: {
  action: string;
  message: string;
  onAction?: () => void;
}) {
  return (
    <div
      role="alert"
      className="flex flex-wrap items-center gap-2 rounded-[3px] border border-err-line bg-err-bg px-3 py-2 text-xs text-err"
    >
      <span className="min-w-0 flex-1 basis-40 [overflow-wrap:anywhere]">{message}</span>
      {onAction ? (
        <Btn kind="secondary" size="sm" type="button" onClick={onAction}>
          {action}
        </Btn>
      ) : null}
    </div>
  );
}
