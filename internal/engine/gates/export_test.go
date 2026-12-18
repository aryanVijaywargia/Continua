package gates

import (
	"sync"

	"github.com/google/uuid"
)

// waits holds, by gate id, the channel that the next wait on the gate closes once it
// waits for a change.
var waits sync.Map

func init() {
	parked = func(id uuid.UUID) {
		if ch, ok := waits.LoadAndDelete(id); ok {
			close(ch.(chan struct{}))
		}
	}
}

// Parked returns a channel that the next wait on gate id closes once it has read the
// gate pending and waits for a change.
func Parked(id uuid.UUID) <-chan struct{} {
	ch := make(chan struct{})
	waits.Store(id, ch)
	return ch
}
