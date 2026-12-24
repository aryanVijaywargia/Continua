import { Link } from 'react-router-dom';
import { MAIN_ACTION } from '../kit';
import { fullName } from '../projectLook';
import { Block, Item } from '../simple';
import { LIST, oneSetupPath, plural } from '../words';
import { useOpenSetups } from './useOpenSetups';

/** So many projects have their name here. The page has all of them. */
const NAMED = 3;

/** Leads to the page, while there is a project whose agents have different rules or skills. */
export function OneSetupSuggestion() {
  const open = useOpenSetups();
  if (open.length === 0) return null;
  // The rules come first: an agent needs them in each session.
  const withRules = open.filter(({ has_open_rules }) => has_open_rules);
  const isAboutRules = withRules.length > 0;
  const shown = isAboutRules ? withRules : open;
  const names = shown.map(({ repository }) => fullName(repository));
  const more = names.length - NAMED;
  const listed = more > 1 ? [...names.slice(0, NAMED), plural(more, 'more project')] : names;
  const inProjects = names.length === 1 ? names[0] : plural(names.length, 'project');
  const skills = open.reduce((sum, { open_skills }) => sum + open_skills, 0);
  const reason = isAboutRules
    ? `A rule that you give to only one agent never reaches the others. You can keep the rules in one file for all of them.${
        skills > 0 ? ` ${plural(skills, 'skill')} can be shared too.` : ''
      }`
    : 'A skill that you give to one agent does not reach the others. A link gives it to all of them.';
  return (
    <Block title="You use several agents in the same project">
      <Item
        mark="repair"
        title={
          names.length === 1 && shown[0].state === 'gone'
            ? `The shared rules of ${names[0]} are gone`
            : isAboutRules
              ? `Your agents follow different rules in ${inProjects}`
              : `${plural(skills, 'skill')} ${skills === 1 ? 'does' : 'do'} not reach all your agents in ${inProjects}`
        }
        why={`${names.length === 1 ? '' : `${LIST.format(listed)}. `}${reason}`}
        action={
          <Link to={oneSetupPath(shown[0].repository.id)} className={MAIN_ACTION}>
            See the differences
          </Link>
        }
      />
    </Block>
  );
}
