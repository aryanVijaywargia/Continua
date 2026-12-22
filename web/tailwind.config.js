/** @type {import('tailwindcss').Config} */
export default {
  darkMode: 'class',
  content: ['./index.html', './src/**/*.{js,ts,jsx,tsx}', './design/*.tsx'],
  theme: {
    extend: {
      fontFamily: {
        // From globals.css, because the coding agents section has fonts of its own.
        sans: 'var(--font-sans)',
        condensed: 'var(--font-condensed)',
        mono: 'var(--font-mono)',
      },
      colors: {
        // Design tokens from globals.css; they switch with the theme.
        ground: 'var(--ground)',
        rail: 'var(--rail)',
        panel: 'var(--panel)',
        code: 'var(--code)',
        line: { DEFAULT: 'var(--line)', strong: 'var(--line-strong)' },
        fg: { DEFAULT: 'var(--fg)', 2: 'var(--fg-2)', 3: 'var(--fg-3)' },
        accent: { DEFAULT: 'var(--accent)', on: 'var(--on-accent)', bg: 'var(--accent-bg)' },
        ok: 'var(--ok)',
        err: { DEFAULT: 'var(--err)', bg: 'var(--err-bg)', line: 'var(--err-line)' },
        warn: { DEFAULT: 'var(--warn)', bg: 'var(--warn-bg)', line: 'var(--warn-line)' },
        hover: 'var(--hover)',
        sel: 'var(--sel)',
        mark: 'var(--mark)',
        bar: 'var(--bar)',
        // Only in the coding agents section (.logbook).
        soft: 'var(--soft)',
        raised: 'var(--raised)',
        block: 'var(--block)',
        alarm: 'var(--alarm)',
        good: 'var(--good)',
        series: {
          1: 'var(--series-1)',
          2: 'var(--series-2)',
          3: 'var(--series-3)',
          4: 'var(--series-4)',
          rest: 'var(--series-rest)',
        },
        tip: { DEFAULT: 'var(--tip)', on: 'var(--on-tip)' },
        kind: {
          llm: 'var(--kind-llm)',
          tool: 'var(--kind-tool)',
          retr: 'var(--kind-retr)',
          embed: 'var(--kind-embed)',
          agent: 'var(--kind-agent)',
          state: 'var(--kind-state)',
        },
      },
    },
  },
  plugins: [],
};
