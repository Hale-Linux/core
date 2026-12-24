// Package action has everything Hale can do to a computer on somebody's behalf.
// An action is typed: its name, its arguments, how much it touches, what it says
// to the person, how it checks itself and how it is taken back.
package action

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/words"
)

// Def describes one kind of action.
type Def struct {
	Tool string
	Name string
	Tier policy.Tier // the usual tier; a plan can only make it stricter
	Args []Arg
	// Need lists arguments of which at least one must be given.
	Need []string
	// Internal actions are never accepted from outside. They take back others.
	Internal bool
	// Admin actions change things for everybody on this computer, so that only
	// people who administer it may ask for them. System and critical ones always do.
	Admin bool
	// Lane names a queue: actions in the same lane run one after the other.
	Lane string
	// Asks is set when the person is asked in every mode.
	Asks bool
	// Long is set when the assistant needs a long output whole.
	Long bool
	// Limit is how long it may take; 0 means a minute.
	Limit time.Duration
	// Before says what an action is about while its plan is being made, where that
	// can take longer than somebody wants to look at nothing.
	Before Titles
	Plan   func(context.Context, *World, Call) (*Plan, error)
}

// Arg is one argument of an action.
type Arg struct {
	Name     string
	Required bool
	// Check returns the one way this value is written, or an error for the caller.
	Check func(string) (string, error)
	// Large ones can be longer than a request usually is. They are not written into
	// the journal, so what has one cannot be tried again without the caller.
	Large bool
}

// Call is an action with checked arguments, asked for by a person's session.
type Call struct {
	UID uint32
	// Admin is set when this person administers the computer.
	Admin bool
	Args  map[string]string
	// Event is the event that tells about it, for what ends after a restart.
	Event string
	// Again is set when the same plan is made a second time, right before it is
	// carried out. What was looked up on the network need not be looked up again.
	Again bool
	// Undoes is set when this takes back what the same person asked for before.
	Undoes bool
}

// Titles says what an action is about, at every point of its life.
type Titles struct{ Will, Doing, Done, Failed, Refused text.T }

// Plan is an action worked out for this computer at this moment.
type Plan struct {
	Titles Titles
	Rows   []api.Row
	Undo   api.PendingUndo
	// Tier makes the action stricter than usual.
	Tier policy.Tier
	// Own is set when only the person's own session is touched, not the system.
	Own bool
	// Fresh is set when it takes back something of a moment ago that nothing has
	// been built on since. Only then is something final not worth a question.
	Fresh bool
	// Admin keeps it from people who do not administer the computer.
	Admin bool
	// Refuse says why this may not be done at all.
	Refuse text.T
	// Nothing says that everything is already as it should be.
	Nothing text.T
	// Hold asks the person in every mode, but not for the password.
	Hold bool
	// Less only takes rights away: nobody is ever asked.
	Less bool
	// Always asks the person for the password, whatever the mode is.
	Always bool
	// Do carries it out and checks the result.
	Do func(ctx context.Context, tell Tell) (Result, error)
}

// Tell says how it goes on while something is being done.
type Tell func(News)

// News is what there is to say.
type News struct {
	Detail   text.T
	Progress *api.Progress // nil when nobody knows how far it is
}

// Say tells something in words.
func (t Tell) Say(tr, en string) { t(News{Detail: text.New(tr, en)}) }

// Result is what came out.
type Result struct {
	Output string       // for the assistant
	Detail text.T       // for the person
	Title  Titles       // replaces the titles of the plan where not empty
	Back   *api.Request // takes it back
}

// Problem is an error that knows what to tell the person.
type Problem struct {
	Text   text.T
	Output string // for the assistant: what the program said
	// Again is set when nothing was done because something else came of it than what
	// was shown. The same request is worth another question.
	Again bool
	// Remote is set when the program said that the cause lies outside of this
	// computer: there is no network, or a server does not do its part.
	Remote bool
}

func (p *Problem) Error() string {
	if p.Output == "" {
		return p.Text.EN
	}
	return p.Text.EN + "\n" + p.Output
}

func problem(tr, en, output string) *Problem {
	return &Problem{Text: text.New(tr, en), Output: output}
}

// unknown is what there is to say about an action before its plan is made.
var unknown = Titles{Doing: text.New("Ne yapılacağına bakılıyor", "Finding out what has to be done"), Done: text.New("Yapılacak bir şey yoktu", "There was nothing to do"),
	Failed: text.New("İstenen şey yapılamadı", "What was asked for could not be done"), Refused: text.New("İstenen şey yapılmadı", "What was asked for was not done")}

// TitlesBefore is what there is to say about an action before its plan is made.
func (d *Def) TitlesBefore() Titles {
	if d.Before.Doing.Empty() {
		return unknown
	}
	return d.Before
}

// TierOf is how much a plan touches. A setting on this computer can change the
// usual tier, but nothing makes a protected thing less than critical.
func (d *Def) TierOf(p *policy.Policy, plan *Plan) policy.Tier {
	usual := d.Tier
	if plan.Own && usual == policy.System || plan.Fresh {
		usual = policy.Session
	}
	tier := p.TierOf(d.Tool, d.Name, usual)
	if plan.Tier != "" {
		tier = policy.Max(tier, plan.Tier)
	}
	return tier
}

// ErrBadRequest marks requests that make no sense, as opposed to those refused.
var ErrBadRequest = errors.New("bad request")

func bad(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadRequest, fmt.Sprintf(format, args...))
}

// all is the complete list.
var all = slices.Concat(services, packages, system, snapshots, desktop, design, widgets, permits, graphics, network, control)

var byName = func() map[string]*Def {
	m := make(map[string]*Def, len(all))
	for _, d := range all {
		m[d.Tool+"."+d.Name] = d
	}
	return m
}()

// All returns every action, for tests and for the documentation of the policy.
func All() []*Def { return slices.Clone(all) }

// Resolve finds the action a request means and checks its arguments. inside is
// true for requests that haled made itself, such as those in the journal.
func Resolve(req api.Request, inside bool) (*Def, map[string]string, error) {
	d := byName[req.Tool+"."+req.Action]
	if d == nil || (d.Internal && !inside) {
		return nil, nil, bad("there is no action %q in %q", text.Clean(req.Action, 40), text.Clean(req.Tool, 40))
	}
	given := maps.Clone(req.Args)
	// The assistant's older versions repeat these two among the arguments.
	if v, ok := given["action"]; ok && v != req.Action {
		return nil, nil, bad("args.action contradicts action")
	}
	delete(given, "action")
	if v, ok := given["target_subvol"]; ok && req.TargetSubvol != "" && v != req.TargetSubvol {
		return nil, nil, bad("args.target_subvol contradicts target_subvol")
	}
	if req.TargetSubvol != "" {
		if given == nil {
			given = map[string]string{}
		}
		given["target_subvol"] = req.TargetSubvol
	}
	args := map[string]string{}
	for _, a := range d.Args {
		v := strings.TrimSpace(given[a.Name])
		if v == "" {
			if a.Required {
				return nil, nil, bad("%s needs %q", d.Name, a.Name)
			}
			continue
		}
		checked, err := a.Check(v)
		if err != nil {
			return nil, nil, bad("%s: %v", a.Name, err)
		}
		args[a.Name] = checked
	}
	if len(d.Need) > 0 && !slices.ContainsFunc(d.Need, func(name string) bool { return args[name] != "" }) {
		return nil, nil, bad("%s needs at least one of %s", d.Name, strings.Join(d.Need, ", "))
	}
	known := knownArgs(d.Tool)
	for name := range given {
		if !slices.Contains(known, name) {
			return nil, nil, bad("there is no argument %q", text.Clean(name, 40))
		}
	}
	return d, args, nil
}

// Large reports whether an action that can be asked for takes a large argument.
func Large(tool, name string) bool {
	d := byName[tool+"."+name]
	return d != nil && !d.Internal && slices.ContainsFunc(d.Args, func(a Arg) bool { return a.Large })
}

// Slim returns a request without its large arguments, for the journal.
func (d *Def) Slim(req api.Request) api.Request {
	for _, a := range d.Args {
		if a.Large {
			req.Args = maps.Clone(req.Args)
			delete(req.Args, a.Name)
		}
	}
	return req
}

// knownArgs lists the arguments of all actions of a tool. A model may well send
// the argument of a sister action; that is ignored, anything else is a mistake.
func knownArgs(tool string) []string {
	known := []string{"target_subvol"}
	for _, d := range all {
		if d.Tool == tool {
			for _, a := range d.Args {
				known = append(known, a.Name)
			}
		}
	}
	return known
}

// back makes the request that takes an action back.
func back(tool, name string, args map[string]string) *api.Request {
	return &api.Request{Tool: tool, Action: name, Args: args}
}

// Labels of the rows on the approval screen.
var (
	labelChange  = text.New("Ne değişecek", "What changes")
	labelHappens = text.New("Ne olacak", "What happens")
	labelAlso    = text.New("Bununla birlikte", "Also affected")
	labelCare    = text.New("Dikkat", "Careful")
	labelCommand = text.New("Komut", "Command")
)

func row(label text.T, tr, en string) api.Row { return api.Row{Label: label, Text: text.New(tr, en)} }

var (
	undoYes = api.PendingUndo{Possible: true, Text: text.New("Evet, Akış’tan geri alabilirsin.", "Yes, from the flow.")}
	undoNo  = api.PendingUndo{Text: text.New("Hayır, geri alınamaz.", "No, this cannot be undone.")}
	undoNil = api.PendingUndo{Text: words.NoUndoNeeded}
)
