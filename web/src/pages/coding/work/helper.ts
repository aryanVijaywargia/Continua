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
export function priceOf({ address, agent, max_usd, model, pays }: CodingHelper): string {
  const runs = model ? `It runs ${model}` : 'It works';
  if (pays === 'plan') return `${runs} and uses a part of your plan’s limit.`;
  const stop = max_usd ? ` Continua stops it at $${max_usd}, counted at API prices.` : '';
  if (address) {
    return `${runs} through ${address}, the address that your ${AGENT_NAMES[agent]} is set to. What that costs depends on it.${stop}`;
  }
  if (pays === 'api_key') return `${runs} and costs money with your API key.${stop}`;
  return `${runs}. Continua can’t see what your sign-in pays for that.${stop}`;
}
