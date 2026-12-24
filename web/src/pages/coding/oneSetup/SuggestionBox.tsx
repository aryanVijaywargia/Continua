import { Link } from 'react-router-dom';
import { MAIN_ACTION } from '../kit';
import { fullName } from '../projectLook';
import { Block, Item } from '../simple';
import { LIST, oneSetupPath, plural } from '../words';
import { useOpenSetups } from './useOpenSetups';

/** So many projects have their name here. The page has all of them. */
const NAMED = 3;

/** Leads to the page, while there is a project whose agents follow different rules. */
export function OneSetupSuggestion() {
  const open = useOpenSetups();
  if (open.length === 0) return null;
  const names = open.map(({ repository }) => fullName(repository));
  const more = names.length - NAMED;
  const listed = more > 1 ? [...names.slice(0, NAMED), plural(more, 'more project')] : names;
  return (
    <Block title="You use several agents in the same project">
      <Item
        mark="repair"
        title={
          names.length === 1 && open[0].state === 'gone'
            ? `The shared rules of ${names[0]} are gone`
            : `Your agents follow different rules in ${
                names.length === 1 ? names[0] : plural(names.length, 'project')
              }`
        }
        why={`${
          names.length === 1 ? '' : `${LIST.format(listed)}. `
        }A rule that you give to only one agent never reaches the others. You can keep the rules in one file for all of them.`}
        action={
          <Link to={oneSetupPath(open[0].repository.id)} className={MAIN_ACTION}>
            See the differences
          </Link>
        }
      />
    </Block>
  );
}
