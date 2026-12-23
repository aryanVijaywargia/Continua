package coding

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// A project can have a hundred thousand commands, and a parsed line is many times as large as its text.
//
//nolint:paralleltest // It measures the memory of the process, so nothing may run beside it.
func TestProject_KeepsNoParsedLines(t *testing.T) {
	session := &Session{ID: "s", Agent: agentlog.ClaudeCode, row: &codingsqlite.Session{ID: 1}}
	p, g := newProject(), &group{agent: agentlog.ClaudeCode}
	p.groups, g.project = []*group{g}, p
	size := 0
	lane := make([]*run, 0, 5_000)
	for i := range cap(lane) {
		text := fmt.Sprintf("cd /home/dev/shop && git commit -m part%d", i) + strings.Repeat(fmt.Sprintf(" && rg -n word%d internal/a.go | head -5", i), 10)
		size += len(text)
		lane = append(lane, &run{session: session, text: text, mark: agentlog.OK, at: start.Add(time.Duration(i) * time.Second)})
	}
	g.lanes = [][]*run{lane}
	p.refuse(&run{session: session, text: "git commit -m x", mark: agentlog.HookBlocked, at: start})

	heap := func() int {
		runtime.GC()
		var now runtime.MemStats
		runtime.ReadMemStats(&now)
		return int(now.HeapAlloc)
	}
	before := heap()
	for _, r := range lane {
		assert.True(t, p.staysRefused(r.text), "no later session has it")
		p.withoutWaysAround([]*run{r})
	}
	assert.Less(t, heap()-before, 2*size)
	runtime.KeepAlive(p)
}
