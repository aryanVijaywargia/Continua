import { useId, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import type { CodingDraft, CodingDraftKind, CodingFinding } from '../../../api/coding';
import { ApiError } from '../../../api/client';
import { CopyButton } from '../../../components/CopyButton';
import { PageHeader } from '../../../components/ui/PageHeader';
import { LoadErrorState, NotFoundState } from '../../../components/ui/PageState';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { downloadTextFile } from '../../../utils/downloadText';
import { MAIN_ACTION, SECOND_ACTION, SectionTitle } from '../parts';
import { useCodingDraft, useCodingFinding, useDraftEdit } from '../queries';
import { FILL_IN, folderScript, improvePrompt, skillFolder } from './draftText';
import { AGENT_NAMES, draftPath, findingPath, findingTitle } from '../words';

const TITLES: Record<CodingDraftKind, string> = {
  skill: 'Create a skill',
  eval: 'Create an eval',
};

/** A skill or an eval that Continua wrote from a finding, for the user to change and copy. */
export function DraftPage({ kind }: { kind: CodingDraftKind }) {
  const { id = '' } = useParams();
  const findingQuery = useCodingFinding(id);
  const draftQuery = useCodingDraft(id, kind);
  useDocumentTitle(TITLES[kind]);
  const [edit] = useDraftEdit(id, kind);
  const error = findingQuery.error ?? draftQuery.error;
  const gone =
    error instanceof ApiError && (error.status === 404 || error.code === 'coding_text_missing');

  // What the user wrote stays on the page, also when the finding is gone.
  if (gone && !(edit && findingQuery.data && draftQuery.data)) {
    return (
      <NotFoundState
        title="No draft here"
        description="The sessions of this finding may have been deleted, or Continua no longer keeps their text."
        linkLabel="All findings"
        linkTo="/agents/findings"
      />
    );
  }
  if (findingQuery.data && draftQuery.data) {
    return (
      <DraftContent
        key={`${id} ${kind}`}
        draft={draftQuery.data}
        error={gone ? 'The finding is gone. Copy your text before you leave this page.' : undefined}
        finding={findingQuery.data.finding}
      />
    );
  }
  return error ? (
    <LoadErrorState
      onRetry={() => {
        void findingQuery.refetch();
        void draftQuery.refetch();
      }}
    >
      Could not write the {kind}: {error.message}
    </LoadErrorState>
  ) : null;
}

function DraftContent({
  draft,
  error,
  finding,
}: {
  draft: CodingDraft;
  error?: string;
  finding: CodingFinding;
}) {
  const { kind } = draft;
  const id = useId();
  const [kept, keep] = useDraftEdit(finding.id, kind);
  // The cache tells its readers a moment later, which would move the cursor of a text field.
  const [edit, setEdit] = useState(kept);
  const files = edit ?? draft.files;
  const [open, setOpen] = useState(0);
  const file = files[open];
  const first = draft.files[open];
  const folder = kind === 'skill' ? skillFolder(draft.folder, file.text) : draft.folder;
  const gaps = files.filter(({ text }) => text.includes(FILL_IN)).map(({ path }) => path);
  const setText = (text: string) => {
    const next = files.map((entry, index) => (index === open ? { ...entry, text } : entry));
    setEdit(next);
    keep(next);
  };

  return (
    <>
      <PageHeader
        breadcrumbs={[
          { label: 'Findings', to: '/agents/findings' },
          { label: findingTitle(finding), to: findingPath(finding.id) },
        ]}
        title={TITLES[kind]}
        description="A draft from your sessions, not tested. Read it and change what you like."
      />
      <div className="grid gap-x-12 gap-y-9 px-5 pb-16 pt-5 xl:grid-cols-[minmax(0,1fr)_minmax(0,400px)]">
        <div className="min-w-0">
          {error ? (
            <p role="alert" className="m-0 mb-3 text-[13px] text-err">
              {error}
            </p>
          ) : null}
          {files.length > 1 ? (
            <div role="group" aria-label="Files" className="mb-3 flex flex-wrap gap-1.5">
              {files.map(({ path }, index) => (
                <button
                  key={path}
                  type="button"
                  aria-pressed={index === open}
                  onClick={() => setOpen(index)}
                  className={`h-7 rounded-[3px] px-2 font-mono text-xs ${
                    index === open ? 'bg-sel text-sel-fg' : 'text-fg-2 hover:bg-hover hover:text-fg'
                  }`}
                >
                  {path}
                </button>
              ))}
            </div>
          ) : null}
          <div className="flex items-baseline justify-between gap-4 pb-1.5">
            <label htmlFor={id} className="min-w-0 break-all font-mono text-xs text-fg-2">
              {folder}/{file.path}
            </label>
            {file.text === first.text ? null : (
              <button
                type="button"
                className="shrink-0 text-xs text-accent hover:underline"
                onClick={() => setText(first.text)}
              >
                Undo my changes
              </button>
            )}
          </div>
          <textarea
            id={id}
            value={file.text}
            spellCheck={false}
            rows={Math.min(30, Math.max(12, first.text.split('\n').length + 1))}
            onChange={(event) => setText(event.target.value)}
            className="block w-full resize-y rounded-[3px] border border-line-strong bg-panel px-4 py-3.5 font-mono text-[13px] leading-[21px] text-fg outline-none focus-visible:ring-2 focus-visible:ring-accent"
          />
        </div>
        <section
          aria-labelledby={`${id}-use`}
          className="self-start border-t-2 border-fg bg-panel px-4 pb-5 pt-4 xl:sticky xl:top-5"
        >
          <SectionTitle id={`${id}-use`}>
            {kind === 'skill' ? 'Put it in your repository' : 'Put the folder in your repository'}
          </SectionTitle>
          {gaps.length > 0 ? (
            <p className="m-0 mt-2 text-[13px] leading-5 text-warn">
              Look for “{FILL_IN}” in {gaps.join(' and ')}. Your sessions do not say what goes
              there.
            </p>
          ) : null}
          <p className="m-0 mt-2 text-[13px] leading-5 text-fg-2">
            {kind === 'skill'
              ? `Save it as ${folder}/${file.path} in ${finding.repository.name}.`
              : `Paste the copied text into a terminal in ${finding.repository.name}. It makes the folder with its ${files.length} files.`}
          </p>
          <CopyButton
            getValue={() => (kind === 'skill' ? file.text : folderScript(folder, files))}
            idleLabel={kind === 'skill' ? 'Copy the skill' : 'Copy the folder'}
            successLabel="Copied"
            errorLabel="Could not copy"
            className={`mt-3 min-w-[132px] ${MAIN_ACTION}`}
          />
          <button
            type="button"
            className="ml-4 text-[13px] text-accent hover:underline"
            onClick={() => downloadTextFile(file.path.split('/').at(-1)!, file.text)}
          >
            Download {file.path.split('/').at(-1)}
          </button>
          <p className="m-0 mt-2 text-xs leading-[18px] text-fg-3">
            {kind === 'skill'
              ? 'Continua does not change your files.'
              : 'Continua does not change your files and does not run evals. Harbor and the tools that read its task folders can run this one.'}
          </p>

          <div className="mt-5 border-t border-line pt-4">
            <p className="m-0 text-[13px] leading-5 text-fg-2">
              This is a template with facts from your sessions. {AGENT_NAMES[finding.agent]} knows
              the repository and can make it better.
            </p>
            <CopyButton
              getValue={() => improvePrompt(kind, folder, files)}
              idleLabel="Copy a request to improve it"
              successLabel="Copied"
              errorLabel="Could not copy"
              className={`mt-3 min-w-[214px] ${SECOND_ACTION}`}
            />
          </div>
          <p className="m-0 mt-4 text-xs leading-[18px] text-fg-3">
            Names, paths and your own words can be in the draft. Read it before you share it.
          </p>
          {kind === 'skill' && finding.drafts.includes('eval') ? (
            <p className="m-0 mt-5 border-t border-line pt-4 text-[13px] leading-5 text-fg-2">
              Not sure that the skill helps?{' '}
              <Link to={draftPath(finding.id, 'eval')} className="text-accent hover:underline">
                Create an eval
              </Link>{' '}
              to test the agent with and without it.
            </p>
          ) : null}
        </section>
      </div>
    </>
  );
}
