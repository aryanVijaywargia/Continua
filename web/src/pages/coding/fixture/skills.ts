import type {
  CodingCleanUp,
  CodingExtension,
  CodingMissedList,
  CodingSkillAdvice,
  CodingSkillFact,
  CodingSkillList,
} from "../../../api/coding";
import { plural } from "../words";
import { extensionOf, isUseOf } from "./overview";
import type { BuiltSession } from "./sessionBuilder";

const agent = "claude_code";

/** What the made-up skills have to be repaired. The others say only what the sessions show. */
const TO_FIX: Record<
  string,
  (sessions: readonly BuiltSession[]) => CodingSkillFact[]
> = {
  "release-notes": (sessions) => [
    {
      kind: "command_fails",
      agent,
      says: `It says to run \`npm run changelog\`. That failed in ${plural(sessions.length, "session")}: a command, script or target was not found.`,
      do: "Correct the command in the skill, or ask your agent to do it.",
      proof: sessions.map(({ session }) => ({
        session_id: session.id,
        at: session.started_at,
      })),
    },
  ],
};

/** In so many sessions an agent opened a skill until it is worth a test, as on the server. */
const TEST_SESSIONS = 5;

const WHOLE_PLUGIN =
  "Switch the whole plugin off and see if you miss it. One click brings it back.";
const AGENT_MISSES =
  "Switch it off and see if you miss it. One click brings it back. Agents can also overlook a skill that would help, so keep it when you know what it is for.";

/** The skills of `moreSkills` are in no session, so their models come from who used them. */
function seenByUsers(extension: CodingExtension): CodingSkillAdvice["seen"] {
  const { last_used_at, listed_sessions, used_by, used_sessions, uses } =
    extension;
  const first_listed_at = new Date(Date.now() - 40 * 86_400_000).toISOString();
  const all = used_by.map((user) => {
    const opened = Math.max(1, Math.round((used_sessions * user.uses) / uses));
    const sessions = Math.round((listed_sessions * user.uses) / uses);
    return { ...user, opened, sessions: Math.max(opened, sessions) };
  });
  return [...new Set(all.map((user) => user.agent))].map((agent) => {
    const users = all.filter((user) => user.agent === agent);
    const total = (key: "opened" | "sessions") =>
      users.reduce((sum, user) => sum + user[key], 0);
    return {
      agent,
      sessions: total("sessions"),
      opened_sessions: total("opened"),
      by_user: 0,
      by_agent: total("opened"),
      first_listed_at,
      ...(last_used_at ? { last_opened_at: last_used_at } : {}),
      models: users.map(({ model = "", opened, sessions }) => ({
        model,
        sessions,
        opened_sessions: opened,
      })),
    };
  });
}

/** What to do with each made-up skill, with the counts of the list and the answers of Clean up. */
export function sampleSkills(
  extensions: readonly CodingExtension[],
  setup: CodingCleanUp,
  sessions: readonly BuiltSession[],
): CodingSkillList {
  const skills = extensions
    .filter(({ kind }) => kind === "skill")
    .flatMap((extension): CodingSkillAdvice[] => {
      const { last_used_at, listed_sessions, name, used_sessions } = extension;
      const isThis = (item: { kind: string; name: string }) =>
        (item.kind === "skill" && item.name === name) ||
        (item.kind === "plugin" && name.startsWith(`${item.name}:`));
      const unused = setup.items.find(isThis);
      const done = setup.done.find(isThis);
      if (done?.state === "off") return [];
      const having = sessions.filter(({ session }) => session.agent === agent);
      const using = having.filter(({ steps }) =>
        steps.some((step) => isUseOf(extensionOf(`Skill:${name}`), step)),
      );
      const toFix = using.length > 0 ? (TO_FIX[name]?.(using) ?? []) : [];
      const own = using.length > 0 ? [] : seenByUsers(extension);
      const all: Pick<
        CodingSkillAdvice["seen"][number],
        "agent" | "by_agent" | "sessions"
      > = { agent, by_agent: used_sessions, sessions: listed_sessions };
      const often = (own.length > 0 ? own : [all]).find(
        ({ by_agent }) => by_agent >= TEST_SESSIONS,
      );
      const fact: CodingSkillFact = done
        ? {
            kind: "kept",
            agent,
            says: `No session used ${done.kind === "plugin" ? `the plugin \`${done.name}\`` : "it"}, and you said that you keep it.`,
          }
        : unused
          ? {
              kind: "unused",
              agent,
              says: unused.says,
              do:
                unused.by_hand ??
                (unused.kind === "plugin" ? WHOLE_PLUGIN : AGENT_MISSES),
            }
          : often
            ? {
                kind: "not_tested",
                agent: often.agent,
                says: `The agent opened it itself in ${often.by_agent} of ${plural(often.sessions, "session")}. That does not show whether it helps.`,
              }
            : used_sessions > 0
              ? {
                  kind: "in_use",
                  agent,
                  says: `It was opened in ${used_sessions} of ${plural(listed_sessions, "session")}. That can be right for a skill that few tasks need.`,
                }
              : {
                  kind: "too_early",
                  agent,
                  says: `Nobody opened it yet, but only ${plural(listed_sessions, "session")} had it. That is too few to say something.`,
                };
      const models = [
        ...new Set(having.map(({ session }) => session.models[0])),
      ].map((model) => ({
        model,
        sessions: having.filter(({ session }) => session.models[0] === model)
          .length,
        opened_sessions: using.filter(
          ({ session }) => session.models[0] === model,
        ).length,
      }));
      return [
        {
          name,
          group:
            toFix.length > 0
              ? "fix"
              : fact.kind === "unused"
                ? "try_without"
                : fact.kind === "not_tested"
                  ? "worth_a_test"
                  : "fine",
          facts: [...toFix, fact],
          files: name.includes(":")
            ? []
            : [`~/.claude/skills/${name}/SKILL.md`],
          clean_up: Boolean(unused?.change),
          tests: [],
          can_test: !name.includes(":"),
          seen:
            own.length > 0
              ? own
              : [
                  {
                    agent,
                    sessions: listed_sessions,
                    opened_sessions: used_sessions,
                    by_user: 0,
                    by_agent: used_sessions,
                    first_listed_at: having
                      .map(({ session }) => session.started_at)
                      .sort()[0],
                    ...(last_used_at ? { last_opened_at: last_used_at } : {}),
                    models: models.sort((a, b) => b.sessions - a.sessions),
                  },
                ],
        },
      ];
    });
  const order = ["fix", "try_without", "worth_a_test", "fine"];
  skills.sort((a, b) => order.indexOf(a.group) - order.indexOf(b.group));
  return { reading: false, notes: [], skills, built_in: 0, other_tests: [] };
}

/** The requests with the words of the one made-up skill that somebody could have opened. */
export function sampleMissed(
  skill: string,
  sessions: readonly BuiltSession[],
): CodingMissedList {
  const looked = sessions.reduce(
    (sum, { requests }) => sum + requests.length,
    0,
  );
  if (skill !== "sql-review") return { looked, requests: [] };
  const isAbout = /\b(quer(?:y|ies)|database|migration)\b/i;
  return {
    looked,
    requests: sessions
      .flatMap(({ prompts, session, steps }) =>
        steps.some((step) => isUseOf(extensionOf("Skill:sql-review"), step))
          ? []
          : [...prompts.values()].flatMap((prompt) => {
              const found = prompt.match(isAbout)?.[0];
              return found
                ? [
                    {
                      session_id: session.id,
                      at: session.started_at,
                      prompt: prompt.slice(0, 160),
                      words: [found.toLowerCase()],
                    },
                  ]
                : [];
            }),
      )
      .slice(0, 3),
  };
}
