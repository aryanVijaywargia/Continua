/** The coding agent that does work for the person, and what a run of it uses. */

import type { CodingHelper } from '../../../api/coding';
import { useCodingHelpers } from '../queries';
import { AGENT_NAMES } from '../words';

export interface Helper {
  /** The one that would do the work. Absent while Continua looks, and when it knows none. */
  helper?: CodingHelper;
  isReady: boolean;
  name: string;
}

export function useHelper(): Helper {
  const { data } = useCodingHelpers();
  const helpers = data?.helpers ?? [];
  const helper = helpers.find(({ state }) => state === 'ready') ?? helpers[0];
  return {
    helper,
    isReady: helper?.state === 'ready',
    name: helper ? AGENT_NAMES[helper.agent] : 'Your agent',
  };
}

/** What a run costs, before the person starts it. */
export function priceOf({ pays }: CodingHelper): string {
  if (pays === 'plan') return 'It uses a part of your plan’s limit.';
  if (pays === 'api_key') return 'It costs money with your API key.';
  return 'It uses a part of your plan’s limit, or costs money with an API key.';
}
