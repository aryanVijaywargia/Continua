import { Card, CardHead } from '../kit';
import { REST } from '../home/chartData';
import { StackedChart } from '../charts/StackedChart';
import { SERIES } from '../projectLook';
import { useCodingExtensions } from '../queries';
import { useCodingView } from '../view';
import { SkillModels } from './SkillModels';
import { allUsesIn, slotsOf, usesIn } from './uses';

/** How often skills were opened, and by which model. It asks for nothing, so only Advanced has it. */
export function SkillCharts() {
  const { period, query } = useCodingView();
  const { data } = useCodingExtensions(query);
  const used = data?.extensions.filter(({ kind, uses }) => kind === 'skill' && uses > 0) ?? [];
  if (used.length === 0) return null;
  const slots = slotsOf(used, period, query.from);
  return (
    <>
      <Card labelledBy="uses">
        <CardHead id="uses" title="How often your skills were opened" note={`per ${slots.step}`} />
        <StackedChart
          label="Uses of skills over time"
          least={1}
          series={[
            ...used.slice(0, SERIES).map((skill, place) => ({
              id: skill.name,
              name: skill.name,
              color: `var(--series-${place + 1})`,
              values: usesIn(skill, slots),
            })),
            {
              id: 'others',
              name: 'Others',
              color: REST,
              values: allUsesIn(used.slice(SERIES), slots),
            },
          ]}
          slots={slots.slots}
          write={(value) => value.toLocaleString('en-US')}
        />
      </Card>
      <SkillModels skills={used} replace={false} />
    </>
  );
}
