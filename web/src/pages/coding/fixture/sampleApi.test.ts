import { describe, expect, it } from 'vitest';
import { createSampleApi } from './sampleApi';

const NOW = Date.parse('2026-03-10T15:00:00Z');

describe('the made-up coding sessions', () => {
  it('has 44 sessions of three agents, with each fact on at least one', async () => {
    const { facets, sessions, total } = await createSampleApi({
      now: NOW,
    }).listSessions({ limit: 100 });
    expect(total).toBe(44);
    expect(facets.agents.map((agent) => agent.value).sort()).toEqual([
      'claude_code',
      'codex',
      'gemini_cli',
    ]);
    expect(new Set(sessions.flatMap((session) => session.facts.map((fact) => fact.kind)))).toEqual(
      new Set([
        'ended_failing',
        'failed_again',
        'said_passed',
        'unmarked_failures',
        'long_wait',
        'blocked_calls',
        'subagent_output',
        'compacted',
      ])
    );
    expect(sessions.filter((session) => session.live)).toHaveLength(1);
    expect(sessions.filter((session) => !session.numbers_checked)).toHaveLength(1);
  });

  it('is the same each time', async () => {
    const list = () => createSampleApi({ now: NOW }).listSessions({ limit: 100 });
    expect(await list()).toEqual(await list());
  });

  it('has totals that equal the steps, without what a session inherited', async () => {
    const api = createSampleApi({ now: NOW });
    const { sessions } = await api.listSessions({ limit: 100 });
    for (const row of sessions) {
      const { problem_total, requests, session, subagents } = await api.getSession(row.id);
      const lists = await Promise.all(
        [undefined, ...subagents.map((subagent) => subagent.id)].map((subagent_id) =>
          api.listSteps(row.id, { subagent_id, limit: 10_000 })
        )
      );
      const own = lists.flatMap((list) => list.steps).filter((step) => !step.inherited);
      expect(own).toHaveLength(session.step_count);
      expect(own.reduce((sum, step) => sum + (step.tokens?.output ?? 0), 0)).toBe(
        session.tokens.output
      );
      expect(requests.filter((request) => !request.inherited)).toHaveLength(session.request_count);
      const unmarked = own.filter((step) => step.check?.unmarked).length;
      expect(session.facts.find((fact) => fact.kind === 'unmarked_failures')?.count ?? 0).toBe(
        unmarked
      );
      expect(problem_total).toBeGreaterThanOrEqual(unmarked);
    }
  });

  it('has findings before a change and with each result after one', async () => {
    const { findings } = await createSampleApi({ now: NOW }).listFindings({});
    const checks = findings.filter((finding) => finding.kind === 'unmarked_failures');
    expect(
      checks.map((finding) => finding.comparison?.result ?? finding.decision.state).sort()
    ).toEqual(['not_seen', 'open', 'open', 'seen_again', 'still_measuring']);
  });

  it('has one finding of each other kind', async () => {
    const { findings } = await createSampleApi({ now: NOW }).listFindings({});
    const kinds = findings
      .map((finding) => finding.kind)
      .filter((kind) => kind !== 'unmarked_failures');
    expect(kinds.sort()).toEqual(['not_seen_again', 'repeated', 'worked_instead']);
  });

  it('has charts whose parts add up to each day', async () => {
    const api = createSampleApi({ now: NOW });
    const { total } = await api.listSessions({});
    for (const split of ['project', 'agent', 'model', 'problem'] as const) {
      const { series, slots, values } = await api.getActivity({
        split,
        step: 'day',
        time_zone: 'UTC',
      });
      // The list that a column opens has as many. A session that goes over midnight is in two.
      const lists = await Promise.all(slots.map((slot) => api.listSessions(slot)));
      expect(values.sessions).toEqual(lists.map((list) => list.total));
      const whole = split === 'problem' ? values.with_problems : values.sessions;
      expect(
        slots.map((_, slot) => series.reduce((sum, s) => sum + s.stacked_sessions[slot], 0))
      ).toEqual(whole);
    }
    const { days } = await api.getHours({ time_zone: 'UTC' });
    expect(days.flatMap(({ sessions }) => sessions).reduce((sum, count) => sum + count)).toBe(
      total
    );
  });

  it('gives no private text once the text is hidden', async () => {
    const api = createSampleApi({ now: NOW });
    await api.updateSettings({ hide_text: true });
    const { sessions } = await api.listSessions({ limit: 100 });
    const details = await Promise.all(sessions.map((session) => api.getSession(session.id)));
    const steps = await api.listSteps(sessions[0].id, {});
    const text = await api.getStepText(steps.steps[1].id);
    expect(text.input.state).toBe('hidden');
    expect(JSON.stringify([sessions, details, steps, text])).not.toMatch(
      /quill|tidepool|nested tables|go test \.\/|~\/projects/
    );
  });

  it('joins two projects until the person takes it back', async () => {
    const api = createSampleApi({ now: NOW });
    const { projects: before } = await api.listProjects();
    const [other, project] = before.map(({ repository }) => repository);
    const { projects } = await api.answerProject(project.id, { other: other.id, same: true });
    expect(projects).toHaveLength(before.length - 1);
    expect(projects.find(({ repository }) => repository.id === other.id)).toMatchObject({
      sessions: before[0].sessions + before[1].sessions,
      joined: [project],
    });
    expect((await api.listSessions({ project: [project.id] })).total).toBe(0);
    expect((await api.separateProject(project.id)).projects).toEqual(before);
    await expect(api.separateProject(project.id)).rejects.toMatchObject({ status: 404 });
  });

  it('refuses the sessions before the first consent', async () => {
    await expect(createSampleApi({ firstVisit: true }).listSessions({})).rejects.toMatchObject({
      status: 409,
    });
  });
});
