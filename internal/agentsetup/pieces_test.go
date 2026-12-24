package agentsetup

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

const manyPieces = `# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

<!-- TOOL:START -->
## Kept by a tool
- Not a rule
<!-- TOOL:END -->

## Commands

Run these:

- ` + "`make a`" + `
- ` + "`make b`" + `

Then look at the log.

- One point
  with more
  - and a part
- Another point

` + "```bash\n# no heading\nmake c\n```" + `

### Steps
1. First
2. Second

---

Setext title
------------
| a | b |
|---|---|
@AGENTS.md
`

func TestReadDocument(t *testing.T) {
	d := readDocument("claude", manyPieces)
	type short struct {
		kind    pieceKind
		section string
		text    string
	}
	got := make([]short, 0, len(d.pieces))
	for i := range d.pieces {
		got = append(got, short{d.pieces[i].kind, sectionOf(d.pieces[i].path), d.pieces[i].text})
	}
	assert.Equal(t, []short{
		{aGreeting, "", greeting + "\n"},
		{aManaged, "", "<!-- TOOL:START -->\n## Kept by a tool\n- Not a rule\n<!-- TOOL:END -->\n"},
		{aRule, "Commands", "Run these:\n\n- `make a`\n- `make b`\n"},
		{aRule, "Commands", "Then look at the log.\n"},
		{aRule, "Commands", "- One point\n  with more\n  - and a part\n"},
		{aRule, "Commands", "- Another point\n\n```bash\n# no heading\nmake c\n```\n"},
		{aRule, "Commands / Steps", "1. First\n2. Second\n"},
		{aDivider, "Commands / Steps", "---\n"},
		{aRule, "Setext title", "| a | b |\n|---|---|\n@AGENTS.md\n"},
	}, got)
	assert.Equal(t, "CLAUDE.md", d.name.text)
	assert.Equal(t, manyPieces, d.text(nil, nil, false), "nothing is lost")
}

func TestDocument_Text(t *testing.T) {
	d := readDocument("claude", "# Shop\n\n## A\n\n- one\n- two\n\n## B\n\n- three\n\n### C\n\n- four\n\n## Empty\n")
	assert.Equal(t, "# Shop\n\n## A\n\n- one\n\n## Empty\n", d.text(map[int]bool{1: true, 2: true, 3: true}, nil, false))
	assert.Equal(t, "## A\n\n- one\n- 2\n\n## B\n\n### C\n\n- four\n\n## Empty\n", d.text(map[int]bool{2: true}, map[int]string{1: "- 2\n"}, true))
	assert.Equal(t, "# Shop\n\n## Empty\n", d.text(map[int]bool{0: true, 1: true, 2: true, 3: true}, nil, false))
}
