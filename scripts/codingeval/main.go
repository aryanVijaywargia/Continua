// Command codingeval measures if a coding agent does better with Continua's tools about past
// sessions. It writes made-up projects with made-up session histories, starts Claude Code on
// questions and small tasks with and without Continua, and scores each run with fixed rules.
// scripts/codingeval/README.md says how to run it and what the results mean.
//
// Each run is a real model call on the account that Claude Code is signed in to. -stand-in
// replaces the model by a scripted one, to try everything without that.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

type options struct {
	bin, out, model   string
	set               string
	limit, atOnce     int
	standIn           bool
	buildOnly, report bool
}

func main() {
	var o options
	flag.StringVar(&o.bin, "bin", "", "the continua binary; empty builds ./cmd/continua")
	flag.StringVar(&o.set, "set", setSecond, "the questions and tasks: pilot, second, or held-back, which nobody tunes against")
	flag.StringVar(&o.out, "out", "", "the folder of the test (default bin/codingeval/<set>)")
	flag.StringVar(&o.model, "model", "claude-opus-5-6", "the model of the agent")
	flag.IntVar(&o.limit, "limit", 2, "how many of the runs that are left to do now")
	flag.IntVar(&o.atOnce, "j", 1, "how many runs at the same time")
	flag.BoolVar(&o.standIn, "stand-in", false, "use a scripted model instead of a real one: free, and says nothing about agents")
	flag.BoolVar(&o.buildOnly, "build", false, "only write the projects, the histories and the plugins")
	flag.BoolVar(&o.report, "report", false, "only write the report again")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, &o); err != nil {
		stop()
		fmt.Fprintln(os.Stderr, "codingeval:", err)
		os.Exit(1) //nolint:gocritic // stop has run.
	}
}

func run(ctx context.Context, o *options) error {
	if !slices.Contains([]string{setPilot, setSecond, setHeldBack}, o.set) {
		return fmt.Errorf("no set has the name %q", o.set)
	}
	out := o.out
	if out == "" {
		out = filepath.Join("bin", "codingeval", o.set)
		if o.standIn {
			out += "-stand-in"
		}
	}
	out, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	s := newSuite(out, o.set)
	if o.report {
		return s.writeReport()
	}
	if err := s.claim(); err != nil {
		return err
	}
	bin, err := binary(ctx, o.bin, out)
	if err != nil {
		return err
	}
	if err := s.build(ctx, bin, time.Now()); err != nil {
		return err
	}
	if o.buildOnly {
		fmt.Println("The test is in", out)
		return nil
	}
	claude, err := exec.LookPath("claude")
	if err != nil {
		return errors.New("no claude on the PATH")
	}
	r := &runner{suite: s, claude: claude, model: o.model, env: os.Environ(), out: os.Stdout}
	if o.standIn {
		model := newStandIn(s)
		defer model.Close()
		if r.env, err = model.env(s); err != nil {
			return err
		}
	}
	if temp, err := tempDir(); err != nil {
		return err
	} else if temp != "" {
		r.env = append(r.env, "TMPDIR="+temp)
	}
	return errors.Join(r.runAll(ctx, o.limit, o.atOnce), s.writeReport())
}

func (s *suite) writeReport() error {
	all, err := s.records()
	if err != nil {
		return err
	}
	name := filepath.Join(s.dir, "report.md")
	if err := writeFile(name, []byte(s.markdown(all))); err != nil {
		return err
	}
	fmt.Println("The report is in", name)
	return nil
}

// binary is the continua that the agents ask. Without one it builds it.
func binary(ctx context.Context, given, out string) (string, error) {
	if given != "" {
		return filepath.Abs(given)
	}
	bin := filepath.Join(out, "continua")
	said, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "./cmd/continua").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("build continua (start this in the root of the repository): %w: %s", err, strings.TrimSpace(string(said)))
	}
	return bin, nil
}
