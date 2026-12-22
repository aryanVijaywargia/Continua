# Shared UI primitives

Building blocks for the debugger redesign. Use these before you add a page-local variant.

## Components

- `DateTime` — local date-time ("Today 14:02:11"); the UTC ISO value is the `title` tooltip. `relative` shows "3m ago".
- `Tabs` / `TabPanel` — accessible tablist (`role="tab"`, `aria-selected`, arrow/Home/End keys); pair them with the same `idPrefix`.
- `Dialog` — every modal dialog: label, focus on open, Tab and Shift+Tab kept inside, Escape, and focus back to the opener. Mark the control that takes the focus first with `autoFocus`. `isModalOpen` (`modal.ts`) tells a page shortcut to do nothing behind a dialog.
- `StatusPill` — run and span status (OK, Failed, Running, Waiting, Cancelled, Completed); `boxed` for header use.
- `TraceName` / `StepName` / `SessionName` (`TraceName.tsx`) — a trace's or a step's name, or a muted "Unnamed trace" / "Unnamed step" when the name is missing, empty, or only white space. `SessionName` shows a session's name, else its external ID, else a muted "Unnamed session". For plain text (tab titles, options, tooltips, `aria-label`), use `traceLabel` / `stepLabel` / `sessionLabel` from `utils/format.ts`. These are display only: links and queries keep the recorded value.
- `SpanKindTag` — mono span-kind label (AGENT, LLM, TOOL, RETR, EMBED, STATE) in its kind color.
- `PageHeader` / `PageHeaderStats` — breadcrumb, title row (status, title, description, actions), and a stats strip.
- `NotFoundState` / `LoadErrorState` (`PageState.tsx`) — a whole page with no record (heading, one line, a link out), and a page that failed to load (error text, Retry). In a pane, give `LoadErrorState` the pane's padding with `className`.
- `EngineStatusPill` + `describeEngineStatus` (`engineStatus.ts`) — shell engine health ("Engine healthy · lag 0"); `short` is the label without "Engine" ("Healthy").
- `engineHealthQueryOptions` (`engineStatus.ts`) — the engine health query key and fetch; pass your poll interval.

## Formatters (`utils/format.ts`)

- `formatDateTime` — local "Today/Yesterday/Dec 8 14:02:11"; use it where a string is required (option text, template strings).
- `formatRelativeTime` — compact "42s ago", "3m ago", "in 18h"; a calendar day after 7 days.
- `formatDuration` — "212ms", "14.21s", "2m 08s", "2h 14m", "6d 0h 17m".
- `formatDerivedDuration` — `formatDuration`, but "<10ms" for durations derived from timestamps.
- `shortId` — the last 8 characters of an ID ("6a533100"). Put the full ID in a `title` or a copy control.

## Tokens (`styles/globals.css`, Tailwind names in `tailwind.config.js`)

Light values sit on `:root`, dark values on `html.dark`. Use the Tailwind names (`bg-panel`, `text-fg-3`, `border-line`).

- Surfaces: `ground` (page), `rail` (left nav), `panel` (cards, tables), `code` (code and payload wells).
- Lines: `line`, `line-strong`.
- Text: `fg`, `fg-2`, `fg-3`.
- Accent: `accent`, `accent-on`, `accent-bg`.
- Status: `ok`; `err`, `err-bg`, `err-line`; `warn`, `warn-bg`, `warn-line`.
- Selection: `sel` (selected row/nav), `mark` (selected-row edge, dark only), `hover`, `bar` (neutral waterfall bar).
- Span kinds: `kind-agent`, `kind-llm`, `kind-tool`, `kind-retr`, `kind-embed`, `kind-state`.
- Fonts: `font-sans` (IBM Plex Sans), `font-condensed` (titles), `font-mono` (IBM Plex Mono). The coding agents section has Atkinson Hyperlegible Next and Mono instead (`.logbook`).

The older `--c-*` and `--continua-*` variables now map onto these tokens. New code should use the tokens.
`StatusBadge`, `StatusDot`, and `formatExactTime` / `formatTimestamp` are older; move call sites to `StatusPill` and `DateTime` as pages are redesigned.
