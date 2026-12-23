// Package readtest shows what a reader finds in a history as text, for the tests of the readers.
package readtest

import (
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/folder"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

// Read returns what a history has: a paragraph for each session or subagent, in the order of their first
// request, with a line for each request and each step.
func Read(t testing.TB, history agentlog.History) string {
	t.Helper()
	files, err := history.Files(true)
	require.NoError(t, err)
	type paragraph struct {
		start time.Time
		text  string
	}
	found := make([]paragraph, 0, len(files))
	for i := range files {
		batch := Batch(t, history, &files[i])
		start := files[i].ModTime
		if len(batch.Requests) > 0 {
			start = batch.Requests[0].Start
		}
		found = append(found, paragraph{start, show(&files[i], batch)})
	}
	slices.SortStableFunc(found, func(a, b paragraph) int { return a.start.Compare(b.start) })
	var all strings.Builder
	for _, p := range found {
		all.WriteString("\n" + p.text)
	}
	return all.String()
}

// Batch reads one file of a history whole.
func Batch(t testing.TB, history agentlog.History, file *agentlog.File) *agentlog.Batch {
	t.Helper()
	opened, err := folder.OpenOf(history, file.Path)
	require.NoError(t, err)
	defer opened.Close()
	info, err := opened.Stat()
	require.NoError(t, err)
	require.Equal(t, file.Size, info.Size(), "the size that the list has")
	require.True(t, file.ModTime.Equal(info.ModTime()), "the time that the list has")
	data, err := io.ReadAll(io.NewSectionReader(opened, 0, math.MaxInt64))
	require.NoError(t, err)
	reader, err := history.NewReader(&file.Source, "", nil)
	require.NoError(t, err)
	for line := range strings.Lines(string(data)) {
		reader.Line([]byte(line))
	}
	batch, _, err := reader.Batch()
	require.NoError(t, err)
	return batch
}

type place struct {
	role agentlog.Role
	n    int64
}

func show(file *agentlog.File, batch *agentlog.Batch) string {
	var b strings.Builder
	texts := map[place]string{}
	for _, text := range batch.Texts {
		texts[place{text.Role, text.N}] = strings.ReplaceAll(strings.TrimSpace(text.Text), "\n", " / ")
	}
	commands := map[int64]*agentlog.Command{}
	for i := range batch.Commands {
		commands[batch.Commands[i].Seq] = &batch.Commands[i]
	}
	if s := file.Source.Subagent; s != nil {
		fmt.Fprintf(&b, "SUBAGENT %q (%s)", s.Task, s.Name)
	} else {
		fmt.Fprintf(&b, "SESSION %q", texts[place{agentlog.Title, 0}])
	}
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(&b, " %s=%s", label, value)
		}
	}
	line("in", batch.Folder)
	line("branch", texts[place{agentlog.Branch, 0}])
	line("version", batch.Version)
	b.WriteString("\n")
	for _, listed := range batch.Listed {
		fmt.Fprintf(&b, "  lists %s %s\n", listed.Kind, listed.Name)
	}
	for _, unknown := range batch.Unknowns {
		fmt.Fprintf(&b, "  unknown %s %s %d\n", unknown.Level, unknown.Name, unknown.Count)
	}
	if batch.SkippedLines > 0 {
		fmt.Fprintf(&b, "  skipped %d\n", batch.SkippedLines)
	}
	for i := range batch.Requests {
		r := &batch.Requests[i]
		by := "asked"
		if r.Typed {
			by = "typed"
		}
		fmt.Fprintf(&b, "  %s %s: %s\n", r.Start.UTC().Format(time.TimeOnly), by, texts[place{agentlog.Prompt, int64(r.Number)}])
		for j := range batch.Steps {
			if s := &batch.Steps[j]; s.Request == r.Number {
				b.WriteString("    " + showStep(s, commands[s.Seq], texts) + "\n")
			}
		}
	}
	return b.String()
}

func showStep(s *agentlog.Step, command *agentlog.Command, texts map[place]string) string {
	var words []string
	add := func(format string, arguments ...any) { words = append(words, fmt.Sprintf(format, arguments...)) }
	add("%s %s", s.Kind, s.Name)
	if s.Mark != "" {
		add("%s", s.Mark)
	}
	if took := s.End.Sub(s.Start); !s.End.IsZero() && took > 0 {
		add("%s", took)
	}
	if t := s.Tokens; t != (agentlog.Tokens{}) {
		add("tokens %d+%d+%d>%d", t.Input, t.CacheWrite, t.CacheRead, t.Output)
	}
	if s.Skill != "" {
		add("skill %s", s.Skill)
	}
	if s.StartedSubagent != "" {
		add("starts a subagent")
	}
	if command != nil {
		if command.ExitCode != nil {
			add("exit %d", *command.ExitCode)
		}
		if command.CheckTool != "" {
			add("%s %s", command.CheckTool, command.CheckVerdict)
		}
	}
	title, output := texts[place{agentlog.StepTitle, s.Seq}], texts[place{agentlog.Output, s.Seq}]
	if s.Kind == agentlog.Tool {
		add("| %s", title)
	}
	if output != "" {
		add("| %s", output)
	}
	return strings.Join(words, " ")
}

// Same compares what a reader finds with the text in testdata/<name>.txt. With UPDATE_SAMPLES=1 it writes
// that file, for you to read before you commit it.
func Same(t testing.TB, name string, history agentlog.History) {
	t.Helper()
	got := Read(t, history)
	require.NotContains(t, got, samplekit.NeverStored)
	path := filepath.Join("testdata", name+".txt")
	if os.Getenv("UPDATE_SAMPLES") != "" {
		require.NoError(t, os.MkdirAll("testdata", 0o755))         //nolint:gosec // It is in the repository.
		require.NoError(t, os.WriteFile(path, []byte(got), 0o644)) //nolint:gosec // The same.
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, string(want), got)
}
