package shim

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
	"github.com/aryanvijaywargia/continua/internal/engine/proc"
)

const (
	// launchedVariable has the same run when Launch set RunIDVariable. So a Launch inside of
	// another one knows that no user chose the run, and starts its own.
	launchedVariable = "CONTINUA_RUN_LAUNCHED"
	// launchWait is how long Launch tries to create or to end its run.
	launchWait = 5 * time.Second
)

// LaunchConfig is how Launch runs.
type LaunchConfig struct {
	// Name is the name of the run. "" is the name of the program.
	Name string
	// Fork is a run to fork, or an armed run that no process has, for which Launch runs the
	// command in place of a new run (#592). The command does not start when there is no such
	// run: it would run live what the fork must replay.
	Fork *uuid.UUID
	// Through is the last step of Fork to replay; nil is all of them.
	Through *int64
	Argv    []string
	// Continua is the server that records the run.
	Continua
	// Stdin, Stdout and Stderr are those of the command. Launch writes to Stderr only when it
	// cannot record the run.
	Stdin, Stdout, Stderr *os.File
}

// ErrRunGiven reports a RunIDVariable that a user set for Launch.
var ErrRunGiven = errors.New(RunIDVariable + " is set. `continua run` starts a new run and cannot continue one: " +
	"unset the variable, or start the command without `continua run` to use that run")

// Launch is `continua run`: it creates a run, runs the command in it, and ends the run with
// the end of the command. It returns the exit code of the command, and 128 plus the number
// of a signal that ended it.
//
// The command is not changed. It has the standard streams of Launch and stays in its process
// group, so the terminal treats both as one job: the command reads the keyboard, and Ctrl-C
// and Ctrl-Z reach it. Launch passes on the signals that only Launch got.
//
// A continua that is not there does not stop the command. Then the run is not recorded, and
// Stderr says so.
//
// The signals stay caught after Launch, so the program must end then.
func Launch(cfg *LaunchConfig) (exitCode int, err error) {
	if id := os.Getenv(RunIDVariable); id != "" && id != os.Getenv(launchedVariable) {
		return 0, ErrRunGiven
	}
	program, err := exec.LookPath(cfg.Argv[0])
	if err != nil {
		return 0, err
	}
	signals := make(chan os.Signal, 16)
	for _, sig := range launchSignals {
		// nohup, for example, ignores SIGHUP for its command and for what the command starts.
		if !signal.Ignored(sig) {
			signal.Notify(signals, sig)
		}
	}
	// Nothing stops this: the process ends after Launch, and a Ctrl-C until then would end it by
	// the signal, so the exit code of the command would be lost.
	l := &launch{cfg: cfg, client: newClient(&cfg.Continua), signals: signals}
	sig, err := l.create()
	if sig != 0 {
		l.end(&commandEnd{signal: sig}, nil)
		return endWith(sig), nil
	}
	if err != nil {
		return 0, err
	}
	cmd := &exec.Cmd{
		Path: program, Args: cfg.Argv, Env: l.environment(), Stdin: cfg.Stdin, Stdout: cfg.Stdout, Stderr: cfg.Stderr,
	}
	// The command can stop itself before it does anything else, so this process listens first.
	changes := make(chan os.Signal, 1)
	for _, sig := range changeSignals {
		signal.Notify(changes, sig)
	}
	defer signal.Stop(changes)
	if err := cmd.Start(); err != nil {
		l.end(nil, err)
		return 0, err
	}
	end := l.follow(cmd, changes)
	l.end(end, nil)
	if end.signal != 0 {
		return endWith(end.signal), nil
	}
	return end.code, nil
}

// launch is one Launch.
type launch struct {
	cfg     *LaunchConfig
	client  *client
	signals chan os.Signal
	// run is nil when continua does not have it.
	run *uuid.UUID
}

// commandEnd is the exit code of a command, or the signal that ended it.
type commandEnd struct {
	code   int
	signal syscall.Signal
}

func (l *launch) printf(format string, args ...any) {
	_, _ = fmt.Fprintf(l.cfg.Stderr, "continua run: "+format+"\n", args...)
}

// create creates the run, or the fork. It returns a signal that ended the wait for it, or 0, and
// for a fork that it could not make, why.
func (l *launch) create() (syscall.Signal, error) {
	ctx, cancel := context.WithTimeout(context.Background(), launchWait)
	defer cancel()
	cwd, err := os.Getwd()
	if err != nil {
		if l.cfg.Fork != nil {
			return 0, fmt.Errorf("fork run %s: the working directory is not known: %w", l.cfg.Fork, err)
		}
		l.printf("this run is not recorded, because its working directory is not known: %v", err)
		return 0, nil
	}
	name := l.cfg.Name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(l.cfg.Argv[0]), ".exe")
	}
	key := uuid.NewString() // a create that is sent again makes one run
	request := &contract.CreateRunRequest{
		Origin: contract.RunOriginGateway, Name: name, RunKey: &key,
		Launch: &contract.RunLaunch{Argv: shownArgs(l.cfg.Argv), Cwd: cwd},
	}
	if self, err := proc.Read(os.Getpid()); err == nil {
		request.Process = &contract.ProcessIdentity{Pid: int64(os.Getpid()), StartTime: self.Start}
	}
	var run contract.Run
	done := make(chan error, 1)
	go func() {
		if l.cfg.Fork != nil {
			done <- l.fork(ctx, request, &run)
			return
		}
		done <- l.send(ctx, true, "/v1/runs", request, &run)
	}()
	for {
		select {
		case err := <-done:
			switch {
			case err == nil:
				l.run = &run.Id
			case l.cfg.Fork != nil:
				return 0, fmt.Errorf("fork run %s: %s", l.cfg.Fork, l.client.cause(err))
			case unreachable(err):
				l.printf("this run is not recorded. %s. Start Continua with `continua serve` to record the next one.", l.client.cause(err))
			default:
				l.printf("this run is not recorded. %s.", l.client.cause(err))
			}
			return 0, nil
		case got := <-l.signals:
			if sig := got.(syscall.Signal); endsCommand(sig) {
				cancel()
				if <-done == nil {
					l.run = &run.Id
				}
				return sig, nil
			}
		}
	}
}

// fork binds the process to the run to fork when it is armed and has no process, as one that
// the console armed, and else forks the run. With --through it only forks: an armed run has a
// replay set of its own, and continua refuses to fork it.
func (l *launch) fork(ctx context.Context, create *contract.CreateRunRequest, run *contract.Run) error {
	path := "/v1/runs/" + l.cfg.Fork.String()
	if create.Process != nil && l.cfg.Through == nil {
		err := l.send(ctx, true, path+"/bind", &contract.BindRunRequest{Process: *create.Process, Launch: create.Launch}, run)
		var answered *apiError
		if !errors.As(err, &answered) || answered.code != "run_not_armed" {
			return err
		}
	}
	var forked contract.ForkRunResponse
	err := l.send(ctx, true, path+"/fork", &contract.ForkRunRequest{
		ThroughSeq: l.cfg.Through, Launch: create.Launch, Process: create.Process,
	}, &forked)
	*run = forked.Run
	return err
}

// send sends a request to continua until it has an answer or ctx ends. With hurried it waits
// for less than a second for a server that is not there: the user waits for the command.
func (l *launch) send(ctx context.Context, hurried bool, path string, body, out any) (err error) {
	for n := 0; ; n++ {
		attempt := l.client.do(ctx, http.MethodPost, path, body, out)
		if err == nil || ctx.Err() == nil {
			err = attempt // and not that the time was over after another error
		}
		if err == nil || !retryable(err) || hurried && n >= 3 && unreachable(err) || !sleep(ctx, retryDelay(n)) {
			return err
		}
	}
}

// environment returns the environment of the command: that of Launch, and the run.
func (l *launch) environment() []string {
	var env []string
	for _, variable := range os.Environ() {
		if name, _, _ := strings.Cut(variable, "="); name != RunIDVariable && name != launchedVariable {
			env = append(env, variable)
		}
	}
	if l.run != nil {
		env = append(env, RunIDVariable+"="+l.run.String(), launchedVariable+"="+l.run.String())
	}
	return env
}

// follow passes signals on until the command ends. changes gets a signal when the command
// stops or ends.
func (l *launch) follow(cmd *exec.Cmd, changes <-chan os.Signal) *commandEnd {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cmd.Wait() // the state has the result
	}()
	// stopped is true from when this process stops with the command until it passes the SIGCONT
	// on. A change that comes in that time is old: the command is still stopped, and this
	// process would stop again and wait for a SIGCONT that does not come (#744).
	stopped := false
	for {
		select {
		case got := <-l.signals:
			if sig := got.(syscall.Signal); !sentToGroup(sig) {
				_ = cmd.Process.Signal(sig) // it fails only when the command has ended
			}
			stopped = stopped && got != continueSignal
		case <-changes:
			if !stopped {
				stopped = stopWith(cmd.Process.Pid)
			}
		case <-done:
			end := &commandEnd{code: cmd.ProcessState.ExitCode()}
			if status := cmd.ProcessState.Sys().(syscall.WaitStatus); status.Signaled() {
				end.signal = status.Signal()
			}
			return end
		}
	}
}

// end ends the run as the command ended. failure is why the command did not start, or nil.
func (l *launch) end(end *commandEnd, failure error) {
	if l.run == nil {
		return
	}
	result := &contract.FinishRunRequest{Status: contract.FinishRunStatusFailed}
	path, body := "/finish", any(result)
	var reason string
	switch {
	case failure != nil:
		reason = "The command did not start: " + failure.Error()
	case end.cancelled():
		path, body = "/cancel", nil
	case end.signal != 0:
		reason = fmt.Sprintf("A signal ended the command: %v.", end.signal)
	case end.code != 0:
		reason = fmt.Sprintf("The command ended with exit code %d.", end.code)
	default:
		result.Status = contract.FinishRunStatusCompleted
	}
	if reason != "" {
		result.Error = &reason
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchWait)
	defer cancel()
	// A user who does not want to wait sends another signal. The one that ended the command can
	// arrive here a moment after that.
	patient := time.Now().Add(500 * time.Millisecond)
	go func() {
		for {
			select {
			case got := <-l.signals:
				if endsCommand(got.(syscall.Signal)) && time.Now().After(patient) {
					cancel()
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	err := l.send(ctx, false, "/v1/runs/"+l.run.String()+path, body, nil)
	var answered *apiError
	if errors.As(err, &answered) && answered.code == "run_ended" {
		return // a user ended it first, for example in the console
	}
	if err != nil {
		l.printf("run %s stays open in Continua: %s", l.run, l.client.cause(err))
	}
}

// cancelled reports whether somebody ended the command with a signal. A shell, and a program
// that catches the signal, report it with the exit code 128 plus its number.
func (e *commandEnd) cancelled() bool {
	return endsCommand(e.signal) || endsCommand(syscall.Signal(e.code-128))
}

// endsCommand reports whether the signal asks a program to end, and not that it crashed.
func endsCommand(sig syscall.Signal) bool {
	switch sig {
	case syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP:
		return true
	default:
		return false
	}
}
