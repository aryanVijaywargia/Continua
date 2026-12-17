import { useQuery } from '@tanstack/react-query';
import { Plus } from 'lucide-react';
import { useCallback, useRef, useState } from 'react';
import { flushSync } from 'react-dom';
import { Navigate, useLocation, useNavigate, useParams } from 'react-router-dom';
import { fetchAISettings } from '../api/client';
import { AIChat } from '../components/ai/AIChat';
import { AI_SETTINGS_KEY, missingSetup } from '../components/ai/aiSetup';
import { AIThreadSelect } from '../components/ai/AIThreadSelect';
import { DeleteChat } from '../components/ai/DeleteChat';
import { useProjectAIChat } from '../components/ai/useAIChat';
import { SegmentedToggle } from '../components/trace/SegmentedToggle';
import { useDocumentTitle } from '../hooks/useDocumentTitle';
import { DEFAULT_PAGE_SIZE } from '../utils/pagination';
import { getProjectIdFromSearchParams } from '../utils/projectSearchParams';
import { serializeTracesParams } from '../utils/tracesSearchParams';
import { RunCanvas } from './investigate/RunCanvas';
import { ScopeChips } from './investigate/ScopeChips';
import { ThreadList } from './investigate/ThreadList';
import { useQuestionScope } from './investigate/useQuestionScope';

const STARTERS = [
  'Which traces failed, and why?',
  'Which traces took the longest, and where did the time go?',
  'Which model costs the most?',
];

const VIEW_OPTIONS = [
  ['chat', 'Chat'],
  ['work', 'Steps and evidence'],
] as const;

/** The longest search of the trace list, in characters. */
const MAX_SEARCH = 1_000;

/** What the command palette passes: a question that the user has not sent. */
export interface InvestigateState {
  question?: string;
}

/** Chats about the whole project, with the work behind each answer. */
export function InvestigatePage() {
  useDocumentTitle('Investigate');
  const location = useLocation();
  const projectId = getProjectIdFromSearchParams(new URLSearchParams(location.search));
  return <Investigation key={projectId} projectId={projectId} />;
}

function Investigation({ projectId }: { projectId?: string }) {
  const location = useLocation();
  const navigate = useNavigate();
  const { threadId = null } = useParams();
  const { search } = location;
  const go = useCallback(
    (id: string | null, options?: { replace: boolean }) =>
      navigate({ pathname: id ? `/investigate/${id}` : '/investigate', search }, options),
    [navigate, search]
  );
  const chat = useProjectAIChat(projectId, threadId, go);
  const { scope, setScope } = useQuestionScope();
  const [view, setView] = useState<'chat' | 'work'>('chat');
  const inputRef = useRef<HTMLTextAreaElement>(null);

  const question = (location.state as InvestigateState | null)?.question;
  const [draft, setDraft] = useState({ key: location.key, text: question });
  if (question && draft.key !== location.key) {
    setDraft({ key: location.key, text: question });
    setView('chat');
  }
  const settingsQuery = useQuery({
    queryKey: [...AI_SETTINGS_KEY, projectId ?? null],
    queryFn: fetchAISettings,
  });
  // No model can answer, so the words of the question become a search.
  if (
    question &&
    settingsQuery.isFetchedAfterMount &&
    settingsQuery.data &&
    missingSetup(settingsQuery.data) === 'model'
  ) {
    const filters = serializeTracesParams({
      project_id: projectId,
      q: question.slice(0, MAX_SEARCH),
      limit: DEFAULT_PAGE_SIZE,
      offset: 0,
    });
    return <Navigate replace to={`/traces?${filters}`} />;
  }

  const newChat = () => {
    chat.newChat();
    // A hidden field cannot get the focus.
    flushSync(() => setView('chat'));
    inputRef.current?.focus();
  };
  const pageChat = { ...chat, newChat };

  return (
    <div className="flex h-[calc(100dvh-44px)] min-h-0 flex-col md:h-dvh">
      <header className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-2.5 xl:px-5">
        <h1 className="m-0 font-condensed text-[22px] font-semibold leading-tight tracking-[-0.01em] text-fg">
          Investigate
        </h1>
        <div className="flex min-w-0 flex-1 items-center gap-2 xl:hidden">
          <AIThreadSelect chat={pageChat} />
          <button
            type="button"
            aria-label="New chat"
            title="New chat"
            className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg"
            onClick={newChat}
          >
            <Plus aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>
        {chat.threadId ? (
          <div className="max-md:contents xl:ml-auto">
            <DeleteChat
              key={chat.threadId}
              confirmClassName="max-md:w-full"
              threadId={chat.threadId}
              onDeleted={newChat}
            />
          </div>
        ) : null}
        <div className="max-md:w-full xl:hidden">
          <SegmentedToggle label="View" options={VIEW_OPTIONS} value={view} onChange={setView} />
        </div>
      </header>
      <div className="flex min-h-0 flex-1">
        <div className="hidden w-56 shrink-0 flex-col border-r border-line xl:flex">
          <ThreadList chat={pageChat} />
        </div>
        <section
          aria-label="Chat"
          className={`flex min-w-0 flex-1 flex-col xl:max-w-[46rem] ${view === 'chat' ? '' : 'max-xl:hidden'}`}
        >
          <AIChat
            key={draft.key}
            needsTools
            chat={pageChat}
            controls={<ScopeChips scope={scope} setScope={setScope} />}
            initialDraft={draft.text}
            inputRef={inputRef}
            onDraftChange={(text) => setDraft({ key: draft.key, text })}
            projectId={projectId}
            scope={scope}
            starters={STARTERS}
          />
        </section>
        <section
          aria-label="Steps and evidence"
          className={`flex min-w-0 flex-1 flex-col border-line xl:border-l ${view === 'work' ? '' : 'max-xl:hidden'}`}
        >
          <RunCanvas runs={chat.runs} />
        </section>
      </div>
    </div>
  );
}
