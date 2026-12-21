import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowUpRight, Database } from 'lucide-react';
import { ApiError, fetchPolicy, putPolicy, type ActivePolicy } from '../api/client';
import { Btn } from '../components/DebuggerKit';
import { DateTime } from '../components/ui/DateTime';
import { PageHeader } from '../components/ui/PageHeader';
import { LoadErrorState } from '../components/ui/PageState';
import { useDocumentTitle } from '../hooks/useDocumentTitle';
import { followText } from '../utils/followText';
import { JsonSyntaxError, lineCounter, readRawJson } from '../utils/rawJson';
import { plural } from './engineRuns/engineRunsView';
import examplePolicy from './policy/examplePolicy.json?raw';
import { FindingList } from './policy/FindingList';
import {
  problemFindings,
  targetOfRule,
  warningFindings,
  type Finding,
  type Target,
} from './policy/findings';
import { CompareDialog, DiscardDialog } from './policy/PolicyDialogs';
import { PolicyEditor } from './policy/PolicyEditor';
import { showLine } from './policy/showLine';
import { TestCallPanel } from './policy/TestCallPanel';
import { usePolicyDraft } from './policy/usePolicyDraft';
import { VerdictsNotEnforcedNotice } from './policy/VerdictsNotEnforcedNotice';
import { queryErrorMessage } from './traceDetail/queryError';

const POLICY_GUIDE_URL = 'https://www.continua.in/docs/guides/agents/policy';
const POLICY_QUERY_KEY = ['policy'];

/** The policy of engine v2: its text, the problems and warnings about it, and a test of a call. */
export function PolicyPage() {
  useDocumentTitle('Policy');
  const policyQuery = useQuery({ queryKey: POLICY_QUERY_KEY, queryFn: fetchPolicy });
  const { data, error } = policyQuery;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader
        description="What may happen with each tool call of an agent. One policy for all projects of this server."
        title="Policy"
      />
      {data ? (
        <PolicyWorkspace active={data} />
      ) : error instanceof ApiError && error.status === 501 ? (
        <section className="flex flex-col items-center gap-2.5 px-6 py-14 text-center">
          <span className="inline-flex h-[38px] w-[38px] items-center justify-center rounded-full bg-code text-fg-2">
            <Database aria-hidden="true" className="h-[19px] w-[19px]" strokeWidth={1.5} />
          </span>
          <h2 className="font-condensed text-base font-semibold text-fg">
            This server has no policy
          </h2>
          <p className="max-w-[430px] text-[13px] leading-[1.6] text-fg-2">
            The policy needs a server that stores its data in SQLite. This one stores it in
            Postgres. To use a policy, start the server without{' '}
            <code className="font-mono text-xs">DATABASE_URL</code>.
          </p>
        </section>
      ) : error ? (
        <LoadErrorState
          className="px-5 py-3"
          retrying={policyQuery.isFetching}
          onRetry={() => void policyQuery.refetch()}
        >
          Could not load the policy: {queryErrorMessage(error)}
        </LoadErrorState>
      ) : (
        <p className="px-5 py-10 text-center text-[13px] text-fg-3">Loading the policy...</p>
      )}
    </div>
  );
}

/** The text in the format in which the page shows a stored one, or as it is when it is not JSON. */
function formatted(text: string): string {
  try {
    return readRawJson(text).formatted;
  } catch {
    return text;
  }
}

/** Whether the server refused the request. After another error, it can have done it. */
function isRefusal(error: unknown): boolean {
  return error instanceof JsonSyntaxError || (error instanceof ApiError && error.status < 500);
}

function PolicyWorkspace({ active }: { active: ActivePolicy }) {
  const queryClient = useQueryClient();
  const editorRef = useRef<HTMLTextAreaElement>(null);
  const id = useId();
  const { draft, dropDraft, isKept, setDraft } = usePolicyDraft();
  const isSending = useRef(false);
  const [dialog, setDialog] = useState<'compare' | 'discard' | null>(null);

  const text = draft?.text ?? active.text;
  const formattedText = useMemo(() => formatted(text), [text]);
  // A draft that says the same as the active version has nothing to save or to lose.
  const unsaved = draft !== null && formattedText !== active.text;
  const baseVersion = unsaved ? draft.baseVersion : active.version;
  const conflict = baseVersion !== active.version;

  const save = useMutation({
    networkMode: 'always',
    mutationFn: async (sent: { baseVersion: number; text: string }) => {
      readRawJson(sent.text);
      return putPolicy(sent);
    },
    onSuccess: async (stored, sent) => {
      await queryClient.cancelQueries({ queryKey: POLICY_QUERY_KEY });
      queryClient.setQueryData(POLICY_QUERY_KEY, stored);
      dropDraft(sent.text);
    },
    onError: (error, sent) => {
      const [first] = problemFindings(sent.text, error);
      if (first && editorRef.current) {
        showLine(editorRef.current, lineCounter(sent.text)(first.target.offset));
      }
      if (!isRefusal(error) || (error instanceof ApiError && error.code === 'policy_changed')) {
        void queryClient.invalidateQueries({ queryKey: POLICY_QUERY_KEY });
      }
    },
    onSettled: () => {
      isSending.current = false;
    },
  });
  const sendText = () => {
    // Before the next render, a second click finds the button as it was.
    if (!isSending.current) {
      isSending.current = true;
      save.mutate({ baseVersion, text });
    }
  };

  const checkedText = save.variables?.text ?? '';
  const saveError = unsaved ? save.error : null;
  const problems = useMemo(() => problemFindings(checkedText, saveError), [checkedText, saveError]);
  const warnings = useMemo(() => warningFindings(active.text, active.warnings), [active]);
  const lineOfProblem = useLineInEditor(problems.length > 0 ? checkedText : text, text);
  const lineInEditor = useLineInEditor(active.text, text);
  const shownProblems = useMemo(() => withLines(problems, lineOfProblem), [problems, lineOfProblem]);
  const shownWarnings = useMemo(() => withLines(warnings, lineInEditor), [warnings, lineInEditor]);
  const marks = useMemo(() => [...shownProblems, ...shownWarnings], [shownProblems, shownWarnings]);

  // The active version caught up with the draft: the answer of its save was lost, or another
  // tab stored the same.
  const isStale = draft !== null && !unsaved && draft.baseVersion !== active.version;
  useEffect(() => {
    if (isStale) {
      dropDraft(text);
    }
  }, [dropDraft, isStale, text]);

  useEffect(() => {
    if (!unsaved) {
      return;
    }
    const askBeforeUnload = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener('beforeunload', askBeforeUnload);
    return () => window.removeEventListener('beforeunload', askBeforeUnload);
  }, [unsaved]);

  const showEditorLine = (line: number) => showLine(editorRef.current!, line);
  const edit = (next: string) => {
    setDraft({ baseVersion, text: next });
    // The problems stay while the user corrects them.
    if (save.isSuccess || !unsaved) {
      save.reset();
    }
  };
  const discard = () => {
    dropDraft(text);
    save.reset();
    setDialog(null);
  };

  // The text whose answer was lost is the active version after all.
  const wasStored = useMemo(
    () => !unsaved && save.error !== null && formatted(checkedText) === active.text,
    [active.text, checkedText, save.error, unsaved]
  );
  const status = save.isPending
    ? 'Saving…'
    : unsaved
      ? isKept
        ? 'Unsaved text. This browser tab keeps it until you save or discard it.'
        : 'Unsaved text. This browser tab has no room for a copy of it: save it before you leave the page.'
      : save.data?.version === active.version
        ? save.data.version === save.variables?.baseVersion
          ? `Version ${save.data.version} has this text already. Nothing new was stored.`
          : `Saved as version ${save.data.version}. It applies to new runs.`
        : wasStored
          ? `Your text is stored: it is version ${active.version}. It applies to new runs.`
          : '';

  return (
    <div className="flex flex-col gap-4 px-5 pb-10 pt-4">
      <VerdictsNotEnforcedNotice />
      <div className="grid items-start gap-5 xl:grid-cols-[minmax(0,1fr)_360px]">
        <div className="grid min-w-0 gap-3">
          <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <h2 className="m-0 text-[13px] font-semibold text-fg">
              <label htmlFor={`${id}-editor`}>Policy document (JSON)</label>
            </h2>
            <p className="m-0 text-xs text-fg-2">
              {active.version === 0 ? (
                'No policy is stored: each call is allowed and recorded.'
              ) : (
                <>
                  Active: version {active.version}, stored <DateTime value={active.createdAt} />
                </>
              )}
            </p>
          </div>

          {active.version === 0 && !unsaved ? (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-[3px] border border-line-strong bg-panel px-3.5 py-3 text-xs leading-5 text-fg-2">
              <p className="m-0 min-w-0 flex-[1_1_320px]">
                Start with an example for a GitHub server: its reads are allowed, a merge into main
                needs an approval, and a delete is denied. Then change the name of the server and
                of the tools to yours. The first rule that names the tool wins.
              </p>
              <Btn
                kind="secondary"
                size="sm"
                type="button"
                onClick={() => {
                  edit(examplePolicy.trimEnd());
                  editorRef.current?.focus();
                }}
              >
                Insert the example
              </Btn>
            </div>
          ) : null}

          {conflict ? (
            <section
              role="alert"
              className="grid gap-2 rounded-[3px] border border-warn-line bg-warn-bg px-3.5 py-3 text-xs leading-5 text-fg"
            >
              <h3 className="m-0 text-[13px] font-semibold">
                Version {active.version} is active now
              </h3>
              <p className="m-0">
                Your text comes from{' '}
                {baseVersion === 0 ? 'the built-in default' : `version ${baseVersion}`}, and another
                change was stored since then. Your text is still in the editor.
              </p>
              <div className="flex flex-wrap gap-2">
                <Btn kind="secondary" size="sm" type="button" onClick={() => setDialog('compare')}>
                  Compare
                </Btn>
                <Btn
                  kind="secondary"
                  size="sm"
                  type="button"
                  onClick={() => {
                    setDraft({ baseVersion: active.version, text });
                    save.reset();
                    editorRef.current?.focus();
                  }}
                >
                  Keep my text, to replace version {active.version}
                </Btn>
                <Btn kind="secondary" size="sm" type="button" onClick={() => setDialog('discard')}>
                  Load version {active.version}
                </Btn>
              </div>
            </section>
          ) : null}

          <PolicyEditor
            ref={editorRef}
            describedBy={problems.length > 0 ? `${id}-problem ${id}-help` : `${id}-help`}
            findings={marks}
            id={`${id}-editor`}
            invalid={problems.length > 0}
            // The text that is sent is the one that a new version or a problem is about.
            readOnly={save.isPending}
            text={text}
            onChange={edit}
          />

          <div className="flex flex-wrap items-center gap-2">
            <Btn
              busy={!unsaved || conflict || save.isPending}
              kind="primary"
              type="button"
              onClick={sendText}
            >
              Save
            </Btn>
            {unsaved && !conflict ? (
              <Btn
                disabled={save.isPending}
                kind="ghost"
                type="button"
                onClick={() => setDialog('discard')}
              >
                Discard
              </Btn>
            ) : null}
            <p role="status" className="m-0 min-w-0 text-xs text-fg-2">
              {status}
            </p>
          </div>
          {saveError && problems.length === 0 && !conflict ? (
            <p role="alert" className="app-alert-error m-0">
              {isRefusal(saveError)
                ? 'Your text is not saved, and it is still in the editor: '
                : 'No good answer came, so this page does not know if your text was stored. It is still in the editor, and you can save it again: '}
              {queryErrorMessage(saveError)}
            </p>
          ) : null}
          <p id={`${id}-help`} className="m-0 text-xs leading-5 text-fg-2">
            A change applies to new runs. A run keeps the version that was active when it started.
            For a YAML file, use{' '}
            <code className="font-mono">continua engine policy apply -f continua.policy.yaml</code>.{' '}
            <a
              className="inline-flex items-center gap-0.5 text-accent hover:underline"
              href={POLICY_GUIDE_URL}
              rel="noreferrer"
              target="_blank"
            >
              All fields and conditions
              <ArrowUpRight aria-hidden="true" className="h-3 w-3" />
            </a>
          </p>
        </div>

        <div className="grid min-w-0 gap-4">
          {problems.length > 0 ? (
            <section
              aria-label="Problems"
              className="rounded-[3px] border border-err-line bg-panel p-3.5"
            >
              <h2 role="alert" className="m-0 text-[13px] font-semibold text-err">
                Not saved: {plural(problems.length, 'problem', 'problems')}
              </h2>
              <p className="m-0 mb-2.5 mt-0.5 text-xs text-fg-2">
                Correct {problems.length === 1 ? 'it' : 'them'} and save again.
              </p>
              <FindingList
                findings={shownProblems}
                firstMessageId={`${id}-problem`}
                onShowLine={showEditorLine}
              />
            </section>
          ) : null}
          {warnings.length > 0 ? (
            <section
              aria-label="Warnings"
              className="rounded-[3px] border border-warn-line bg-panel p-3.5"
            >
              <h2 className="m-0 text-[13px] font-semibold text-fg">
                {plural(warnings.length, 'warning', 'warnings')} about version {active.version}
              </h2>
              <p className="m-0 mb-2.5 mt-0.5 text-xs text-fg-2">
                Warnings do not stop a save.
                {unsaved ? ' Save to check your new text.' : null}
              </p>
              <FindingList findings={shownWarnings} onShowLine={showEditorLine} />
            </section>
          ) : null}
          <TestCallPanel
            hasUnsavedText={unsaved}
            lineOfRule={(place) => {
              const target = targetOfRule(active.text, place);
              return target && lineInEditor(target);
            }}
            version={active.version}
            onShowLine={showEditorLine}
          />
        </div>
      </div>

      {dialog === 'discard' ? (
        <DiscardDialog
          editorRef={editorRef}
          version={active.version}
          onClose={() => setDialog(null)}
          onDiscard={discard}
        />
      ) : null}
      {dialog === 'compare' ? (
        <CompareDialog
          activeText={active.text}
          editorRef={editorRef}
          text={formattedText}
          version={active.version}
          onClose={() => setDialog(null)}
        />
      ) : null}
    </div>
  );
}

type LineInEditor = (target: Target) => number | undefined;

/** Finds the line in the editor of something in the checked text, which the user can change. */
function useLineInEditor(checkedText: string, text: string): LineInEditor {
  return useMemo(() => {
    const follow = followText(checkedText, text);
    const lineOf = lineCounter(text);
    return ({ isRule, offset, part }) => {
      const found = follow(offset, part, isRule);
      return found === undefined ? undefined : lineOf(found);
    };
  }, [checkedText, text]);
}

function withLines(findings: Finding[], lineInEditor: LineInEditor) {
  return findings.map((finding) => ({ ...finding, line: lineInEditor(finding.target) }));
}
