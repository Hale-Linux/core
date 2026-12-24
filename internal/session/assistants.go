package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/atomicfile"
	"github.com/Hale-Linux/core/internal/memo"
	"github.com/Hale-Linux/core/internal/text"
)

// circle is who can answer: Memo, and the others that it runs. It outlives the
// service, so that the desktop can show it while Memo sleeps.
type circle struct {
	Main   string           `json:"main"`
	Others []memo.Assistant `json:"others"`
	// Own is what Memo says about itself. Empty means that it did not say anything.
	Own memo.Assistant `json:"own"`
}

// through returns the assistant that Memo itself thinks with, or empty. Memo calls
// itself "Memo (Claude)" then, and its chats those of Claude.
func (c circle) through() string {
	for _, a := range c.Others {
		if c.Own.Name == "Memo ("+a.Name+")" {
			return a.ID
		}
	}
	return ""
}

// same tells whether two assistants are one and the same to whoever writes to them.
func (c circle) same(a, b string) bool {
	who := func(id string) string {
		if t := c.through(); id == memo.Own && t != "" {
			return t
		}
		return id
	}
	return who(a) == who(b)
}

// own takes out of a list what Memo says about itself.
func own(all []memo.Assistant) memo.Assistant {
	i := slices.IndexFunc(all, func(a memo.Assistant) bool { return a.ID == memo.Own })
	if i < 0 {
		return memo.Assistant{}
	}
	return memo.Assistant{ID: memo.Own, Name: text.Clean(all[i].Name, nameLength), State: all[i].State}
}

const (
	maxOthers  = 20
	nameLength = 40
)

// assistantID goes into the arguments of a program.
var assistantID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// unusable means that an assistant cannot be asked. Its name is for people, and so
// is what Memo has said about it, if anything.
type unusable struct{ name, state, said string }

// away is the state of one that Memo does not offer on this computer.
const away = "away"

func (e *unusable) Error() string { return fmt.Sprintf("%s cannot be asked: %s", e.name, e.state) }

func (e *unusable) Unwrap() error { return ErrNotReady }

func (l *Live) circleFile() string { return filepath.Join(l.State, "assistants.json") }

func (l *Live) readCircle() {
	l.circle.Main = memo.Own
	raw, err := os.ReadFile(l.circleFile())
	var c circle
	if err != nil || json.Unmarshal(raw, &c) != nil {
		return
	}
	l.circle.Others, l.circle.Own = others(c.Others), own([]memo.Assistant{c.Own})
	if l.assistant(c.Main) != nil {
		l.circle.Main = c.Main
	}
}

func (l *Live) keepCircle() {
	l.disk.Lock()
	defer l.disk.Unlock()
	l.mu.Lock()
	raw, err := json.Marshal(l.circle)
	l.mu.Unlock()
	if err == nil {
		err = os.MkdirAll(l.State, 0o700)
	}
	if err == nil {
		err = atomicfile.Write(l.circleFile(), raw, 0o600)
	}
	if err != nil {
		l.Log.Warn("the choice of the assistant is only remembered until the end of this session", "error", err)
	}
}

// others takes out what makes no sense.
func others(all []memo.Assistant) []memo.Assistant {
	var out []memo.Assistant
	for _, a := range all {
		if a.ID == memo.Own || !assistantID.MatchString(a.ID) || len(out) == maxOthers ||
			slices.ContainsFunc(out, func(b memo.Assistant) bool { return b.ID == a.ID }) {
			continue
		}
		if a.Name = text.Clean(a.Name, nameLength); a.Name == "" {
			a.Name = a.ID
		}
		if a.State != api.AssistantReady && a.State != api.AssistantSignIn {
			a.State = api.AssistantMissing
		}
		out = append(out, a)
	}
	return out
}

// assistant returns one of those who can answer, or nil. The caller holds the lock.
func (l *Live) assistant(id string) *memo.Assistant {
	if id == memo.Own {
		a := &memo.Assistant{ID: memo.Own, Name: "Memo", State: api.AssistantReady}
		switch {
		case !there(l.Place.Setup):
			a.State = api.AssistantMissing
		case !l.model.Configured || l.circle.Own.State == api.AssistantSignIn:
			a.State = api.AssistantSignIn
		}
		if l.circle.Own.Name != "" {
			a.Name = l.circle.Own.Name
		}
		return a
	}
	if i := slices.IndexFunc(l.circle.Others, func(a memo.Assistant) bool { return a.ID == id }); i >= 0 {
		a := l.circle.Others[i]
		return &a
	}
	return nil
}

// assistants is the list for the desktop. The caller holds the lock.
func (l *Live) assistants() []api.Assistant {
	all := []api.Assistant{}
	for _, a := range append([]memo.Assistant{*l.assistant(memo.Own)}, l.circle.Others...) {
		all = append(all, api.Assistant{ID: a.ID, Name: a.Name, State: a.State, Main: a.ID == l.circle.Main})
	}
	return all
}

// meet reads who can answer.
func (l *Live) meet(ctx context.Context, c *memo.Client) error {
	all, err := c.Assistants(ctx)
	if err != nil {
		return err
	}
	self := own(all)
	all = others(all)
	l.mu.Lock()
	// The choice of the person stays, also when it is not there any more: nobody else
	// takes its place on their own.
	if main := l.assistant(l.circle.Main); main.ID != memo.Own && !slices.ContainsFunc(all, func(a memo.Assistant) bool { return a.ID == main.ID }) {
		main.State, main.Away = api.AssistantMissing, true
		all = append(all, *main)
	}
	same := slices.Equal(all, l.circle.Others) && self == l.circle.Own
	l.circle.Others, l.circle.Own = all, self
	l.mu.Unlock()
	if !same {
		l.keepCircle()
		poke(l.view)
	}
	return nil
}

// followAssistants keeps the list fresh while Memo runs. It asks when Memo came or
// says that something is different, and does not start it for that.
func (l *Live) followAssistants() {
	l.announce(l.crew, l.Pace.Settled, func() {
		if c := l.link.now(); c != nil {
			if err := l.meet(l.ctx, c); err != nil && l.ctx.Err() == nil {
				l.Log.Warn("the other assistants cannot be read", "error", err)
			}
		}
	})
}

// mayAnswer makes sure at the last moment that the assistant of a request can be
// used, and finds out who that is in a chat that was chosen.
func (l *Live) mayAnswer(ctx context.Context, c *memo.Client, r *request) error {
	if r.assistant == "" {
		all, err := c.Chats(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all, func(c memo.Chat) bool { return c.ID == r.chat })
		if i < 0 {
			return memo.ErrNoChat
		}
		l.change(func() { r.assistant = all[i].Assistant })
	}
	if r.assistant != memo.Own {
		if err := l.meet(ctx, c); err != nil {
			return err
		}
	}
	if r.assistant == memo.Own { // says itself what it lacks, before it asks anybody
		l.change(func() { r.name = "Memo" })
		return nil
	}
	l.mu.Lock()
	a := l.assistant(r.assistant)
	l.mu.Unlock()
	switch {
	case a == nil:
		return &unusable{name: r.assistant, state: away}
	case a.Away:
		return &unusable{name: a.Name, state: away}
	case a.State != api.AssistantReady:
		return &unusable{name: a.Name, state: a.State}
	}
	l.change(func() { r.name = a.Name })
	return nil
}

// turnedAway puts a name to what Memo says when an assistant stopped being usable
// in between.
func (l *Live) turnedAway(r *request, err error) error {
	if !errors.Is(err, memo.ErrAssistant) {
		return err
	}
	poke(l.crew)
	l.mu.Lock()
	defer l.mu.Unlock()
	no := &unusable{name: r.name, state: api.AssistantSignIn, said: sentence(memo.Sentence(err))}
	if a := l.assistant(r.assistant); a != nil && a.State == api.AssistantMissing {
		no.state = a.State
	}
	return errors.Join(no, err)
}

// SetAssistant implements Source.
func (l *Live) SetAssistant(id string) error {
	find := func() *memo.Assistant {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.assistant(id)
	}
	a := find()
	if a == nil {
		return ErrUnknown
	}
	// Memo knows better than what was written down, but is only woken up for a no.
	if c := l.link.now(); c != nil || a.State != api.AssistantReady {
		ctx, cancel := context.WithTimeout(l.ctx, chatLimit)
		defer cancel()
		c, err := l.awake(ctx)
		if err == nil {
			err = l.meet(ctx, c)
		}
		if err != nil {
			return errors.Join(ErrNotReady, err)
		}
		if a = find(); a == nil {
			return ErrUnknown
		}
	}
	if a.State != api.AssistantReady {
		return &unusable{name: a.Name, state: a.State}
	}
	l.change(func() { l.circle.Main = id })
	l.keepCircle()
	l.talked(func(t *talk) { t.Kept = t.Kept && l.circle.same(t.Assistant, id) })
	poke(l.talks) // another chat is the current one, or none
	return nil
}

// PrepareAssistant implements Source.
func (l *Live) PrepareAssistant(id string) error {
	l.mu.Lock()
	a := l.assistant(id)
	l.mu.Unlock()
	switch {
	case a == nil:
		return ErrUnknown
	case id == memo.Own:
		return l.window("", "")
	case !there(l.Place.Setup):
		return ErrNotReady
	}
	ctx, cancel := context.WithTimeout(l.ctx, busLimit)
	defer cancel()
	return l.Place.Prepare(ctx, id)
}
