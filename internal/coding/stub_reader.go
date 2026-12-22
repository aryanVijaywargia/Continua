package coding

import (
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Progress is a stub until the reader is merged.
type Progress struct {
	FilesTotal, FilesDone, FilesFailed int
	StartedAt, FinishedAt, LastReadAt  time.Time
}

// Histories is a stub until the reader is merged.
func (s *Service) Histories() []agentlog.History { return nil }

// Progress is a stub until the reader is merged.
func (s *Service) Progress() (Progress, bool) { return Progress{}, false }
