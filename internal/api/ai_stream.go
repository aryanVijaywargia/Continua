package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
)

const (
	// aiStreamPage is the number of steps that a stream reads at a time.
	aiStreamPage = 200
	// aiWriteTimeout is the time that a client has to take what the stream sends. It
	// frees the connection of a client that is gone.
	aiWriteTimeout = 30 * time.Second
)

// streamAIRun sends the events of the run with a seq over after, until the run ends. It
// reads them from the store, where the run puts each one first, so a slow client never
// holds up the run.
func (s *Server) streamAIRun(w http.ResponseWriter, r *http.Request, projectID, runID uuid.UUID, after int64) {
	ctx := r.Context()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	stream := http.NewResponseController(w)
	send := func(data []byte) error {
		// The stream outlives the server's WriteTimeout: the deadline moves with each write.
		if err := stream.SetWriteDeadline(time.Now().Add(aiWriteTimeout)); err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
		return stream.Flush()
	}

	// The client gets the headers at once, also when the run is quiet.
	if send(nil) != nil {
		return
	}
	ping := time.NewTicker(s.aiPing)
	defer ping.Stop()
	for {
		// The channel comes before the read, so a step stored in between still wakes us.
		changed, active := s.aiRunner().Watch(runID)
		steps, err := s.store.ListAIStepsAfter(ctx, runID, after, aiStreamPage)
		if err != nil {
			if ctx.Err() == nil {
				slog.ErrorContext(ctx, "read the events of an AI run", "run_id", runID, "err", err)
			}
			return
		}
		var page bytes.Buffer
		for i := range steps {
			event, err := apiAIRunEvent(projectID, &steps[i])
			if err != nil {
				slog.ErrorContext(ctx, "stream an AI run", "run_id", runID, "err", err)
				return
			}
			data, err := json.Marshal(event)
			if err != nil {
				slog.ErrorContext(ctx, "encode an AI event", "run_id", runID, "err", err)
				return
			}
			fmt.Fprintf(&page, "event: %s\ndata: %s\n\n", event.Type, data)
			after = event.Seq
		}
		if page.Len() > 0 && send(page.Bytes()) != nil {
			return
		}
		if len(steps) == aiStreamPage {
			continue
		}
		if !active {
			return
		}
		select {
		case <-changed:
		case <-ping.C:
			if send([]byte(": ping\n\n")) != nil {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}
