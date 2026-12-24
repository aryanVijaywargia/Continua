/**
 * Validates a `location.state.returnTo` value against the destinations the
 * trace-detail page is allowed to link back to: the lists, a session, another
 * trace and Investigate, whose evidence chips open a trace. Anything else falls
 * back to the traces list.
 */
export function getReturnToDestination(state: unknown): string {
  if (
    typeof state !== 'object' ||
    state === null ||
    !('returnTo' in state) ||
    typeof state.returnTo !== 'string'
  ) {
    return '/traces';
  }

  const { returnTo } = state;
  return returnTo === '/traces' ||
    returnTo.startsWith('/traces?') ||
    returnTo.startsWith('/traces/') ||
    returnTo === '/investigate' ||
    returnTo.startsWith('/investigate?') ||
    returnTo === '/engine/runs' ||
    returnTo.startsWith('/engine/runs?') ||
    returnTo.startsWith('/engine/runs/compare?') ||
    returnTo.startsWith('/sessions/')
    ? returnTo
    : '/traces';
}
