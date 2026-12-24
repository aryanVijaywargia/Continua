package skilltest

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestChecksOf(t *testing.T) {
	folder := t.TempDir()
	for name, text := range map[string]string{
		"go.mod": "", "go.work": "go 1.24\n\nuse (\n\t.\n\t./engine // its module\n)\n", "gen/go.mod": "", "gen/a/a.go": "package a", "gen/b/b.go": "//go:build never\n\npackage b", "main.go": "package main", "internal/tide/tide.go": "package tide", "internal/tide/testdata/a.go": "", "engine/go.mod": "", "engine/pkg/run/run.go": "package run",
		"pnpm-lock.yaml": "", "package.json": `{"scripts": {"test": "pnpm --filter web test"}}`, "web/src/a.ts": "",
		"web/package.json": `{"scripts": {"test": "jest --watchAll", "typecheck": "tsc -w", "lint": "eslint ."}}`, "docs/package.json": `{"scripts": {"test": "echo no test specified"}}`,
		"sdk/pyproject.toml": "[tool.pytest]", "sdk/.venv/bin/python": "", "scripts/a.py": "", "tools/conftest.py": "",
		"kit/pyproject.toml": "[tool.pytest]", "kit/tests/conftest.py": "", "py/.venv/bin/python": "", "py/a/pytest.ini": "",
	} {
		put(t, folder, name, text)
	}
	for _, test := range []struct {
		files, want []string
	}{
		{[]string{"internal/tide/tide.go", "internal/tide/tide_test.go", "main.go", "engine/pkg/run/run.go"}, []string{"go test ./internal/tide .", "(cd engine && go test ./pkg/run)"}},
		{[]string{"internal/tide/new/new.go", "internal/tide/testdata/a.go", "internal/a b/c.go", "../out.go"}, nil},
		{[]string{"gen/a/a.go", "gen/b/b.go"}, []string{"(cd gen && GOWORK=off go test ./a)"}},
		{[]string{"web/src/a.ts", "web/src/new/b.tsx"}, []string{"(cd web && pnpm run lint)"}},
		{[]string{"docs/a.js"}, []string{"pnpm run test"}},
		{[]string{"sdk/a/b.py", "tools/c.py", "scripts/a.py"}, []string{"(cd sdk && .venv/bin/python -m pytest -q)", "(cd tools && python3 -m pytest -q)"}},
		{[]string{"kit/tests/a_test.py", "kit/src/a.py"}, []string{"(cd kit && python3 -m pytest -q)"}},
		{[]string{"py/a/b.py"}, []string{"(cd py/a && ../.venv/bin/python -m pytest -q)"}},
		{[]string{"main.rs", "README.md"}, nil},
	} {
		assert.Equal(t, test.want, ChecksOf(folder, test.files), test.files)
	}
}
