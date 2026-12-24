// Package cli is the hale command: the same things the desktop offers, for the
// terminal.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/version"
)

// System is haled.
type System interface {
	Events(ctx context.Context, limit int, before int64) ([]api.Event, error)
	Pending(ctx context.Context) ([]api.Pending, error)
	Execute(ctx context.Context, req api.Request) (api.Answer, error)
	Undo(ctx context.Context, event string) (api.Answer, error)
	Mode(ctx context.Context) (string, error)
	SetMode(ctx context.Context, mode string) (api.Answer, error)
	Cancel(ctx context.Context, event string) error
	Lockdown(ctx context.Context) error
	Follow(ctx context.Context, id string, tell func(api.Event)) (api.Event, error)
}

// Session is hale-session.
type Session interface {
	// State returns what the desktop shows, or an error when nobody is there.
	State(ctx context.Context) (State, error)
	Flow(ctx context.Context, limit int) ([]api.Event, error)
	Undo(ctx context.Context, event string) (api.Answer, error)
	Ask(ctx context.Context, question string, hear func(kind, text string)) error
}

// State is a part of what hale-session shows.
type State struct {
	State, Word, Detail string
	Pending             int
}

// App is one run of the command.
type App struct {
	Out, Err io.Writer
	In       io.Reader
	Lang     string
	Terminal bool // Out is a terminal
	Talks    bool // In is one, so questions can be asked
	Width    int
	Release  string // the text of /etc/os-release
	System   func() (System, error)
	Session  func() (Session, error)
	// NotNow says why a new version shall not be downloaded without being asked
	// for, or nothing when it may be; and whether one may at least look for it.
	NotNow func(context.Context) (why string, look bool)
}

// Exit codes.
const (
	good    = 0
	bad     = 1
	usage   = 2
	stopped = 130
)

type command struct {
	name string
	args string
	what text.T
	run  func(*App, context.Context, []string) error
}

var commands []command

func init() {
	commands = []command{
		{"status", "", text.New("durumu gösterir", "shows how things are"), (*App).status},
		{"ask", "…", text.New("Memo’ya sorar, iş verir", "asks Memo, gives it work"), (*App).ask},
		{"flow", "[N]", text.New("son yapılanları gösterir", "shows what was done lately"), (*App).flow},
		{"undo", "[N]", text.New("bir işi geri alır, yazmazsan sonuncusunu", "takes something back, the last one if you do not say which"), (*App).undo},
		{"mode", "[…]", text.New("Memo’nun yetkisi: locked, hybrid, autonomous", "what Memo may do: locked, hybrid, autonomous"), (*App).mode},
		{"lock", "", text.New("Memo’yu hemen kilitler, süren işleri durdurur", "locks Memo at once and stops what is running"), (*App).lock},
		{"update", "", text.New("sistemin yeni sürümünü indirir", "downloads the new version of the system"), (*App).update},
		{"rollback", "", text.New("sistemin önceki sürümüne döner", "goes back to the previous version of the system"), (*App).rollback},
		{"log", "[N] [--json]", text.New("yapılanların ayrıntılı kaydı", "the detailed record of what was done"), (*App).log},
	}
}

// problem is an error with words for the person.
type problem struct {
	text   text.T
	code   int
	said   string // by the program that failed
	remote bool   // the cause lies outside of this computer
}

func (p *problem) Error() string { return p.text.EN }

func say(tr, en string) error { return &problem{text: text.New(tr, en), code: bad} }

func misused(tr, en string) error { return &problem{text: text.New(tr, en), code: usage} }

// Run does what args say and returns the exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	name := "status"
	if len(args) > 0 {
		name, args = args[0], args[1:]
	}
	switch name {
	case "help", "--help", "-h":
		a.help(a.Out)
		return good
	case "--version", "version":
		fmt.Fprintln(a.Out, "hale", version.Version)
		return good
	case "_undoable": // for the completions of the shell
		return a.finish(ctx, a.undoable(ctx))
	case "_prepare": // for hale-update.timer
		return a.finish(ctx, a.prepare(ctx))
	}
	for _, c := range commands {
		if c.name == name {
			return a.finish(ctx, c.run(a, ctx, args))
		}
	}
	fmt.Fprintln(a.Err, a.in("Böyle bir komut yok: ", "There is no such command: ")+text.Clean(name, 40))
	a.help(a.Err)
	return usage
}

func (a *App) finish(ctx context.Context, err error) int {
	var p *problem
	switch {
	case err == nil:
		return good
	case errors.As(err, &p):
		if !p.text.Empty() {
			fmt.Fprintln(a.Err, p.text.In(a.Lang))
		}
		return p.code
	case ctx.Err() != nil:
		return stopped
	case errors.Is(err, system.ErrAway):
		fmt.Fprintln(a.Err, a.in("Bunu yalnızca bilgisayarın başındaki kişi yapabilir.", "Only somebody who sits at this computer can do that."))
	case errors.Is(err, system.ErrMissing):
		fmt.Fprintln(a.Err, a.in("Hale’nin sistem hizmeti çalışmıyor.", "Hale’s system service is not running."))
	case errors.Is(err, system.ErrUnknown):
		fmt.Fprintln(a.Err, a.in("Böyle bir kayıt yok.", "There is no such entry."))
	default:
		fmt.Fprintln(a.Err, a.in("Olmadı: ", "It did not work: ")+text.Clean(err.Error(), 300))
	}
	return bad
}

func (a *App) help(w io.Writer) {
	fmt.Fprintln(w, a.in("Kullanım: hale [KOMUT]", "Usage: hale [COMMAND]"))
	fmt.Fprintln(w)
	for _, c := range commands {
		fmt.Fprintf(w, "  %-20s %s\n", strings.TrimSpace(c.name+" "+c.args), c.what.In(a.Lang))
	}
}

func (a *App) in(tr, en string) string { return text.New(tr, en).In(a.Lang) }

// Weight is all there is: bold for what matters, dim for what can be skipped.
func (a *App) bold(s string) string { return a.style("1", s) }
func (a *App) dim(s string) string  { return a.style("2", s) }

func (a *App) style(code, s string) string {
	if !a.Terminal || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// ring is the state of something in one character. It never stands alone.
func ring(state string) string {
	switch state {
	case "working", api.StateRunning:
		return "◔"
	case "waiting":
		return "◌"
	case "failed":
		return "×"
	case api.StateRefused, api.StateUndone, "off":
		return "·"
	}
	return "○"
}
