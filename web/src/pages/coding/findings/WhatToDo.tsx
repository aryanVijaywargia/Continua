import { useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import type { CodingDecisionRequest, CodingFinding, CodingFindingKind } from '../../../api/coding';
import { CopyButton } from '../../../components/CopyButton';
import { DateTime } from '../../../components/ui/DateTime';
import { Action, MAIN_ACTION, QUIET_ACTION, SECOND_ACTION, SectionTitle } from '../kit';
import { TrialMark, WithCode } from '../parts';
import { useDecideCoding } from '../queries';
import { draftPath } from '../words';
import { ReasonForm } from './ReasonForm';
import { SkillNameForm } from './SkillNameForm';

const TITLES: Record<CodingFindingKind, string> = {
  unmarked_failures: 'What to change',
  worked_instead: 'What to change',
  repeated: 'What to make',
  not_seen_again: 'Nothing to change',
};

/** What a skill or an eval is good for, by the kind of the finding. */
const DRAFT_REASONS: Record<CodingFindingKind, string> = {
  unmarked_failures:
    'Or make a skill with this advice, or an eval that repeats one of these tasks. The one line above is the safer start, because an agent does not always load a skill.',
  worked_instead:
    'Or make a skill with the command that worked, or an eval that repeats one of these tasks.',
  repeated:
    'A skill gives an agent these steps when a task needs them, so you do not ask for them each time. An eval repeats one of these tasks, so you can see if the skill helps.',
  not_seen_again: 'You can make an eval that repeats one of these tasks.',
};

const DRAFTS_OFF: Record<NonNullable<CodingFinding['drafts_off']>, string> = {
  text_hidden: 'Continua keeps no text of your sessions, so it cannot write a skill or an eval.',
  text_deleted:
    'The text of these sessions is deleted, so Continua cannot write a skill or an eval.',
};

/** A finding that asks for nothing has no decision either. */
const DECISIONS: Partial<Record<CodingFindingKind, { ask: string; done: string; label: string }>> =
  {
    unmarked_failures: {
      ask: 'Say when you have made the change. Continua then compares the checks before and after.',
      label: 'I applied this',
      done: 'You applied this',
    },
    worked_instead: {
      ask: 'Say when you have made the change. Continua then counts the runs that come after it.',
      label: 'I applied this',
      done: 'You applied this',
    },
    repeated: {
      ask: 'Say when the skill is in your repository. Continua then counts the sessions that use it.',
      label: 'I made the skill',
      done: 'You made the skill',
    },
  };

export function WhatToDo({ finding }: { finding: CodingFinding }) {
  const { change, kind } = finding;
  const words = DECISIONS[kind];
  return (
    <section
      aria-labelledby="the-change"
      className="self-start rounded-[10px] border border-line-strong px-5 pb-5 pt-4 lg:sticky lg:top-[calc(var(--top)+20px)]"
    >
      <div className="flex items-baseline justify-between gap-3">
        <SectionTitle id="the-change">{TITLES[kind]}</SectionTitle>
        <TrialMark finding={finding} />
      </div>
      {change ? (
        <>
          <p className="m-0 mt-2 text-[13px] text-fg-2">
            Put this into <span className="font-mono text-xs text-fg">{change.put_in}</span> of{' '}
            {finding.repository.name}:
          </p>
          <p className="m-0 mt-2.5 border-l-[3px] border-accent py-0.5 pl-3 text-[15px] leading-6 text-fg">
            <WithCode text={change.text} />
          </p>
          <CopyButton
            bare
            value={change.text}
            idleLabel="Copy the change"
            successLabel="Copied"
            errorLabel="Could not copy"
            className={`mt-3.5 min-w-[150px] ${MAIN_ACTION}`}
          />
          <p className="m-0 mt-2 text-xs text-fg-3">Continua does not change your files.</p>
        </>
      ) : null}
      <Drafts finding={finding} />
      {words ? <Decision finding={finding} words={words} /> : null}
    </section>
  );
}

function Drafts({ finding }: { finding: CodingFinding }) {
  const { change, drafts, drafts_off, id, kind } = finding;
  return (
    <div className={change ? 'mt-5 border-t border-line pt-4' : 'mt-2'}>
      <p className="m-0 text-[13px] leading-5 text-fg-2">
        {drafts_off ? DRAFTS_OFF[drafts_off] : DRAFT_REASONS[kind]}
      </p>
      {drafts_off ? null : (
        <div className="mt-3 flex flex-wrap gap-2">
          {drafts.map((draft, index) => (
            <Link
              key={draft}
              to={draftPath(id, draft)}
              className={!change && index === 0 ? MAIN_ACTION : SECOND_ACTION}
            >
              {draft === 'skill' ? 'Create a skill' : 'Create an eval'}
            </Link>
          ))}
        </div>
      )}
    </div>
  );
}

type DecisionWords = NonNullable<(typeof DECISIONS)[CodingFindingKind]>;

function Decision({ finding, words }: { finding: CodingFinding; words: DecisionWords }) {
  const { decision } = finding;
  const asksForSkill = finding.kind === 'repeated' && !finding.drafts_off;
  const decide = useDecideCoding();
  const [form, setForm] = useState<'none' | 'reason' | 'skill'>('none');
  const decisionRef = useRef<HTMLDivElement>(null);
  const close = () => {
    setForm('none');
    // The button that had the focus is gone.
    decisionRef.current?.focus();
  };
  const save = (body: Omit<CodingDecisionRequest, 'ids'>) =>
    decide.mutate(
      { ...body, ids: [finding.id] },
      {
        onSuccess: () => {
          close();
        },
      }
    );

  return (
    <div
      ref={decisionRef}
      tabIndex={-1}
      className="mt-5 border-t border-line pt-4 focus-visible:!outline-none"
    >
      {decision.state === 'open' ? (
        form === 'reason' ? (
          <ReasonForm
            busy={decide.isPending}
            label="Why is this not useful?"
            onCancel={close}
            onSave={(reason) => save({ state: 'rejected', reason })}
          />
        ) : form === 'skill' ? (
          <SkillNameForm
            busy={decide.isPending}
            finding={finding}
            onCancel={close}
            onSave={(skill) => save({ state: 'applied', skill })}
          />
        ) : (
          <>
            <p className="m-0 text-[13px] leading-5 text-fg-2">{words.ask}</p>
            <div className="mt-3 flex flex-wrap gap-2">
              <Action
                busy={decide.isPending}
                onClick={() => (asksForSkill ? setForm('skill') : save({ state: 'applied' }))}
              >
                {words.label}
              </Action>
              <button type="button" className={QUIET_ACTION} onClick={() => setForm('reason')}>
                Not useful
              </button>
            </div>
          </>
        )
      ) : (
        <div role="status" className="text-[13px] text-fg">
          {decision.state === 'applied' ? (
            <>
              {words.done}
              {decision.skill ? ` ${decision.skill}` : ''}: <DateTime value={decision.decided_at} />
              .
            </>
          ) : (
            <>Not useful for you: {decision.reason}</>
          )}{' '}
          <button
            type="button"
            className="text-accent hover:underline"
            onClick={() => save({ state: 'open' })}
          >
            Take this back
          </button>
        </div>
      )}
      {decide.isError ? (
        <p role="alert" className="m-0 mt-2 text-[13px] text-err">
          {decide.error.message}
        </p>
      ) : null}
    </div>
  );
}
