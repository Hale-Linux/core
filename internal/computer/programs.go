// Package computer is the real computer behind the actions: its programs, its
// service manager, firewall and power modes, its people and who sits at it.
package computer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/text"
)

const (
	keepOutput = 1 << 20 // of what a program prints; the end of it
	keepErrors = 4 << 10
	longest    = 8 << 10 // of a line that is handed on
)

// Programs runs programs. Those that only look are children of haled and share
// its cage. Everything else becomes a unit of its own: root's in the system,
// a person's in their own service manager, with their rights and nothing more.
type Programs struct {
	People *People
	// Runner is systemd-run, Control systemctl.
	Runner, Control string
	// Bind is the unit all others end with. Empty outside of a real system.
	Bind string
	// Pipes is the folder for the pipes on which programs tell how far they are.
	Pipes string
}

// Run implements action.Programs.
func (r *Programs) Run(ctx context.Context, p action.Program) (string, error) {
	if p.Progress == nil || p.Look || p.As != 0 {
		return r.run(ctx, p, "")
	}
	said, err := listen(filepath.Join(r.Pipes, p.Name+".progress"), p.Progress)
	if err == nil {
		with := p
		with.Args = append(slices.Clone(p.Args), p.ProgressOption, handed)
		out, err := r.run(ctx, with, said.file.Name())
		var exit *action.ExitError
		if heard := said.close(); heard || !errors.As(err, &exit) {
			return out, err
		}
		// It failed without a word about its progress. That may be the reason.
	}
	return r.run(ctx, p, "")
}

// run runs a program once. progress is the pipe it gets as an additional one.
func (r *Programs) run(ctx context.Context, p action.Program, progress string) (string, error) {
	if len(p.Args) == 0 || !strings.HasPrefix(p.Args[0], "/") {
		return "", errors.New("a program needs its full path")
	}
	env := []string{"PATH=/usr/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	var cred *syscall.Credential
	if p.As != 0 {
		who, err := r.People.account(p.As)
		if err != nil {
			return "", err
		}
		run := "/run/user/" + strconv.FormatUint(uint64(p.As), 10)
		env = append(env, "HOME="+who.home, "USER="+who.name, "LOGNAME="+who.name, "SHELL="+who.shell,
			"XDG_RUNTIME_DIR="+run, "DBUS_SESSION_BUS_ADDRESS=unix:path="+run+"/bus")
		cred = &syscall.Credential{Uid: p.As, Gid: who.gid, Groups: who.groups}
	}
	args, unit := p.Args, ""
	if !p.Look {
		unit = "hale-job-" + p.Name + "-" + id.New() + ".service"
		args = r.wrap(ctx, p, unit, progress)
	}
	command := func(ctx context.Context, args ...string) *exec.Cmd {
		c := exec.CommandContext(ctx, args[0], args[1:]...)
		c.Env, c.Dir = env, "/"
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if cred != nil && !r.People.self(p.As) {
			c.SysProcAttr.Credential = cred
		}
		return c
	}
	cmd := command(ctx, args...)
	cmd.WaitDelay = 5 * time.Second
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if unit != "" {
		// Ending systemd-run would leave the unit running: stop that instead.
		cmd.WaitDelay = 20 * time.Second
		cmd.Cancel = func() error {
			late, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			stop := []string{r.Control, "stop", unit}
			if p.As != 0 {
				stop = []string{r.Control, "--user", "stop", unit}
			}
			return command(late, stop...).Run()
		}
	}

	line := p.Line
	if line != nil { // output and errors come at the same time
		var one sync.Mutex
		line = func(s string) { one.Lock(); defer one.Unlock(); p.Line(s) }
	}
	out, errs := &tail{keep: keepOutput, line: line}, &tail{keep: keepErrors, line: line}
	cmd.Stdout, cmd.Stderr = out, io.Writer(errs)
	if p.Merge {
		cmd.Stderr = out
	}
	if p.Input != "" { // systemd-run --pipe hands it on
		cmd.Stdin = strings.NewReader(p.Input)
	}
	err := cmd.Run()
	if ctx.Err() != nil {
		return out.String(), context.Cause(ctx)
	}
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		said := strings.TrimSpace(errs.String())
		if p.Merge {
			said = ""
		} else if said == "" {
			said = strings.TrimSpace(lastPart(out.String(), keepErrors))
		}
		return out.String(), &action.ExitError{Code: exit.ExitCode(), Text: said}
	}
	return out.String(), err
}

// wrap makes the command line that puts a program into a unit of its own.
func (r *Programs) wrap(ctx context.Context, p action.Program, unit, progress string) []string {
	args := []string{r.Runner}
	if p.As != 0 {
		args = append(args, "--user")
	}
	args = append(args, "--quiet", "--wait", "--pipe", "--collect", "--service-type=exec", "--unit="+unit, "--description=Hale: "+p.Name,
		"--expand-environment=no", "--setenv=LANG=C.UTF-8", "--setenv=LC_ALL=C.UTF-8", "--property=TimeoutStopSec=10s")
	if p.As == 0 && r.Bind != "" {
		args = append(args, "--property=BindsTo="+r.Bind, "--property=After="+r.Bind)
	}
	// Even if nobody is left to stop it, it does not run for ever.
	if until, ok := ctx.Deadline(); ok {
		args = append(args, fmt.Sprintf("--property=RuntimeMaxSec=%ds", int(time.Until(until).Seconds())+30))
	}
	if progress != "" {
		args = append(args, "--property=OpenFile="+progress+":progress")
	}
	for _, limit := range p.Limits {
		args = append(args, "--property="+limit)
	}
	return append(append(args, "--"), p.Args...)
}

// tail keeps the end of what is written to it and hands on every line.
type tail struct {
	keep    int
	line    func(string)
	buf     bytes.Buffer
	partial []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf.Write(p)
	if t.buf.Len() > 2*t.keep {
		t.buf.Next(t.buf.Len() - t.keep)
	}
	if t.line == nil {
		return len(p), nil
	}
	rest := p
	for {
		// Progress is often drawn over the same line again and again.
		i := bytes.IndexAny(rest, "\r\n")
		if i < 0 {
			break
		}
		if line := text.Clean(string(append(t.partial, rest[:i]...)), longest); line != "" {
			t.line(line)
		}
		t.partial, rest = t.partial[:0], rest[i+1:]
	}
	if len(t.partial)+len(rest) <= longest {
		t.partial = append(t.partial, rest...)
	}
	return len(p), nil
}

func (t *tail) String() string { return lastPart(t.buf.String(), t.keep) }

func lastPart(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
