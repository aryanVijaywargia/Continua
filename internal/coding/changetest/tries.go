package changetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/continua-ai/continua/internal/coding/skilltest"
)

const (
	triesName = "tries.json"
	// asBefore is how long the outcome of a try counts. The packages of a project can change.
	asBefore = 24 * time.Hour
	// sayAgain is after how much silence a line says that it goes on.
	sayAgain = 20 * time.Second
)

// tries are the outcomes of earlier tries, so that a second start of a test is quick. They have no text of the project
// but the names of files that say which packages it needs.
type tries struct {
	// Program is the Continua that made them, with how many checks at the same time. Another one can try in another way.
	Program string         `json:"program"`
	Tried   map[string]try `json:"tried"`
	name    string
}

// try is one of them. Why is "" when the check passed.
type try struct {
	Why Why       `json:"why,omitempty"`
	At  time.Time `json:"at"`
	// Gets says which packages the runs get and do not get.
	Gets []string `json:"gets,omitempty"`
}

// readTries reads them. What is damaged, old or of another Continua is as good as none.
func readTries(folder string, atOnce int) *tries {
	t, program := &tries{}, fmt.Sprintf("%s %d", thisProgram(), atOnce)
	name := filepath.Join(folder, triesName)
	if data, err := os.ReadFile(name); err != nil || json.Unmarshal(data, t) != nil || t.Program != program || t.Tried == nil { //nolint:gosec // G304: in the folder of Continua.
		t = &tries{Program: program, Tried: map[string]try{}}
	}
	t.name = name
	return t
}

func thisProgram() string {
	name, err := os.Executable()
	if err != nil {
		return ""
	}
	info, err := os.Stat(name)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
}

func (r *Request) tryKey() string { return hash(r.key(), r.Commit, r.check) }

func (t *tries) of(r *Request) (one try, isKnown bool) {
	one, isKnown = t.Tried[r.tryKey()]
	return one, isKnown && time.Since(one.At) < asBefore
}

func (t *tries) add(r *Request, why Why, gets []string) error {
	t.Tried[r.tryKey()] = try{Why: why, At: time.Now(), Gets: gets}
	data, err := json.Marshal(t)
	if err == nil {
		err = errors.Join(os.WriteFile(t.name+".half", data, 0o600), os.Rename(t.name+".half", t.name))
	}
	if err != nil {
		return fmt.Errorf("remember the tries: %w", err)
	}
	return nil
}

// tryAll tries the checks of some tasks that nobody tried yet. A task without a failure can stay, also when it could not be
// tried. first is the number of the first one, for the person.
func (t *Test) tryAll(ctx context.Context, some []Request, known *tries, first int) (whys []*failure, untried []bool, err error) {
	whys, untried = make([]*failure, len(some)), make([]bool, len(some))
	if t.Try == nil {
		return whys, untried, nil
	}
	type news struct {
		at    int
		isEnd bool
		why   *failure
		err   error
		took  time.Duration
	}
	all, came := sync.WaitGroup{}, make(chan news)
	places := make(chan struct{}, max(t.AtOnce, 1))
	for i := range some {
		if _, isKnown := known.of(&some[i]); isKnown { // It passed: those that did not are not here.
			t.Say(some[i].ID() + ": its check passed at the last start.")
			continue
		}
		all.Go(func() {
			places <- struct{}{}
			defer func() { <-places }()
			came <- news{at: i}
			began := time.Now()
			why, err := t.try(ctx, &some[i])
			came <- news{at: i, isEnd: true, why: why, err: err, took: time.Since(began)}
		})
	}
	go func() {
		all.Wait()
		close(came)
	}()
	var errs []error
	still, running := time.NewTicker(sayAgain), map[int]time.Time{}
	defer still.Stop()
	for {
		select {
		case one, isOpen := <-came:
			if !isOpen {
				return whys, untried, errors.Join(errs...)
			}
			still.Reset(sayAgain)
			name := fmt.Sprintf("Try %d of at most %d, %s: ", first+one.at, mostTried, some[one.at].ID())
			if !one.isEnd {
				running[one.at] = time.Now()
				t.Say(name + "started.")
				continue
			}
			delete(running, one.at)
			whys[one.at] = one.why
			switch {
			case errors.Is(one.err, skilltest.ErrNotTried): // It says nothing about the task.
				untried[one.at] = true
				if errors.Is(one.err, skilltest.ErrNoStart) {
					t.noStart = one.err
				}
				t.Say(name + fmt.Sprintf("it could not be tried: %s.", strings.TrimPrefix(one.err.Error(), skilltest.ErrNotTried.Error()+": ")))
			case one.err != nil:
				errs = append(errs, one.err)
			case one.why != nil:
				t.Say(name + fmt.Sprintf("left out: %s.", one.why.text))
				errs = append(errs, known.add(&some[one.at], one.why.why, nil))
			default:
				t.Say(name + fmt.Sprintf("its check passed, in %s.", one.took.Round(time.Second)))
				errs = append(errs, known.add(&some[one.at], "", t.gets[some[one.at].key()]))
			}
		case <-still.C:
			longest := time.Duration(0)
			for _, began := range running {
				longest = max(longest, time.Since(began))
			}
			t.Say(fmt.Sprintf("Still trying. The longest check runs for %s now, and has %d minutes.", longest.Round(time.Second), int(longestCheck.Minutes())))
		}
	}
}
