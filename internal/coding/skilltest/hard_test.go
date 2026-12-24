package skilltest

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHard(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	for name, text := range map[string]string{
		"go.mod":              "module example.com/ships\n",
		"serve/a.go":          "package serve\n",
		"serve/a_test.go":     "package serve\n\nfunc a() { httptest.NewServer(nil) }\n",
		"serve/deep/a.go":     "package deep\n",
		"record/a_test.go":    "package record\n\nfunc a() { httptest.NewRecorder() }\n",
		"dial/a_test.go":      "package dial\n\nfunc a() { net.Listen(\"tcp\", \"127.0.0.1:0\") }\n",
		"kit/fake/fake.go":    "package fake\n\nfunc A() { httptest.NewTLSServer(nil) }\n",
		"sail/a_test.go":      "package sail\n\nimport \"example.com/ships/kit/fake\"\n",
		"keys/a_test.go":      "package keys\n\nconst a = \"ghp_" + strings.Repeat("aB3", 12) + "\"\n",
		"web/package.json":    `{"scripts": {"test": "vitest run"}}`,
		"web/src/a.ts":        "export const a = 1\n",
		"web/src/a.test.ts":   "const a = createServer(() => {})\n",
		"docs/package.json":   `{"scripts": {"test": "vitest run"}}`,
		"docs/src/server.ts":  "app.listen(3000)\n",
		"sdk/pytest.ini":      "",
		"sdk/src/a.py":        "a = 1\n",
		"sdk/tests/test_a.py": "def test_a(httpserver):\n    pass\n",
		"tools/pytest.ini":    "",
		"tools/test_a.py":     "def test_a():\n    pass\n",
	} {
		put(t, project, name, text)
	}
	gitIn(t, project, "init", "-q")
	gitIn(t, project, "add", ".")
	hard := FindHard(t.Context(), project)
	for name, want := range map[string]bool{
		"serve/a.go": true, "serve/new.go": true, "serve/deep/a.go": false, "record/a.go": false, "dial/a.go": true, "sail/a.go": true, "keys/a.go": true, "main.go": false,
		"web/src/a.ts": true, "web/src/b/c.tsx": true, "docs/src/a.ts": false, "sdk/src/a.py": true, "tools/a.py": false, "README.md": false,
	} {
		assert.Equal(t, want, hard.Has([]string{"README.md", name}), name)
	}
	assert.False(t, FindHard(t.Context(), t.TempDir()).Has([]string{"serve/a.go"}), "no project of Git")
}
