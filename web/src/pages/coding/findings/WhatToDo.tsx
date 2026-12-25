import { useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import type { CodingDecisionRequest, CodingFinding, CodingFindingKind } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import {
  Action,
  Card,
  CardHead,
  MAIN_ACTION,
  QUIET_ACTION,
  SECOND_ACTION,
  TEXT_LINK,
} from '../kit';
import { TrialMark } from '../parts';
import { fullName } from '../projectLook';
import { useDecideCoding } from '../queries';
import { CopyChange } from '../suggestions/CopyChange';
import { Change } from '../suggestions/parts';
import { draftPath } from '../words';
import { SetupButton } from '../work/SetupButton';
import { BESIDE, ROOMY } from './look';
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
  const canAdd = finding.decision.state === 'open' && change?.can_add === true;
  return (
    <Card labelledBy="the-change" className={`min-[1417px]:row-span-2 ${ROOMY} ${BESIDE}`}>
      <CardHead id="the-change" title={TITLES[kind]}>
        <TrialMark finding={finding} />
      </CardHead>
      {change ? (
        <>
          {canAdd ? null : (
            <p className="m-0 text-fg-2">Put this line into {fullName(finding.repository)}:</p>
          )}
          <Change file={change.put_in} path={canAdd ? change.file : undefined} text={change.text} />
          <div className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1">
            {canAdd ? (
              <SetupButton
                main
                action="add_advice"
                done={`Added to ${change.file ?? change.put_in}.`}
                ids={[finding.id]}
                label={`Add it to ${change.put_in}`}
              />
            ) : null}
            <CopyChange
              change={change.text}
              main={finding.decision.state === 'open' && !change.can_add}
            />
          </div>
        </>
      ) : null}
      <Drafts finding={finding} />
      {words ? <Decision finding={finding} words={words} /> : null}
    </Card>
  );
}

function Drafts({ finding }: { finding: CodingFinding }) {
  const { change, drafts, drafts_off, id, kind } = finding;
  return (
    <div className={change ? 'mt-4 border-t border-line pt-3.5' : ''}>
      <p className="m-0 leading-[1.5] text-fg-2">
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
      className="mt-4 border-t border-line pt-3.5 focus-visible:!outline-none"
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
            <p className="m-0 leading-[1.5] text-fg-2">{words.ask}</p>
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
        <div role="status">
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
            className={`${TEXT_LINK} max-md:min-h-[40px]`}
            onClick={() => save({ state: 'open' })}
          >
            Take this back
          </button>
        </div>
      )}
      {decide.isError ? (
        <p role="alert" className="m-0 mt-2 text-err">
          {decide.error.message}
        </p>
      ) : null}
    </div>
  );
}
