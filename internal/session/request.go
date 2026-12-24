package session

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/memo"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/words"
)

// States of a request that has ended, besides Failed.
const (
	done      = "done"
	cancelled = "cancelled"
)

// request is one thing a person asked for, from the question to the answer.
type request struct {
	id, ask   string
	chat      string
	only      bool     // in no other chat
	assistant string   // who answers; empty until that is known
	name      string   // of that one, for people
	paths     []string // of its pictures
	files     attached
	began     time.Time
	ended     time.Time
	state     string // Working until it ends
	doing     text.T // when no step runs
	answer    string
	steps     []memo.Step
	question  *question
	stop      func(cause error)
	over      chan struct{} // closed when nothing happens any more
	pieces    pieces
}

// question is something the assistant itself wants to know.
type question struct {
	id, step     string
	title, about text.T
	clear        bool // everything is there that a person has to know
	asked        time.Time
}

func (r *request) running() bool { return r != nil && r.state == Working }

// step takes in what is new about a step and tells whether somebody can see it.
func (r *request) step(s memo.Step, now time.Time, lang string) (name string, seen bool) {
	i := slices.IndexFunc(r.steps, func(old memo.Step) bool { return old.ID == s.ID })
	before := api.Step{}
	if i < 0 {
		r.steps = append(r.steps, s)
	} else {
		before = shown(r.steps[i], lang)
		r.steps[i] = s
	}
	hadQuestion := r.question != nil && r.question.step == s.ID
	switch {
	case s.Ask != "":
		title, about, clear := words.Question(s.Tool, s.Action, s.Args)
		title = words.By(title, r.name)
		r.question = &question{id: s.Ask, step: s.ID, title: title, about: about, clear: clear, asked: now}
	case hadQuestion:
		r.question = nil
	}
	after := shown(s, lang)
	return after.Name, after != before || hadQuestion != (s.Ask != "")
}

// shown is a step in words.
func shown(s memo.Step, lang string) api.Step {
	ph := words.Step(s.Tool, s.Action, s.Args)
	found := text.Clean(s.Found, 300)
	or := func(t text.T) string {
		if found != "" {
			return found
		}
		return t.In(lang)
	}
	switch s.State {
	case memo.StepDone:
		return api.Step{Name: ph.Did.In(lang), Found: found, State: done}
	case memo.StepFailed:
		return api.Step{Name: ph.Doing.In(lang), Found: or(words.Failed), State: Failed}
	case memo.StepRefused:
		return api.Step{Name: ph.Doing.In(lang), Found: or(words.NotAllowed), State: Failed}
	}
	return api.Step{Name: ph.Doing.In(lang), Found: found, State: Working}
}

// ended is a step of a request that is over. The system goes on with what is not
// finished.
func ended(s api.Step, lang string) api.Step {
	if s.State == Working {
		s.State, s.Found = done, words.GoesOn.In(lang)
	}
	return s
}

// current is the request as contract 4 has it. waiting is what haled wants to
// have approved for it, if anything.
func (r *request) current(lang string, waiting []api.Pending) api.Current {
	c := api.Current{Steps: []api.Step{}}
	if r == nil {
		return c
	}
	c.ID, c.Chat, c.Assistant, c.Ask, c.State, c.Answer = r.id, r.chat, r.assistant, r.ask, r.state, r.answer
	for _, s := range r.steps {
		one := shown(s, lang)
		if !r.running() {
			one = ended(one, lang)
		}
		c.Steps = append(c.Steps, one)
	}
	switch {
	case !r.running():
	case r.question != nil:
		c.State = Waiting
		c.Pending = &api.Waiting{ID: r.question.id, Title: r.question.title.In(lang), Text: r.question.about.In(lang), Where: api.WhereHere}
	case len(waiting) > 0:
		p := waiting[0]
		c.State = Waiting
		c.Pending = &api.Waiting{ID: p.ID, Title: p.Title.In(lang), Text: explain(p, lang), Where: api.WhereApproval}
	}
	return c
}

// explain says in a few sentences what the approval screen says in rows.
func explain(p api.Pending, lang string) string {
	var all []string
	for _, row := range p.Rows {
		if s := strings.TrimSpace(row.Text.In(lang)); s != "" && !slices.Contains(all, s) {
			all = append(all, s)
		}
	}
	if s := words.CanUndo(p.Undo.Possible, p.Undo.Text); !s.Empty() {
		all = append(all, s.In(lang))
	}
	return strings.Join(all, " ")
}

// detail is the short sentence beside the ring while the request runs.
func (r *request) detail(lang string) string {
	for _, s := range slices.Backward(r.steps) {
		if s.State == memo.StepWorking || s.State == memo.StepWaiting {
			return shown(s, lang).Name
		}
	}
	return r.doing.In(lang)
}

// portion is how long pieces of text are gathered. An answer that grows ten times
// a second looks fluent and wakes nobody up for every word.
const portion = 80 * time.Millisecond

// pieces passes on what is said about a request, in order, and gathers text on
// the way.
type pieces struct {
	out func(kind, text string)

	mu   sync.Mutex
	kind string
	held strings.Builder
	soon *time.Timer
}

// add passes on a piece of text a little later, together with what follows.
func (p *pieces) add(kind, s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.kind != kind {
		p.flush()
		p.kind = kind
	}
	p.held.WriteString(s)
	if p.soon == nil {
		p.soon = time.AfterFunc(portion, func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.flush()
		})
	}
}

// send passes on what cannot wait, after everything that came before.
func (p *pieces) send(kind, s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.flush()
	p.out(kind, s)
}

// flush needs the lock.
func (p *pieces) flush() {
	if p.soon != nil {
		p.soon.Stop()
		p.soon = nil
	}
	if p.held.Len() > 0 {
		p.out(p.kind, p.held.String())
		p.held.Reset()
	}
}
