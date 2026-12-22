import { Link } from 'react-router-dom';
import type { CodingClaim, CodingFinding, CodingFindingKind } from '../../../api/coding';
import { Code, MAIN_ACTION, Planned, SECOND_ACTION, Sentence, TEXT_LINK } from '../kit';
import {
  AGENT_NAMES,
  draftPath,
  findingPath,
  PATHS,
  plural,
  proofPath,
  whenInSentence,
} from '../words';
import { Decide } from './Decide';
import { GroupBody } from './GroupBody';
import { Block, Change, Part, ToCleanUp } from './parts';
import type { Suggestion } from './useSuggestions';

/** What Continua saw, what would help, and what the person can do with it. */
export function SuggestionDetail({ suggestion }: { suggestion: Suggestion }) {
  const { claim, reasons } = suggestion;
  const [{ finding }] = reasons;
  return (
    <>
      {reasons.length > 1 ? (
        <GroupBody suggestion={suggestion} />
      ) : finding ? (
        <FindingBody finding={finding} reasons={reasons} />
      ) : (
        <ClaimBody claim={claim} reasons={reasons} />
      )}
      {claim.kind === 'unused_extension' ? null : (
        <p className="m-0 mt-4 text-xs leading-[1.6] text-fg-3">
          Change it yourself, or ask your{' '}
          <Link to={PATHS.connect} className={TEXT_LINK}>
            connected agent
          </Link>
          . From here, with your yes or full access: <Planned />
        </p>
      )}
    </>
  );
}

const WHAT_HELPS: Partial<Record<CodingFindingKind, string>> = {
  unmarked_failures:
    'One line in the instructions of the agent, so that a failed check always shows.',
  worked_instead: 'One line in the instructions of the agent that names the command that works.',
  repeated: 'A skill with these steps, so you do not ask for them each time.',
};

function FindingBody({
  finding,
  reasons,
}: {
  finding: CodingFinding;
  reasons: Suggestion['reasons'];
}) {
  const { agent, change, drafts, drafts_off, id, kind, last_seen_at, repeated, session_count } =
    finding;
  return (
    <>
      <Part title="What Continua saw">
        <SawText finding={finding} /> In {plural(session_count, 'session')} of {AGENT_NAMES[agent]},
        most recently {whenInSentence(last_seen_at)}.{' '}
        <Link to={findingPath(id)} className={TEXT_LINK}>
          Show the proof
        </Link>
      </Part>
      {repeated ? (
        <Block className="mt-3">
          {(repeated.commands ?? [repeated.request]).map((line) => (
            <div key={line}>{line}</div>
          ))}
        </Block>
      ) : null}
      <Part title="What would help">{WHAT_HELPS[kind]}</Part>
      {change ? <Change file={change.put_in} text={change.text} /> : null}
      {/* The page of the finding asks for the name of a skill that the person made. */}
      <Decide reasons={reasons} canApply={kind !== 'repeated'} change={change?.text}>
        {(drafts_off ? [] : drafts).map((draft, index) => (
          <Link
            key={draft}
            to={draftPath(id, draft)}
            className={index === 0 && !change ? MAIN_ACTION : SECOND_ACTION}
          >
            {draft === 'skill' ? 'Create a skill' : 'Create an eval'}
          </Link>
        ))}
      </Decide>
    </>
  );
}

function SawText({
  finding: { repeated, unmarked_failures, worked_instead },
}: {
  finding: CodingFinding;
}) {
  if (unmarked_failures) {
    return 'The output of these runs shows a failure, but the agent got no error with it, so it can miss it and go on.';
  }
  if (worked_instead) {
    return (
      <>
        Soon after it failed, <Code>{worked_instead.worked_command}</Code> worked. The next session
        does not know this and starts with the same error.
      </>
    );
  }
  return repeated
    ? `${plural(repeated.times, 'time')} ${repeated.commands ? 'in the same order' : 'in nearly the same words'}.`
    : null;
}

function ClaimBody({
  claim: { agent, change = '', kind, last_seen_at, of_sessions, proof, sessions, where },
  reasons,
}: {
  claim: CodingClaim;
  reasons: Suggestion['reasons'];
}) {
  return (
    <>
      <Part title="What Continua saw">
        Seen in{' '}
        {sessions === of_sessions
          ? plural(sessions, 'session')
          : `${sessions} of ${plural(of_sessions, 'session')}`}{' '}
        of {AGENT_NAMES[agent]}, most recently {whenInSentence(last_seen_at)}.{' '}
        {proof[0] ? (
          <Link to={proofPath(proof[0])} className={TEXT_LINK}>
            Show the proof
          </Link>
        ) : null}
      </Part>
      <Part title="What would help">
        {where ? 'One line in the instructions of the agent.' : <Sentence>{change}</Sentence>}
      </Part>
      {where ? <Change file={where} text={change} /> : null}
      <Decide reasons={reasons} change={where ? change : undefined}>
        {kind === 'unused_extension' ? <ToCleanUp /> : null}
      </Decide>
    </>
  );
}
