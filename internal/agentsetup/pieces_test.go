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
		{aRule, "Setext title", "| a | b |\n|---|---|\n"},
		{aRule, "Setext title", "@AGENTS.md\n"},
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

// What stands above a list or code can turn its meaning around, so they are one piece.
func TestReadDocument_Whole(t *testing.T) {
	for name, tt := range map[string]struct {
		text string
		want []string
	}{
		"a sentence with a colon":    {"Never do these:\n\n- Push to main\n- Delete an order\n", []string{"Never do these: - Push to main - Delete an order"}},
		"a sentence without one":     {"Avoid the following.\n\n- Push to main\n", []string{"Avoid the following. - Push to main"}},
		"a sentence that is alone":   {"Be brief.\n\n- Push to main\n", []string{"Be brief.", "Push to main"}},
		"labels":                     {"**Do**\n\n- a\n- b\n\n**Don't**\n\n- c\n\ntext\n\n- d\n", []string{"**Do** - a - b", "**Don't** - c text - d"}},
		"code without a sign":        {"Run this:\n\n    make\n\n    make b\n\nThen look.\n", []string{"Run this: make make b", "Then look."}},
		"a tag":                      {"<rules>\nNever:\n\n## No heading\n- a\n\n- b\n</rules>\n- c\n", []string{"<rules> Never: ## No heading - a - b </rules>", "c"}},
		"steps":                      {"1. a\n\n2. b\n\n- c\n", []string{"a 2. b", "c"}},
		"a remark above a rule":      {"<!-- why -->\n- a\n\n<!-- alone -->\n\n- b\n", []string{"a", "b"}},
		"a remark in a rule":         {"- a <!-- why -->\n- `<!--` starts a remark\n- b\n", []string{"a <!-- why -->", "`<!--` starts a remark", "b"}},
		"a rule in a heading":        {"# X\n\n## Never edit generated files\n\n## Style\n\n- a\n", []string{"Never edit generated files", "a"}},
		"an import with text around": {"Read this:\n@AGENTS.md\nand this\n", []string{"Read this: @AGENTS.md", "and this"}},
		"a rule after an import":     {"- a\n\n@AGENTS.md\nNever push.\n", []string{"a", "@AGENTS.md", "Never push."}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, rulesIn(tt.text))
			assert.False(t, readDocument("", tt.text).isOdd)
		})
	}
}

func TestReadDocument_Titles(t *testing.T) {
	d := readDocument("", "# Always answer in German\n\n- a\n\n## C#\n\n- b\n\n## Git ##\n\n- c\n")
	assert.Nil(t, d.name, "it is a rule")
	sections := make([]string, 0, len(d.pieces))
	for i := range d.pieces {
		sections = append(sections, sectionOf(d.pieces[i].path))
	}
	assert.Equal(t, []string{"Always answer in German", "Always answer in German / C#", "Always answer in German / Git"}, sections)
}

func TestReadDocument_Managed(t *testing.T) {
	kinds := func(text string) (all []pieceKind) {
		d := readDocument("", text)
		for i := range d.pieces {
			all = append(all, d.pieces[i].kind)
		}
		return all
	}
	assert.Equal(t, []pieceKind{aManaged}, kinds("<!-- nx configuration start-->\n- a\n<!-- nx configuration end-->\n"))
	assert.Equal(t, []pieceKind{aManaged}, kinds("<!-- BEGIN:x-rules -->\n- a\n<!-- END:x-rules -->\n"))
	assert.Equal(t, []pieceKind{aRule, aComment}, kinds("<!-- START A -->\n- a\n<!-- END B -->\n"))
	assert.Equal(t, []pieceKind{aRule, aRule}, kinds("<!-- Getting started -->\n- a\n\n<!-- Send it at the end -->\n- b\n"))
}

func TestReadDocument_Odd(t *testing.T) {
	for _, text := range []string{
		"\ufeff# A\n", "a\r\nb\n", "---\nname: x\n---\n\n- a\n", "```sh\nmake\n", "<!-- x\n- a\n", "- a <!-- x\ny -->\n- b\n", "<!-- x\ny --> - b\n",
	} {
		assert.True(t, readDocument("", text).isOdd, "%q", text)
	}
}
