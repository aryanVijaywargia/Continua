/** The person's agent looks for rules that do not fit together, also when they have no words in common. */

import { useEffect, useState, type ReactNode } from 'react';
import type { CodingSharedSetup } from '../../../api/coding';
import { useRefreshSharedSetup } from '../queries';
import { CopyForAgent } from '../simple';
import { LIST, plural } from '../words';
import { ConnectLink } from '../work/ConnectHelper';
import { priceOf, useHelper } from '../work/helper';
import { RepairButton, RepairPanel } from '../work/Repair';
import { useCompareOf } from '../work/repairs';

const promptOf = ({ claude_file, repository }: CodingSharedSetup) =>
  `In ${repository.path ?? repository.name}, Claude Code reads ${claude_file} and my other agents read AGENTS.md. Compare the rules in the two files. Tell me which rules contradict each other, so that nobody can follow both, and which ones say the same in other words. Quote both rules each time and say in one short sentence what the difference is. Take only what you are sure about. Do not change any file.`;

/** Says before a save that nobody compared the rules yet. The words of two rules say little about what they mean. */
export function NotCompared({
  onStarted,
  setup,
}: {
  onStarted: () => void;
  setup: CodingSharedSetup;
}) {
  const { compared, repository } = setup;
  const { helper, isReady, name } = useHelper();
  const isWorking = useCompareOf(repository.id)?.state === 'working';
  if (!compared?.can_start || (compared.is_done && !compared.is_old && !isWorking)) return null;
  return (
    <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2.5 rounded-[8px] bg-warn-bg px-3 py-2.5 text-xs leading-[1.5] text-fg">
      <p className="m-0 min-w-0 flex-[1_1_300px]">
        {isWorking
          ? `${name} is still comparing the rules. Better wait for what it finds.`
          : compared.is_old
            ? 'The rules changed after your agent compared them, so two of them can contradict each other now.'
            : 'Continua only finds rules with nearly the same words. Two rules with other words can still contradict each other, and no agent has compared them yet.'}
        {!isWorking && isReady && helper ? ` ${priceOf(helper)}` : ''}
      </p>
      {isWorking ? null : isReady ? (
        <RepairButton
          kind="compare_rules"
          label={compared.is_old ? 'Compare again first' : `Let ${name} compare them first`}
          onStarted={onStarted}
          project={repository.id}
        />
      ) : (
        <CopyForAgent quiet text={promptOf(setup)} what="Compare the rules" />
      )}
    </div>
  );
}

export function Compare({ setup }: { setup: CodingSharedSetup }) {
  const { compared, pairs = [], repository } = setup;
  const { helper, isReady, name } = useHelper();
  const work = useCompareOf(repository.id);
  const refresh = useRefreshSharedSetup(repository.id);
  const working = work?.state === 'working' ? work.id : undefined;
  const ready = work?.state === 'ready' ? work.id : undefined;
  // The setup has the pairs only when it is read again. Until then it is the one from before the work.
  const [seen, setSeen] = useState<string>();
  useEffect(() => {
    if (working) setSeen(working);
  }, [working]);
  useEffect(() => {
    if (!ready) return;
    let isGone = false;
    void refresh().then(() => {
      if (!isGone) setSeen(undefined);
    });
    return () => {
      isGone = true;
    };
  }, [ready, refresh]);
  if (!compared) return null;
  const { apart, can_start, is_done, is_old, left_out } = compared;
  if (!can_start) return null;
  const prompt = <CopyForAgent quiet text={promptOf(setup)} what="Compare the rules" />;
  if (work?.state === 'working' || work?.state === 'failed') {
    return (
      <div className="[&>*]:mt-0 mb-4">
        <RepairPanel repair={work}>{prompt}</RepairPanel>
      </div>
    );
  }
  if (ready && ready === seen) {
    return <Box title={`${name} is done. Loading what it found…`} />;
  }
  const start = (label: string) =>
    isReady ? <RepairButton kind="compare_rules" label={label} project={repository.id} /> : null;
  if (is_done && !is_old) {
    const against = pairs.filter(({ found }) => found === 'against').length;
    const alike = pairs.filter(({ found }) => found === 'same');
    const partly = alike.filter(({ more }) => more === 'both').length;
    const same = alike.length - partly;
    const found = [
      ...(against > 0 ? [plural(against, 'contradiction')] : []),
      ...(same > 0 ? [`${plural(same, 'rule')} that both files have in other words`] : []),
      ...(partly > 0 ? [`${plural(partly, 'pair')} of rules that say the same only in part`] : []),
    ];
    return (
      <Box
        action={start('Compare again')}
        title={
          found.length > 0
            ? `${name} compared the rules and found ${LIST.format(found)}.`
            : `${name} compared the rules and found nothing that does not fit together.`
        }
      >
        {apart > 0
          ? `In ${found.length > 0 ? plural(apart, 'other pair') : plural(apart, 'pair')}, each rule says something that the other one leaves out, so both rules stay. `
          : ''}
        {left_out > 0
          ? `${plural(left_out, 'more pair')} of rules ${left_out === 1 ? 'says' : 'say'} the same, but ${left_out === 1 ? 'is' : 'are'} not in the list: a rule can be in one pair only, and the list ends somewhere. `
          : ''}
        It can miss something, so look at the rules yourself too.
      </Box>
    );
  }
  return (
    <Box
      action={
        start(is_old ? 'Compare again' : `Let ${name} compare the rules`) ?? (
          <>
            {prompt}
            {helper?.state === 'signed_out' ? <ConnectLink helper={helper} /> : null}
          </>
        )
      }
      title={
        is_old
          ? 'The rules changed after your agent compared them.'
          : 'More of these rules can contradict each other.'
      }
    >
      {is_old
        ? 'It may not have seen all of them.'
        : 'Continua finds only those with nearly the same words. An agent can find others too.'}{' '}
      {isReady && helper
        ? `It gets the text of the rules and changes nothing. ${priceOf(helper)}`
        : ''}
    </Box>
  );
}

const Box = ({
  action,
  children,
  title,
}: {
  action?: ReactNode;
  children?: ReactNode;
  title: string;
}) => (
  <div className="mb-4 flex flex-wrap items-center gap-x-4 gap-y-2.5 rounded-[8px] border border-line bg-soft px-3 py-3 leading-[1.5]">
    <div className="min-w-0 flex-[1_1_300px]">
      <p role="status" className="m-0 font-medium">
        {title}
      </p>
      {children ? <p className="m-0 mt-0.5 max-w-[76ch] text-xs text-fg-3">{children}</p> : null}
    </div>
    <div className="flex flex-wrap items-center gap-2">{action}</div>
  </div>
);
