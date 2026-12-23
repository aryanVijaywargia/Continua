import { Link } from 'react-router-dom';
import type { CodingExtension } from '../../../api/coding';
import { RankedBars } from '../charts/RankedBars';
import { useModelColor } from '../home/useHomeChart';
import { Card, Dot, Label, PlannedAction, SECOND_ACTION } from '../kit';
import { Stats } from '../sessions/SessionPeek';
import { periodTitle, useCodingView } from '../view';
import { modelName, PATHS, shortAge } from '../words';
import { Spark } from './UseList';
import { hasTimes, usesIn, type UseSlots } from './uses';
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
  const Title = isPage ? 'h1' : 'h2';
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
          ['Last use', lastUse ? shortAge(lastUse, new Date()) : 'never'],
        ]}
      />

      {skill.uses > 0 ? (
        <>
          {isAllTime || !hasTimes([skill]) ? null : (
            <section aria-label="Use over time" className="mt-5">
              <Label as="h3">Use over time</Label>
              <div className="mt-2">
                <Spark color={color} height={64} values={values} />
              </div>
              <div className="mt-1 flex justify-between text-[11px] text-fg-3">
                <span>{slots.slots[0]?.label}</span>
                <span>{slots.slots.at(-1)?.label}</span>
              </div>
            </section>
          )}
          <section aria-label="Opened by" className="mt-4">
            <Label as="h3">Opened by</Label>
            <RankedBars
              parts={skill.used_by.map(({ agent, model, uses }) => ({
                id: `${agent} ${model}`,
                name: modelName(model),
                color: model ? modelColor(model) : undefined,
                value: uses,
              }))}
              total={skill.uses}
              write={(uses) => uses.toLocaleString('en-US')}
            />
          </section>
          <Link
            to={`${PATHS.sessions}?q=${encodeURIComponent(skill.name)}`}
            className={`mt-4 ${SECOND_ACTION}`}
          >
            Find the sessions that name it
          </Link>
        </>
      ) : (
        <p className="m-0 mt-4 rounded-[8px] bg-soft px-3 py-2.5 text-fg-2">
          {verdictOf(skill, period, ever).text}. Agents can also miss a skill that would help them.
        </p>
      )}

      <section aria-label="Does it help?" className="mt-5 border-t border-line pt-3.5">
        <div className="flex items-center gap-3">
          <div className="min-w-0 flex-1">
            <h3 className="m-0 text-[13px] font-semibold">Does it help?</h3>
            <p className="m-0 text-xs leading-[1.5] text-fg-3">
              Not tested yet. A test runs the same tasks with it and without it, on each model.
            </p>
          </div>
          <PlannedAction>Test it</PlannedAction>
        </div>
      </section>
    </Card>
  );
}
