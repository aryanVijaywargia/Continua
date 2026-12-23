import type { CodingExtension } from '../../../api/coding';
import { RankedBars } from '../charts/RankedBars';
import { useModelColor } from '../home/useHomeChart';
import { Card, Dot, Label } from '../kit';
import { Stats } from '../sessions/SessionPeek';
import { SessionsWith } from '../sessions/SessionsWith';
import { periodTitle, useCodingView } from '../view';
import { shortAge } from '../words';
import { MissedRequests } from './MissedRequests';
import { FactList, OnEachModel } from './SkillFacts';
import { SkillAnswer, SkillNotTested } from './SkillTests';
import { useSkillTests } from './testWords';
import { Spark } from './UseList';
import { barsOfUsers, usesIn, type UseSlots } from './uses';
import { useSkillAdvice } from './useSkillAdvice';
import { verdictOf } from './verdict';

/** All that Continua knows about one skill, beside the list. */
export function SkillPeek({
  color,
  ever,
  isAllTime = false,
  isPage = false,
  skill,
  slots,
}: {
  color: string;
  /** The counts of all time. */
  ever?: CodingExtension;
  /** No session of the chosen period names it, so the numbers are those of all time. */
  isAllTime?: boolean;
  isPage?: boolean;
  skill: CodingExtension;
  slots: UseSlots;
}) {
  const { period } = useCodingView();
  const modelColor = useModelColor();
  const advice = useSkillAdvice(skill.name);
  const { isReady, of } = useSkillTests();
  const { results, tests } = of(skill.name);
  const hasModels = advice?.seen.some(({ models }) => models.length > 0);
  const Title = isPage ? 'h1' : 'h2';
  const heading = isPage ? 'h2' : 'h3';
  const values = usesIn(skill, slots);
  const lastUse = skill.last_used_at ?? ever?.last_used_at;
  return (
    <Card label={`The skill ${skill.name}`} className="!px-5 !pb-5 !pt-4">
      <div className="flex min-h-7 items-center gap-2.5">
        <Dot color={color} />
        <Title className="m-0 min-w-0 truncate font-mono text-base font-semibold">
          {skill.name}
        </Title>
        <span className="ml-auto shrink-0 text-xs text-fg-3">
          {isAllTime ? 'Numbers: all time' : periodTitle(period)}
        </span>
      </div>
      <Stats
        items={[
          ['Opened', skill.uses.toLocaleString('en-US')],
          [
            'In sessions',
            `${skill.used_sessions} of ${Math.max(skill.listed_sessions, skill.used_sessions)}`,
          ],
          ['Last use', lastUse ? shortAge(lastUse, new Date()) : ever ? 'never' : '–'],
        ]}
      />
      <SkillAnswer advice={advice} heading={heading} results={results} tests={tests} />
      {advice ? (
        <FactList advice={advice} heading={heading} isAnswered={results.length > 0} />
      ) : null}

      {skill.uses > 0 ? (
        <>
          {isAllTime ? null : (
            <section aria-label="Use over time" className="mt-5">
              <Label as={heading}>Use over time</Label>
              <div className="mt-2">
                <Spark color={color} height={64} values={values} />
              </div>
              <div className="mt-1 flex justify-between text-[11px] text-fg-3">
                <span>{slots.slots[0]?.label}</span>
                <span>{slots.slots.at(-1)?.label}</span>
              </div>
            </section>
          )}
        </>
      ) : (
        <p className="m-0 mt-4 rounded-[8px] bg-soft px-3 py-2.5 text-fg-2">
          {verdictOf(skill, period, ever).text}. Agents can also miss a skill that would help them.
        </p>
      )}
      <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,420px),1fr))] gap-x-9">
        {/* Beside the list, "Which model opens which skill" has these numbers. */}
        {skill.uses > 0 && (isPage || !hasModels) ? (
          <section aria-label="Opened by" className="mt-5">
            <Label as={heading}>Opened by</Label>
            <RankedBars
              parts={barsOfUsers(skill.used_by, modelColor)}
              total={skill.uses}
              write={(uses) => uses.toLocaleString('en-US')}
            />
          </section>
        ) : null}
        {advice && hasModels ? <OnEachModel heading={heading} seen={advice.seen} /> : null}
      </div>
      {skill.uses > 0 ? <SessionsWith extension={skill} isAllTime={isAllTime} /> : null}
      {advice && advice.seen.length > 0 ? (
        <MissedRequests heading={heading} name={skill.name} />
      ) : null}
      {isReady && results.length === 0 && (advice || tests.length > 0) ? (
        <SkillNotTested
          heading={heading}
          canTest={advice?.can_test ?? false}
          name={skill.name}
          tests={tests}
        />
      ) : null}
    </Card>
  );
}
