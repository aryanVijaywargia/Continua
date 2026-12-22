/** @type {import('tailwindcss').Config} */
export default {
  darkMode: 'class',
  content: ['./index.html', './src/**/*.{js,ts,jsx,tsx}', './design/*.tsx'],
  theme: {
    extend: {
      fontFamily: {
        sans: ['IBM Plex Sans', 'system-ui', '-apple-system', 'sans-serif'],
        condensed: ['IBM Plex Sans Condensed', 'Arial Narrow', 'sans-serif'],
        mono: ['IBM Plex Mono', 'ui-monospace', 'SFMono-Regular', 'monospace'],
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
