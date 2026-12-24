import { describe, expect, it } from 'vitest';
import { getReturnToDestination } from './traceLineage';

describe('getReturnToDestination', () => {
  it('accepts the known list destinations', () => {
    expect(getReturnToDestination({ returnTo: '/traces' })).toBe('/traces');
    expect(getReturnToDestination({ returnTo: '/traces?status=FAILED' })).toBe(
      '/traces?status=FAILED'
    );
    expect(getReturnToDestination({ returnTo: '/engine/runs' })).toBe('/engine/runs');
    expect(getReturnToDestination({ returnTo: '/engine/runs?page=2' })).toBe(
      '/engine/runs?page=2'
    );
    expect(getReturnToDestination({ returnTo: '/engine/runs/compare?fork=f' })).toBe(
      '/engine/runs/compare?fork=f'
    );
    expect(getReturnToDestination({ returnTo: '/sessions/abc' })).toBe('/sessions/abc');
    expect(getReturnToDestination({ returnTo: '/traces/abc?project_id=p&copilot=1' })).toBe(
      '/traces/abc?project_id=p&copilot=1'
    );
    expect(getReturnToDestination({ returnTo: '/investigate?project_id=p&chat=c' })).toBe(
      '/investigate?project_id=p&chat=c'
    );
  });

  it('falls back to /traces for anything else', () => {
    expect(getReturnToDestination(undefined)).toBe('/traces');
    expect(getReturnToDestination(null)).toBe('/traces');
    expect(getReturnToDestination({})).toBe('/traces');
    expect(getReturnToDestination({ returnTo: 42 })).toBe('/traces');
    expect(getReturnToDestination({ returnTo: 'https://evil.example' })).toBe('/traces');
    expect(getReturnToDestination({ returnTo: '/settings' })).toBe('/traces');
  });
});
