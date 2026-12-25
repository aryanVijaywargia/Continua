import { Link } from 'react-router-dom';
import type { CodingClaim, CodingFinding, CodingFindingKind } from '../../../api/coding';
import { Code, MAIN_ACTION, SECOND_ACTION, Sentence, TEXT_LINK } from '../kit';
import {
  AGENT_NAMES,
  draftPath,
  findingPath,
  findingTitle,
  plural,
  proofPath,
  whenInSentence,
} from '../words';
import { useWorkFor } from '../work/repairs';
import { Decide } from './Decide';
import { GroupBody } from './GroupBody';
import { Block, Change, OneLine, Part } from './parts';
import { placeInSentence, type Suggestion } from './useSuggestions';
import { WriteLine, WriteSkill, WrittenBy } from './WriteLine';

/** What Continua saw, what would help, and what the person can do with it. */
export function SuggestionDetail({ suggestion }: { suggestion: Suggestion }) {
  const { claim, reasons } = suggestion;
  const [{ finding }] = reasons;
  if (reasons.length > 1) return <GroupBody suggestion={suggestion} />;
  return finding ? (
    <FindingBody claim={claim} finding={finding} place={placeInSentence(claim)} reasons={reasons} />
  ) : (
    <ClaimBody claim={claim} place={placeInSentence(claim)} reasons={reasons} />
  );
}

const WHAT_HELPS: Partial<Record<CodingFindingKind, string>> = {
  repeated: 'Make a skill with these steps.',
};

function FindingBody({
  claim,
  finding,
  place,
  reasons,
}: {
  claim: CodingClaim;
  finding: CodingFinding;
  place: string;
  reasons: Suggestion['reasons'];
}) {
  const { agent, change, drafts, drafts_off, id, kind, last_seen_at, repeated, session_count } =
    finding;
  const links = drafts_off || !change ? [] : drafts;
  const own = (isMain: boolean) =>
    change || drafts_off
      ? null
      : drafts.map((draft, index) => (
          <Link
            key={draft}
            to={draftPath(id, draft)}
            className={index === 0 && isMain ? MAIN_ACTION : SECOND_ACTION}
          >
            {draft === 'skill' && !isMain ? 'Write it yourself' : DRAFTS[draft]}
          </Link>
        ));
  return (
    <>
      <Part title={`What Continua saw in ${place}`}>
        {repeated ? null : `${findingTitle(finding)}. `}
        <SawText finding={finding} /> In {plural(session_count, 'session')} of {AGENT_NAMES[agent]},
        most recently {whenInSentence(last_seen_at)}.{' '}
        <Link to={findingPath(id)} className={TEXT_LINK}>
          Show the proof
        </Link>
      </Part>
      <Part title="What to do">{change ? <OneLine file={change.put_in} /> : WHAT_HELPS[kind]}</Part>
      {repeated ? (
        <Block className="mt-3">
          {(repeated.commands ?? [repeated.request]).map((line) => (
            <div key={line}>{line}</div>
          ))}
        </Block>
      ) : null}
      {change ? <Change file={change.put_in} path={change.file} text={change.text} /> : null}
      {/* The page of the finding asks for the name of a skill that the person made. */}
      {kind === 'repeated' ? (
        <WriteSkill claim={claim} reasons={reasons}>
          {(isMain) => own(isMain)}
        </WriteSkill>
      ) : (
        <Decide
          reasons={reasons}
          change={change?.text}
          file={change?.can_add ? change.put_in : undefined}
          path={change?.file}
        >
          {own(true)}
        </Decide>
      )}
      {links.length > 0 ? (
        <p className="m-0 mt-5 flex flex-wrap gap-x-4 gap-y-1">
          {links.map((draft) => (
            <Link key={draft} to={draftPath(id, draft)} className={TEXT_LINK}>
              {DRAFTS[draft]}
            </Link>
          ))}
        </p>
      ) : null}
    </>
  );
}

const DRAFTS = { skill: 'Create a skill', eval: 'Create an eval' } as const;

function SawText({
  finding: { repeated, unmarked_failures, worked_instead },
}: {
  finding: CodingFinding;
}) {
  if (unmarked_failures) return null;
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

/** What an agent needs to know when the change is a task, and no line that Continua has. */
function taskPrompt(claim: CodingClaim): string {
  const { change = '', repository, says } = claim;
  const path = repository?.path ? ` (${repository.path})` : '';
  return `In ${placeInSentence(claim)}${path}: ${says} ${change} Look at the setup first, and show me the change before you save it.`;
}

function ClaimBody({
  claim,
  place,
  reasons,
}: {
  claim: CodingClaim;
  place: string;
  reasons: Suggestion['reasons'];
}) {
  const { can_add, change = '', file, id, proof, says, where } = claim;
  const repair = useWorkFor(id);
  return (
    <>
      <Part title={`What Continua saw in ${place}`}>
        <Sentence>{says}</Sentence>{' '}
        {proof[0] ? (
          <Link to={proofPath(proof[0])} className={TEXT_LINK}>
            Show the proof
          </Link>
        ) : null}
      </Part>
      <Part title="What to do">
        {where ? <OneLine file={where} /> : <Sentence>{change}</Sentence>}
      </Part>
      {where ? (
        <>
          <Change file={where} path={file} text={change} />
          {repair ? <WrittenBy repair={repair} /> : null}
          <Decide
            reasons={reasons}
            change={change}
            file={can_add ? where : undefined}
            path={file}
          />
        </>
      ) : (
        <WriteLine claim={claim} prompt={taskPrompt(claim)} reasons={reasons} />
      )}
    </>
  );
}
