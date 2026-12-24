package session

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/memo"
	"github.com/Hale-Linux/core/internal/notify"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/words"
)

// System is what the session needs of haled.
type System interface {
	Events(ctx context.Context, limit int, before int64) ([]api.Event, error)
	Pending(ctx context.Context) ([]api.Pending, error)
	Undo(ctx context.Context, event string) (api.Answer, error)
	Retry(ctx context.Context, event string) (api.Answer, error)
	Cancel(ctx context.Context, event string) error
	ShowApproval(ctx context.Context) error
	Watch(ctx context.Context, heard func(name string, count uint32)) error
}

// Notices shows messages on the desktop.
type Notices interface {
	Show(ctx context.Context, m notify.Message, chosen func(action, token string)) (uint32, error)
	Close(ctx context.Context, id uint32) error
}

// Parts are what a Live is made of.
type Parts struct {
	Lang    string
	UID     uint32
	Place   Place
	System  System
	Diary   *journal.Journal // what the assistant was asked for
	Looks   *Looks
	Notices Notices
	Out     Listener
	Log     *slog.Logger
	Now     func() time.Time
	Pace    Pace
}

// Pace is how long things take that a person sees.
type Pace struct {
	FailureShows time.Duration // the broken ring, unless something new happens
	NotSeen      time.Duration // until a message appears because nobody looks at the desktop's own view
	SameTopic    time.Duration // a question this soon after an answer belongs to it
	Aftermath    time.Duration // what the assistant reports so soon after an answer is still about it
	Settled      time.Duration // files are often written several times in a row
	AfterLogin   time.Duration // the computer has more important things to do before
	News         time.Duration // between two looks at what haled does, which can change every moment
}

// Normal is the pace for people.
var Normal = Pace{FailureShows: 5 * time.Minute, NotSeen: 1500 * time.Millisecond, SameTopic: 15 * time.Minute,
	Aftermath: time.Second, Settled: time.Second, AfterLogin: 20 * time.Second, News: 5 * time.Second}

// busLimit is for one call to haled or to the desktop.
const busLimit = 10 * time.Second

// Live is the real thing: the assistant, haled and the look of the desktop behind
// one object.
type Live struct {
	Parts
	link  *link
	ctx   context.Context
	view  chan struct{} // something changed that the ring shows
	flow  chan struct{} // the flow changed
	news  chan struct{} // haled did something
	asked chan struct{} // look what waits for approval
	work  sync.WaitGroup

	mu       sync.Mutex
	over     bool // nothing new begins
	model    Model
	activity memo.Activity
	pending  []api.Pending // of this person at haled, newest first
	req      *request      // the last one, running or not
	mood     string
	choice   string
	looked   time.Time // when somebody last read what goes on
	shown    View
	notices  map[string]uint32 // messages about what waits, by its id
}

// NewLive prepares everything. Nothing happens before Run.
func NewLive(ctx context.Context, p Parts) *Live {
	l := &Live{Parts: p, ctx: ctx, view: make(chan struct{}, 1), flow: make(chan struct{}, 1), news: make(chan struct{}, 1), asked: make(chan struct{}, 1), notices: map[string]uint32{}}
	l.link = newLink(p.Place, p.Log, l.heard, func() { poke(l.view) })
	l.model, _ = p.Place.known()
	l.mood, l.choice = p.Looks.Mood()
	return l
}

// Run follows the assistant, haled and the desktop until the context ends.
func (l *Live) Run() {
	var all sync.WaitGroup
	for _, part := range []func(){
		func() { l.link.run(l.ctx) }, l.followSettings, l.followSystem, l.followUpdates, l.followLooks,
		func() { l.announce(l.view, 0, func() { l.Out.ViewChanged(l.View()) }) },
		// haled may report many changes within a moment.
		func() { l.announce(l.flow, 200*time.Millisecond, l.Out.FlowChanged) },
	} {
		all.Go(part)
	}
	all.Wait()
	l.mu.Lock()
	l.over = true
	l.mu.Unlock()
	l.work.Wait() // the assistant hears that nobody waits for it any more
}

// announce passes on that something changed: in order, and once for several
// changes that come together.
func (l *Live) announce(changed <-chan struct{}, rest time.Duration, tell func()) {
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-changed:
			tell()
			l.sleep(rest)
		}
	}
}

func (l *Live) sleep(d time.Duration) {
	select {
	case <-l.ctx.Done():
	case <-time.After(d):
	}
}

// later does something unless the service ends before.
func (l *Live) later(d time.Duration, do func()) {
	time.AfterFunc(d, func() {
		if l.ctx.Err() == nil {
			do()
		}
	})
}

// change edits the state and lets the desktop know.
func (l *Live) change(edit func()) {
	l.mu.Lock()
	edit()
	l.mu.Unlock()
	poke(l.view)
}

func (l *Live) heard(a memo.Activity) { l.change(func() { l.activity = a }) }

// View implements Source.
func (l *Live) View() View {
	answers := l.link.now() != nil
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.Now()
	v := View{Ready: answers, Pending: int32(len(l.pending)), Mood: l.mood, MoodChoice: l.choice, Since: l.shown.Since}
	if there(l.Place.Setup) {
		v.Model = l.model
	}
	v.State, v.Detail = l.state(now, answers)
	if l.req.running() {
		v.Step = int32(len(l.req.steps))
	}
	if v.State != l.shown.State {
		v.Since = now.UnixMilli()
	}
	l.shown = v
	return v
}

// state decides what the ring shows. The caller holds the lock.
func (l *Live) state(now time.Time, answers bool) (state, detail string) {
	r := l.req
	state, doing := does(l.activity)
	busy := state != Idle
	switch installed := there(l.Place.Setup); {
	case r.running() && r.question != nil:
		return Waiting, r.question.title.In(l.Lang)
	case len(l.pending) > 0:
		return Waiting, append(l.mine(), l.pending...)[0].Title.In(l.Lang)
	case r.running():
		return Working, r.detail(l.Lang)
	case answers && busy && (r == nil || !now.Before(r.ended.Add(l.Pace.Aftermath))):
		// What others asked of the assistant, in its window or by a routine.
		return state, doing.In(l.Lang)
	case r != nil && r.state == Failed && now.Before(r.ended.Add(l.Pace.FailureShows)):
		return Failed, text.Clean(r.answer, 300)
	case !installed && !answers:
		return Off, words.NotInstalled.In(l.Lang)
	case !l.model.Configured:
		return Off, words.NotConfigured.In(l.Lang)
	}
	return Idle, words.StartTyping.In(l.Lang)
}

func does(a memo.Activity) (state string, detail text.T) {
	switch a.State {
	case "thinking":
		return Working, words.Thinking
	case "generating":
		return Working, words.Answering
	case "tool", "writing":
		return Working, words.For(a.Tool, a.Action).Doing
	case "speaking":
		return Working, words.Speaking
	case "waiting":
		return Waiting, words.Asks
	}
	return Idle, words.StartTyping
}

// mine is what waits for approval because of the running request, newest first.
// The caller holds the lock.
func (l *Live) mine() []api.Pending {
	if !l.req.running() {
		return nil
	}
	reason := quote(l.req.ask)
	var out []api.Pending
	for _, p := range l.pending {
		if p.Asked.Who == "Memo" && p.Asked.Quote == reason && p.Created >= l.req.began.UnixMilli() {
			out = append(out, p)
		}
	}
	return out
}

// Ask implements Source.
func (l *Live) Ask(ask string) (string, error) {
	ask = strings.TrimSpace(ask)
	switch {
	case ask == "":
		return "", ErrInvalid
	case len(ask) > MaxAsk:
		return "", ErrTooLong
	}
	doing := words.Thinking
	if l.link.now() == nil {
		doing = words.WakingUp
	}
	l.mu.Lock()
	if l.req.running() {
		l.mu.Unlock()
		return "", ErrBusy
	}
	if !l.model.Configured || !there(l.Place.Setup) || l.over {
		l.mu.Unlock()
		return "", ErrNotReady
	}
	ctx, stop := context.WithCancelCause(l.ctx)
	r := &request{id: id.New(), ask: ask, began: l.Now(), state: Working, doing: doing, stop: stop}
	r.pieces.out = func(kind, s string) { l.Out.Answered(r.id, kind, s) }
	if old := l.req; old != nil && old.state == done && r.began.Sub(old.ended) < l.Pace.SameTopic {
		r.chat = old.chat
	}
	l.req = r
	l.work.Go(func() { l.do(ctx, r) })
	l.mu.Unlock()
	poke(l.view)
	return r.id, nil
}

func (l *Live) do(ctx context.Context, r *request) {
	l.keep(r)
	answer, err := l.carry(ctx, r)
	if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	if l.ctx.Err() == nil { // otherwise the diary closes it at the next start
		l.finish(r, answer, err)
	}
	r.stop(nil)
}

// carry brings the request to the assistant and the answer back.
func (l *Live) carry(ctx context.Context, r *request) (string, error) {
	c, err := l.link.reach(ctx)
	if err != nil {
		return "", err
	}
	l.change(func() { r.doing = words.Thinking })
	if r.chat != "" {
		answer, err := c.Send(ctx, r.chat, r.ask, hearing{l, r})
		if refused := (*memo.StatusError)(nil); !errors.As(err, &refused) {
			return answer, err
		}
		l.Log.Info("the last chat cannot go on, a new one begins", "error", err)
	}
	chat, err := c.NewChat(ctx)
	if err != nil {
		return "", err
	}
	l.change(func() { r.chat = chat })
	return c.Send(ctx, chat, r.ask, hearing{l, r})
}

// hearing takes in what the assistant says about a request.
type hearing struct {
	l *Live
	r *request
}

func (h hearing) Text(piece string) {
	first := false
	h.l.mu.Lock()
	first = h.r.answer == ""
	h.r.answer += piece
	h.r.doing = words.Answering
	h.l.mu.Unlock()
	h.r.pieces.add(KindText, piece)
	if first {
		poke(h.l.view)
	}
}

func (h hearing) Thought(piece string) { h.r.pieces.add(KindThinking, piece) }

func (h hearing) Aside() {
	h.l.change(func() { h.r.answer, h.r.doing = "", words.Thinking })
	h.r.pieces.send(KindText, "")
}

func (h hearing) Step(s memo.Step) {
	name, seen := "", false
	h.l.change(func() {
		name, seen = h.r.step(s, h.l.Now(), h.l.Lang)
		h.r.doing = words.Thinking
	})
	if !seen {
		return
	}
	h.r.pieces.send(KindStep, name)
	h.l.mu.Lock()
	question := h.r.question
	h.l.mu.Unlock()
	if s.Ask != "" && question != nil {
		h.l.later(h.l.Pace.NotSeen, func() { h.l.tellQuestion(h.r, question) })
	} else {
		h.l.forget(s.ID)
	}
}

// finish writes down how a request ended and tells the desktop.
func (l *Live) finish(r *request, answer string, err error) {
	kind := KindDone
	l.mu.Lock()
	r.ended, r.question, r.state, l.activity = l.Now(), nil, done, memo.Activity{}
	switch {
	case err == nil:
		if r.answer = strings.TrimSpace(answer); r.answer == "" {
			r.answer = words.Finished.In(l.Lang)
		}
	case errors.Is(err, errStopped):
		kind, r.state, r.answer = KindError, cancelled, why(err, l.Lang)
	default:
		kind, r.state, r.answer = KindError, Failed, why(err, l.Lang)
	}
	said := r.answer
	steps := slices.Clone(r.steps)
	l.mu.Unlock()
	if kind == KindError {
		l.Log.Warn("a request was not answered", "id", r.id, "error", err)
	}
	for _, s := range steps {
		l.forget(s.ID)
	}
	l.keep(r)
	poke(l.view)
	r.pieces.send(kind, said)
	if r.state != cancelled {
		l.later(l.Pace.NotSeen, func() { l.tellEnd(r) })
	}
	l.later(l.Pace.Aftermath, func() { poke(l.view) })
	l.later(l.Pace.FailureShows, func() { poke(l.view) })
}

// keep writes a request into the diary, where the flow finds it.
func (l *Live) keep(r *request) {
	l.mu.Lock()
	e := api.Event{ID: r.id, Time: r.began.UnixMilli(), Actor: api.ActorMemo, UID: l.UID, Tool: api.ToolAsk,
		Title: text.Same(text.Clean(r.ask, 120)), Reason: quote(r.ask), State: api.StateRunning}
	switch r.state {
	case done:
		e.State, e.Detail = api.StateDone, text.Same(gist(r.answer, 200))
	case cancelled:
		// It ended the way the person wanted, and there is nothing to take back.
		e.State, e.Detail = api.StateDone, words.Cancelled
	case Failed:
		e.State, e.Detail = api.StateFailed, text.Same(text.Clean(r.answer, 300))
	}
	rec := journal.Record{Event: e, Request: &api.Request{Tool: api.ToolAsk, Reason: r.ask}}
	l.mu.Unlock()
	if err := l.Diary.Put(rec); err != nil {
		l.Log.Error("the diary of requests cannot be written", "error", err)
	}
	poke(l.flow)
}

// Current implements Source.
func (l *Live) Current() api.Current {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.looked = l.Now()
	return l.req.current(l.Lang, l.mine())
}

// OpenAssistant implements Source.
func (l *Live) OpenAssistant() error { return l.openWindow("") }

// openWindow shows the last request in the window of the assistant.
func (l *Live) openWindow(token string) error {
	l.mu.Lock()
	chat := ""
	if l.req != nil {
		chat = l.req.chat
	}
	l.mu.Unlock()
	if !there(l.Place.Setup) {
		return ErrNotReady
	}
	ctx, cancel := context.WithTimeout(l.ctx, busLimit)
	defer cancel()
	return l.Place.Window(ctx, chat, token)
}

// SetMood implements Source.
func (l *Live) SetMood(choice string) error {
	ctx, cancel := context.WithTimeout(l.ctx, 25*time.Second)
	defer cancel()
	if err := l.Looks.Set(ctx, choice); err != nil {
		return err
	}
	l.readMood()
	return nil
}

func (l *Live) readMood() {
	mood, choice := l.Looks.Mood()
	l.change(func() { l.mood, l.choice = mood, choice })
}

// fail translates what haled's client says.
func fail(err error) error {
	switch {
	case errors.Is(err, system.ErrUnknown):
		return ErrUnknown
	case errors.Is(err, system.ErrInvalid):
		return ErrInvalid
	case errors.Is(err, system.ErrMissing):
		return ErrNotReady
	}
	return err
}
