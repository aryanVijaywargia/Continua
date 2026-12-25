/** Who follows which rule of a project, and what the person decides about it. */

import type { ReactNode } from 'react';
import type {
  CodingRulePair,
  CodingRulePick,
  CodingRulePlace,
  CodingSharedChoices,
  CodingSharedRule,
  CodingSharedSetup,
} from '../../../api/coding';
import { Card, Segmented } from '../kit';
import { Fold } from '../simple';
import { AGENT_NAMES, plural } from '../words';
import { Compare } from './Compare';
import { Group, LINK, RuleText } from './parts';
import { rulesOf, sayingMore, type Side } from './pairs';
import { agentWords } from './useOpenSetups';

const CLAUDE = AGENT_NAMES.claude_code;

const BECAUSE: Record<NonNullable<CodingSharedRule['because']>, string> = {
  secret: 'It has a key or a password in it, so Continua never copies it.',
  managed: 'Another program writes this part of the file, so it stays where it is.',
  import: `It loads another file. Only ${CLAUDE} can do that.`,
  names_claude: `It names something that only ${CLAUDE} has.`,
  names_other: `It names an agent that is not ${CLAUDE}.`,
  learned: `Continua added it because of problems in ${CLAUDE} sessions.`,
};

const CHOOSE = 'Choose who follows what from now on.';

export function Rules({
  choices,
  onChoose,
  setup,
}: {
  choices: CodingSharedChoices;
  onChoose: (choices: CodingSharedChoices) => void;
  setup: CodingSharedSetup;
}) {
  const { others_name, pairs = [], rules = [] } = setup;
  const words = agentWords(setup);
  const inPair = new Set(pairs.flatMap(({ claude, shared }) => [...claude, ...shared]));
  // A pick between two rules is a decision about both. When both stay, each one still needs its place.
  const stays = new Set(
    pairs
      .filter(({ id }) => choices.picks?.[id] === 'both')
      .flatMap(({ claude, shared }) => [...claude, ...shared])
  );
  const unsure = rules.filter(({ id, in_doubt }) => in_doubt && (!inPair.has(id) || stays.has(id)));
  const single = rules.filter(({ id, in_doubt }) => !in_doubt && !inPair.has(id));
  const isFor = (place: CodingRulePlace) => (rule: CodingSharedRule) => rule.place === place;
  const inOne = single.filter(({ in_claude, in_shared }) => in_claude !== in_shared);
  const claude = inOne.filter(({ in_claude }) => in_claude);
  const others = inOne.filter(({ in_claude }) => !in_claude);
  const theirs = [...others, ...single.filter((rule) => rule.in_claude && rule.in_shared)].filter(
    isFor('others')
  );
  const both = single.filter((rule) => rule.in_claude && rule.in_shared && rule.place !== 'others');
  const setPlace = (ids: readonly string[], place: CodingRulePlace) =>
    onChoose({
      ...choices,
      places: { ...choices.places, ...Object.fromEntries(ids.map((id) => [id, place])) },
    });
  const left = unsure.filter(({ id }) => !choices.places?.[id]).map(({ id }) => id);
  const row = (rule: CodingSharedRule) => (
    <RuleRow
      key={rule.id}
      own={{
        place: rule.in_claude ? 'claude' : 'others',
        label: rule.in_claude ? `Only ${CLAUDE}` : words.onlyOthers,
      }}
      everyone={words.all}
      onPlace={(place) => setPlace([rule.id], place)}
      place={choices.places?.[rule.id] ?? (rule.in_doubt ? undefined : rule.place)}
      rule={rule}
    />
  );
  const these = (count: number) => (count === 1 ? 'this rule' : `these ${count} rules`);
  const claudeOnly = claude.filter(isFor('all'));
  const othersOnly = others.filter(isFor('all'));
  const claudeOwn = claude.filter(isFor('claude'));
  const own = (
    <>
      <Group
        all={claudeOwn}
        title={`${plural(claudeOwn.length, 'rule')} only for ${CLAUDE}`}
        note="That stays so, unless you choose something else."
      >
        {row}
      </Group>
      <Group
        all={theirs}
        title={`${plural(theirs.length, 'rule')} only for ${words.others}`}
        note={`AGENTS.md has a part for that, “${others_name}”. ${CLAUDE} reads that file too, and the heading tells it to leave that part out.`}
      >
        {row}
      </Group>
    </>
  );

  return (
    <Card label="Who follows which rule">
      <Compare setup={setup} />
      <Pairs choices={choices} onChoose={onChoose} setup={setup} />
      <Group
        all={unsure}
        title={
          unsure.length === 1
            ? 'Who should follow this rule?'
            : `Who should follow these ${unsure.length} rules?`
        }
        note="Each one names something of one agent, but the others may need it too. Continua can’t tell, so please choose."
        extra={
          left.length > 1 ? (
            <p className="m-0 mt-1.5 text-xs text-fg-3">
              For the {left.length} that are left:{' '}
              <button type="button" className={LINK} onClick={() => setPlace(left, 'all')}>
                {words.all} agents follow them
              </button>
            </p>
          ) : null
        }
      >
        {row}
      </Group>
      <Group
        all={claudeOnly}
        title={`Only ${CLAUDE} gets ${these(claudeOnly.length)} now`}
        note={CHOOSE}
      >
        {row}
      </Group>
      <Group
        all={othersOnly}
        title={`${words.onlyOthers} ${words.isOne ? 'gets' : 'get'} ${these(othersOnly.length)} now`}
        note={CHOOSE}
      >
        {row}
      </Group>
      {setup.state === 'drifted' && claudeOwn.length + theirs.length > 0 ? (
        // The person decided about these when they shared the rules.
        <div className="mt-3">
          <Fold
            isPlain
            title={`${plural(claudeOwn.length + theirs.length, 'rule')} only for some agents`}
          >
            {own}
          </Fold>
        </div>
      ) : (
        own
      )}
      {both.length > 0 ? (
        <div className="mt-3 first:mt-0">
          <Fold isPlain title={`${words.all} agents get ${plural(both.length, 'rule')} already`}>
            <ul className="m-0 list-none space-y-2 p-0 pl-[22px] text-fg-2">
              {both.map(({ id, text }) => (
                <li key={id} className="leading-[1.45]">
                  <RuleText>{text}</RuleText>
                </li>
              ))}
            </ul>
          </Fold>
        </div>
      ) : null}
    </Card>
  );
}

function RuleRow({
  everyone,
  onPlace,
  own,
  place,
  rule: { because, in_doubt, is_fixed, section, text },
}: {
  everyone: string;
  onPlace: (place: CodingRulePlace) => void;
  /** What the choice is besides all agents. */
  own: { place: CodingRulePlace; label: string };
  /** Absent for a rule in doubt, until the person chooses. */
  place: CodingRulePlace | undefined;
  rule: CodingSharedRule;
}) {
  const note: ReactNode = because && !in_doubt ? BECAUSE[because] : section;
  return (
    <li className="flex flex-wrap items-center gap-x-4 gap-y-1.5 py-2.5">
      <div className="min-w-0 flex-[1_1_240px] leading-[1.45]">
        <RuleText>{text}</RuleText>
        {note ? <span className="block text-xs leading-[1.5] text-fg-3">{note}</span> : null}
      </div>
      {is_fixed ? null : (
        <Segmented<CodingRulePlace | ''>
          label={`Who follows: ${text}`}
          value={place ?? ''}
          onChange={(value) => value && onPlace(value)}
          options={[
            { value: 'all', label: everyone },
            { value: own.place, label: own.label },
          ]}
        />
      )}
    </li>
  );
}

/** What the agent says about a pair. */
function foundText({ claude, found, more, shared }: CodingRulePair): string {
  if (found === 'same') {
    if (more === 'both') return 'They say nearly the same, and each one says something more.';
    return more ? 'They say nearly the same.' : 'They say the same.';
  }
  // With several on both sides, one can fit some of the others.
  return claude.length > 1 && shared.length > 1
    ? 'Some of these contradict each other.'
    : 'They contradict each other.';
}

const PICKS: ReadonlyArray<{ value: Side; file: string }> = [
  { value: 'claude', file: 'CLAUDE.md' },
  { value: 'shared', file: 'AGENTS.md' },
];

/**
 * Two rules with nearly the same words say the same or contradict each other. Only a person can tell. A side has several
 * rules when its file says something in more than one place, so that none of them stays by mistake.
 */
function Pairs({
  choices,
  onChoose,
  setup: { pairs = [], rules = [] },
}: {
  choices: CodingSharedChoices;
  onChoose: (choices: CodingSharedChoices) => void;
  setup: CodingSharedSetup;
}) {
  const pick = (
    some: readonly CodingRulePair[],
    valueOf: (pair: CodingRulePair) => CodingRulePick
  ) =>
    onChoose({
      ...choices,
      picks: {
        ...choices.picks,
        ...Object.fromEntries(some.map((pair) => [pair.id, valueOf(pair)])),
      },
    });
  const left = pairs.filter(({ id }) => !choices.picks?.[id]);
  // Either one would take something away that only the other one says.
  const isPartly = ({ more }: CodingRulePair) => more === 'both';
  const partly = left.filter(isPartly).length;
  const pickLeft = (side: Side) => pick(left, (pair) => (isPartly(pair) ? 'both' : side));
  return (
    <Group
      all={pairs}
      title={
        pairs.length === 1
          ? 'One rule is not the same in the two files'
          : `${pairs.length} rules are not the same in the two files`
      }
      note="They can say the same in other words, or contradict each other. Pick what all agents follow."
      extra={
        left.length > 1 ? (
          <p className="m-0 mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg-3">
            For the {left.length} that are left:
            <button type="button" className={LINK} onClick={() => pickLeft('claude')}>
              Take those of CLAUDE.md
            </button>
            <button type="button" className={LINK} onClick={() => pickLeft('shared')}>
              Take those of AGENTS.md
            </button>
            {partly > 0 ? (
              <span className="basis-full">
                {partly === 1 ? 'One of them keeps' : `${partly} of them keep`} both rules with
                either button, because each rule says something more.
              </span>
            ) : null}
          </p>
        ) : null
      }
    >
      {(pair) => {
        const both = {
          claude: rulesOf(pair, 'claude', rules),
          shared: rulesOf(pair, 'shared', rules),
        };
        const all = [...both.claude, ...both.shared];
        // The same words below “Don’t” say something else.
        const isApart = all.some(({ section }) => section !== all[0].section);
        const picked = choices.picks?.[pair.id];
        const more = sayingMore(pair, rules);
        const isLess = more && (picked === 'claude' || picked === 'shared') && picked !== more.side;
        return (
          <li key={pair.id} className="py-2.5">
            <fieldset className="m-0 min-w-0 border-0 p-0">
              <legend className="sr-only">Which rule stays?</legend>
              {pair.found ? (
                <p className="m-0 mb-1.5 leading-[1.45] text-fg-2 [overflow-wrap:anywhere]">
                  <b className="font-medium text-fg">{foundText(pair)}</b> {pair.why}
                </p>
              ) : null}
              <div className="grid gap-1.5 md:grid-cols-2">
                {PICKS.map(({ file, value }) => {
                  const side = both[value];
                  return (
                    <Choice
                      key={value}
                      isPicked={picked === value}
                      name={pair.id}
                      onPick={() => pick([pair], () => value)}
                    >
                      {side.map(({ id, section, text }) => (
                        <span key={id} className="mb-1 block">
                          <RuleText>{text}</RuleText>
                          {isApart && side.length > 1 ? (
                            <span className="block text-xs text-fg-3">{below(section)}</span>
                          ) : null}
                        </span>
                      ))}
                      <span className="block text-xs text-fg-3">
                        {file} has {side.length === 1 ? 'this one' : `these ${side.length}`}
                        {isApart && side.length === 1 ? `, ${below(side[0].section)}` : ''}
                        {more?.side === value ? (
                          <b className="font-medium text-fg-2">
                            {more.isSure ? '. It says more.' : '. It is longer and can say more.'}
                          </b>
                        ) : null}
                      </span>
                    </Choice>
                  );
                })}
                <Choice
                  className="md:col-span-2"
                  isPicked={picked === 'both'}
                  name={pair.id}
                  onPick={() => pick([pair], () => 'both')}
                >
                  Keep {all.length > 2 ? 'all of them' : 'both'}.
                  {more?.side === 'both'
                    ? ' Each one says something more.'
                    : ' They are about different things.'}
                </Choice>
              </div>
              {isLess ? (
                <p
                  role="status"
                  className="m-0 mt-1.5 rounded-[8px] bg-warn-bg px-3 py-2 text-xs leading-[1.5] text-fg"
                >
                  {more.side === 'both'
                    ? 'Each one says something that the other one leaves out. What only the other one says is gone after it, so better keep both.'
                    : more.isSure
                      ? 'You picked the one that says less. What only the other one says is gone after it.'
                      : 'You picked the shorter one. If the other one says something more, that is gone after it.'}
                </p>
              ) : null}
            </fieldset>
          </li>
        );
      }}
    </Group>
  );
}

const below = (section: string) => `below “${section || 'no heading'}”`;

function Choice({
  children,
  className = '',
  isPicked,
  name,
  onPick,
}: {
  children: ReactNode;
  className?: string;
  isPicked: boolean;
  name: string;
  onPick: () => void;
}) {
  return (
    <label
      className={`flex min-w-0 cursor-pointer gap-2.5 rounded-[8px] border px-3 py-2 leading-[1.45] ${
        isPicked ? 'border-fg-3 bg-sel' : 'border-line hover:bg-hover'
      } ${className}`}
    >
      <input
        type="radio"
        name={name}
        checked={isPicked}
        onChange={onPick}
        className="mt-0.5 h-4 w-4 shrink-0 accent-[var(--accent)]"
      />
      <span className="min-w-0">{children}</span>
    </label>
  );
}
