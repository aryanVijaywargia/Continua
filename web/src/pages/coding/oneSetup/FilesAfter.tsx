/** What the files become with the choices of the person, and the button that saves it. */

import { useState } from 'react';
import type { CodingSharedChoices, CodingSharedPlan, CodingSharedSetup } from '../../../api/coding';
import { Action, Card, CardHead, LoadError, QUIET_ACTION, Segmented, Waiting } from '../kit';
import { fullName } from '../projectLook';
import { useChangeSharedSetup, useSharedPlan } from '../queries';
import { LIST, plural } from '../words';
import { FileChanges } from '../work/FileChanges';
import { useNotice } from '../work/useNotice';
import { NotCompared } from './Compare';
import { hasDecided, warningsOf } from './pairs';
import { FileText, SaveDialog, Warnings } from './parts';
import { agentWords, folderOf } from './useOpenSetups';

export function FilesAfter({
  choices,
  onSaved,
  setup,
}: {
  choices: CodingSharedChoices;
  onSaved: () => void;
  setup: CodingSharedSetup;
}) {
  const { repository } = setup;
  const planQuery = useSharedPlan(repository.id, choices);
  const change = useChangeSharedSetup(repository.id);
  const notify = useNotice();
  const [isAsking, setIsAsking] = useState(false);
  const [shown, setShown] = useState('');
  const plan = planQuery.data;
  if (!plan) {
    return planQuery.isError ? (
      <LoadError
        title="Could not work out the new files."
        error={planQuery.error}
        onRetry={() => void planQuery.refetch()}
      />
    ) : (
      <Waiting className="h-[360px]" />
    );
  }
  const file = plan.files.find(({ path }) => path === shown) ?? plan.files[0];
  // The files on the page are those of the last choice, until the next answer comes.
  const isOld = planQuery.isPlaceholderData || planQuery.isError;
  const isFree = plan.open.length === 0 && plan.files.length > 0 && !isOld;
  const problem = change.error?.message ?? (change.data?.done ? undefined : change.data?.problem);
  const words = agentWords(setup);
  const save = () =>
    change.mutate(
      { action: 'save', choices, token: plan.token },
      {
        onSettled: () => setIsAsking(false),
        onSuccess: ({ change: id, done }) => {
          if (!done) return;
          onSaved();
          notify({
            text:
              plan.moved > 0
                ? `Saved in ${folderOf(setup)}. ${words.all} agents get these rules from their next session on.`
                : `Saved in ${folderOf(setup)}.`,
            ...(id ? { changes: [id] } : {}),
          });
        },
      }
    );
  const leave = () =>
    change.mutate(
      { action: 'keep' },
      {
        onSuccess: ({ change: id, done }) => {
          if (!done || !id) return;
          notify({ text: 'Saved. The files stay as they are.', changes: [id] });
        },
      }
    );
  return (
    <>
      {/* The window is beside the card, because the card is a layer below the top bar. */}
      <Card
        label="Your files after it"
        className="min-[1240px]:sticky min-[1240px]:top-[calc(var(--top)+12px)]"
      >
        <CardHead title="Your files after it">
          {plan.files.length > 1 ? (
            <Segmented
              label="File"
              value={file.path}
              onChange={setShown}
              options={plan.files.map(({ path }) => ({ value: path, label: path }))}
            />
          ) : null}
        </CardHead>
        {file ? (
          <>
            <p className="m-0 text-xs leading-[1.5] text-fg-3">
              {file.path === setup.claude_file
                ? 'Only Claude Code reads this file. The line “@AGENTS.md” loads the other one.'
                : `All your agents read this file.${file.before === undefined ? ' It is new.' : ''}`}
            </p>
            <FileText label={file.path}>{file.after.trimEnd()}</FileText>
          </>
        ) : (
          <p className="m-0 text-fg-2">
            {plan.open.length > 0
              ? 'You see the new files here when you have chosen.'
              : 'Nothing changes with what you chose.'}
          </p>
        )}
        <Before choices={choices} plan={plan} setup={setup} />
        <div className="mt-3.5 flex flex-wrap items-center gap-x-3 gap-y-2">
          <Action main disabled={!isFree} onClick={() => setIsAsking(true)}>
            {setup.state === 'drifted'
              ? plan.moved > 0
                ? `Share ${plural(plan.moved, 'rule')}`
                : 'Keep them apart'
              : 'Use one file'}
          </Action>
          {setup.kept ? null : (
            <button
              type="button"
              className={QUIET_ACTION}
              aria-disabled={change.isPending || undefined}
              onClick={change.isPending ? undefined : leave}
            >
              Leave the files as they are
            </button>
          )}
          <span className="basis-full text-xs text-fg-3">
            {openText(plan, setup) ?? 'You see the exact change before anything is saved.'}
          </span>
        </div>
        {problem && !change.isPending ? (
          <p role="alert" className="m-0 mt-2 text-xs text-err [overflow-wrap:anywhere]">
            {problem}
          </p>
        ) : null}
      </Card>
      {isAsking ? (
        <SaveDialog
          title={`Save this change in ${fullName(repository)}?`}
          folder={folderOf(setup)}
          isSaving={change.isPending || isOld}
          onClose={() => setIsAsking(false)}
          onSave={save}
        >
          <p className="m-0 max-w-[76ch]">
            You can undo it, as long as nobody changes the files after it. Sessions that are open
            now keep the old rules.
          </p>
          {hasDecided(choices, setup) ? (
            <p className="m-0 mt-2.5 max-w-[76ch]">
              Other rules may still say the opposite of what you picked, or speak of the ones that
              go. Continua can’t be sure to find them, so read the new files once.
            </p>
          ) : null}
          <NotCompared
            onStarted={() => {
              setIsAsking(false);
              window.scrollTo({ top: 0 });
            }}
            setup={setup}
          />
          <Before choices={choices} plan={plan} setup={setup} />
          {plan.files.map((one) => (
            // Each on its own, because a file that stands alone is open.
            <FileChanges
              key={one.path}
              files={[{ ...one, path: `${folderOf(setup)}/${one.path}`, skill: '', saved: false }]}
            />
          ))}
        </SaveDialog>
      ) : null}
    </>
  );
}

/** What the person has to choose first. */
function openText({ open }: CodingSharedPlan, { pairs = [] }: CodingSharedSetup) {
  const two = pairs.filter(({ id }) => open.includes(id)).length;
  const unsure = open.length - two;
  const parts = [
    ...(two > 0 ? [`pick which rules stay in ${plural(two, 'place')}`] : []),
    ...(unsure > 0 ? [`choose who follows ${plural(unsure, 'rule')}`] : []),
  ];
  return parts.length > 0 ? `First ${LIST.format(parts)}.` : undefined;
}

/** What to know before the files change. */
function Before({
  choices,
  plan,
  setup,
}: {
  choices: CodingSharedChoices;
  plan: CodingSharedPlan;
  setup: CodingSharedSetup;
}) {
  const { nearby } = setup;
  const notInGit = plan.files.filter(({ before, in_git }) => before !== undefined && !in_git);
  const warnings = warningsOf(choices, plan, setup);
  if (nearby?.only_here) {
    warnings.push(
      'Git ignores your CLAUDE.md, but not AGENTS.md. So the rules that you share can reach everybody who has this repository.'
    );
  }
  if (plan.twice > 0) {
    warnings.push(
      `Another program writes ${plan.twice === 1 ? 'nearly the same part' : `${plan.twice} parts with nearly the same text`} into both files. Claude Code will read both files, so it gets ${plan.twice === 1 ? 'that part' : 'those parts'} twice, which uses more tokens in each session. Continua can’t take one out, because the program would write it again. If the program has a setting for it, let it write only into AGENTS.md.`
    );
  }
  if (plan.too_long) {
    warnings.push(
      'AGENTS.md gets longer than what Codex reads, so Codex would miss its end. Leave some rules with Claude Code, or make them shorter first.'
    );
  }
  if (notInGit.length > 0) {
    warnings.push(
      `Git does not have the present text of ${LIST.format(notInGit.map(({ path }) => path))}. Continua keeps it for an undo.`
    );
  }
  return <Warnings of={warnings} />;
}
