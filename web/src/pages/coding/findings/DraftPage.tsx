import { useId, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import type { CodingDraft, CodingDraftKind, CodingFinding } from '../../../api/coding';
import { ApiError } from '../../../api/client';
import { CopyButton } from '../../../components/CopyButton';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { downloadTextFile } from '../../../utils/downloadText';
import {
  BackLink,
  Card,
  CardHead,
  DUO,
  HERO,
  InBar,
  LoadError,
  MAIN_ACTION,
  PAGE,
  QUIET_ACTION,
  SECOND_ACTION,
  TEXT_LINK,
  Waiting,
} from '../kit';
import { NotHere } from '../NotHere';
import { fullName } from '../projectLook';
import { useCodingDraft, useCodingFinding, useDraftEdit } from '../queries';
import { FILL_IN, folderScript, improvePrompt, skillFolder } from './draftText';
import { BESIDE, ROOMY } from './look';
import { AGENT_NAMES, draftPath, findingPath, findingTitle, PATHS } from '../words';

const TITLES: Record<CodingDraftKind, string> = {
  skill: 'Create a skill',
  eval: 'Create an eval',
};

/** One more thing to do, below a line. */
const PART = 'mt-4 border-t border-line pt-3.5';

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
      <NotHere title="No draft here" linkLabel="All suggestions" linkTo={PATHS.suggestions}>
        The sessions of this finding may have been deleted, or Continua no longer keeps their text.
      </NotHere>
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
  return (
    <div className={PAGE}>
      {error ? (
        <LoadError
          title={`Could not write the ${kind}.`}
          error={error}
          onRetry={() => {
            void findingQuery.refetch();
            void draftQuery.refetch();
          }}
        />
      ) : (
        <div className={DUO}>
          <Waiting className="h-[560px]" />
          <Waiting className="h-[320px]" />
        </div>
      )}
    </div>
  );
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
  const fileName = file.path.split('/').at(-1)!;
  const folder = kind === 'skill' ? skillFolder(draft.folder, file.text) : draft.folder;
  const gaps = files.filter(({ text }) => text.includes(FILL_IN)).map(({ path }) => path);
  const setText = (text: string) => {
    const next = files.map((entry, index) => (index === open ? { ...entry, text } : entry));
    setEdit(next);
    keep(next);
  };

  return (
    <div className={PAGE}>
      <InBar>
        <BackLink to={findingPath(finding.id)}>
          <span className="max-w-[min(48ch,calc(70*var(--vw)))] truncate">
            {findingTitle(finding)}
          </span>
        </BackLink>
      </InBar>
      <div className={DUO}>
        <Card className={ROOMY}>
          <h1 className={HERO}>{TITLES[kind]}</h1>
          <p className="m-0 mt-1 text-fg-2">
            A draft from your sessions, not tested. Read it and change what you like.
          </p>
          {error ? (
            <p role="alert" className="m-0 mt-3 text-err">
              {error}
            </p>
          ) : null}
          {files.length > 1 ? (
            <div role="group" aria-label="Files" className="mt-4 flex flex-wrap gap-1">
              {files.map(({ path }, index) => (
                <button
                  key={path}
                  type="button"
                  aria-pressed={index === open}
                  onClick={() => setOpen(index)}
                  className={`min-h-[28px] rounded-[6px] px-2 font-mono text-xs max-md:min-h-[40px] ${
                    index === open ? 'bg-sel text-fg' : 'text-fg-2 hover:bg-hover hover:text-fg'
                  }`}
                >
                  {path}
                </button>
              ))}
            </div>
          ) : null}
          <div className="mt-3 flex min-h-[28px] items-center justify-between gap-4 pb-1">
            <label htmlFor={id} className="min-w-0 break-all font-mono text-xs text-fg-3">
              {folder}/{file.path}
            </label>
            {file.text === first.text ? null : (
              <button
                type="button"
                className={`-mr-2 shrink-0 ${QUIET_ACTION}`}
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
            className="block w-full resize-y rounded-[8px] border border-line-strong bg-code px-3 py-2.5 font-mono text-xs leading-[1.7] text-fg outline-none focus-visible:ring-2 focus-visible:ring-accent"
          />
        </Card>
        <Card labelledBy={`${id}-use`} className={`${ROOMY} ${BESIDE}`}>
          <CardHead
            id={`${id}-use`}
            title={
              kind === 'skill' ? 'Put it in your repository' : 'Put the folder in your repository'
            }
          />
          {gaps.length > 0 ? (
            <p className="m-0 mb-2 text-warn">
              Look for “{FILL_IN}” in {gaps.join(' and ')}. Your sessions do not say what goes
              there.
            </p>
          ) : null}
          <p className="m-0 text-fg-2 [overflow-wrap:anywhere]">
            {kind === 'skill'
              ? `Save it as ${folder}/${file.path} in ${fullName(finding.repository)}.`
              : `Paste the copied text into a terminal in ${fullName(finding.repository)}. It makes the folder with its ${files.length} files.`}
          </p>
          <div className="mt-3 flex flex-wrap gap-2">
            <CopyButton
              bare
              getValue={() => (kind === 'skill' ? file.text : folderScript(folder, files))}
              idleLabel={kind === 'skill' ? 'Copy the skill' : 'Copy the folder'}
              successLabel="Copied"
              errorLabel="Could not copy"
              className={`min-w-[120px] ${MAIN_ACTION}`}
            />
            <button
              type="button"
              className={SECOND_ACTION}
              onClick={() => downloadTextFile(fileName, file.text)}
            >
              Download {fileName}
            </button>
          </div>
          <p className="m-0 mt-3 text-xs leading-[1.5] text-fg-3">
            {kind === 'skill'
              ? 'Continua does not change your files.'
              : 'Continua does not change your files and does not run evals. Harbor and the tools that read its task folders can run this one.'}{' '}
            Names, paths and your own words can be in the draft. Read it before you share it.
          </p>

          <div className={PART}>
            <p className="m-0 text-fg-2">
              This is a template with facts from your sessions. {AGENT_NAMES[finding.agent]} knows
              the repository and can make it better.
            </p>
            <CopyButton
              bare
              getValue={() => improvePrompt(kind, folder, files)}
              idleLabel="Copy a request to improve it"
              successLabel="Copied"
              errorLabel="Could not copy"
              className={`mt-3 min-w-[196px] ${SECOND_ACTION}`}
            />
          </div>
          {kind === 'skill' && finding.drafts.includes('eval') ? (
            <p className={`mb-0 text-fg-2 ${PART}`}>
              Not sure that the skill helps?{' '}
              <Link to={draftPath(finding.id, 'eval')} className={TEXT_LINK}>
                Create an eval
              </Link>{' '}
              to test the agent with and without it.
            </p>
          ) : null}
        </Card>
      </div>
    </div>
  );
}
