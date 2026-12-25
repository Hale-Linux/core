package session

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Hale-Linux/core/internal/api"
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
	SetMood(ctx context.Context, mood string) error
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
	State   string // the folder with what this service remembers
	Copies  string // a folder in memory for the pictures of chats
	Design  string // the file with the look that the person made
	Notices Notices
	// Center opens Hale Center on one of its pages. token lets it come to the front.
	Center func(ctx context.Context, page, token string) error
	// Restart restarts the computer, after a last question to the person.
	Restart func(ctx context.Context) error
	Out     Listener
	Log     *slog.Logger
	Now     func() time.Time
	Booted  func() time.Time // when the computer started
	Pace    Pace
}

// Pace is how long things take that a person sees.
type Pace struct {
	FailureShows time.Duration // the broken ring, unless something new happens
	NotSeen      time.Duration // until a message appears because nobody looks at the desktop's own view
	SameTopic    time.Duration // a question this soon after the last one ended goes on in its chat
	Aftermath    time.Duration // what the assistant reports so soon after an answer is still about it
	Settled      time.Duration // files are often written several times in a row
	AfterLogin   time.Duration // the computer has more important things to do before
	News         time.Duration // between two looks at what haled does, which can change every moment
}

// Normal is the pace for people.
var Normal = Pace{FailureShows: 5 * time.Minute, NotSeen: 1500 * time.Millisecond, SameTopic: 2 * time.Minute,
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
	talks chan struct{} // the chats changed
	dress chan struct{} // the desktop looks different
	crew  chan struct{} // look who can answer
	work  sync.WaitGroup
	album *album
	disk  sync.Mutex // for writing down last and circle; comes before mu

	mu       sync.Mutex
	over     bool // nothing new begins
	model    Model
	activity memo.Activity
	pending  []api.Pending // of this person at haled, newest first
	req      *request      // the last one, running or not
	last     talk
	circle   circle
	crewed   uint64 // Activity.Assistants when circle was read
	look     string // JSON, or empty
	mood     string
	choice   string
	looked   time.Time // when somebody last read what goes on
	shown    View
	notices  map[string]uint32 // messages about what waits, by its id or newVersion
}

// NewLive prepares everything. Nothing happens before Run.
func NewLive(ctx context.Context, p Parts) *Live {
	l := &Live{Parts: p, ctx: ctx, view: make(chan struct{}, 1), flow: make(chan struct{}, 1), news: make(chan struct{}, 1), asked: make(chan struct{}, 1), talks: make(chan struct{}, 1), crew: make(chan struct{}, 1), dress: make(chan struct{}, 1),
		album: &album{dir: p.Copies, size: albumSize, log: p.Log}, notices: map[string]uint32{}}
	l.link = newLink(p.Place, p.Log, l.heard, func() { poke(l.view); poke(l.crew) })
	l.model, _ = p.Place.known()
	l.mood, l.choice = p.Looks.Mood()
	l.look = readLook(p.Design)
	l.readCircle()
	l.readTalk()
	l.untilNew()
	return l
}

// Run follows the assistant, haled and the desktop until the context ends.
func (l *Live) Run() {
	var all sync.WaitGroup
	for _, part := range []func(){
		func() { l.link.run(l.ctx) }, l.followSettings, l.followSystem, l.followUpdates, l.followLooks, l.followDesign, l.followTalks, l.followMood, l.followAssistants,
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

func (l *Live) heard(a memo.Activity) {
	ended, news := false, false
	l.change(func() {
		ended = l.activity.State != a.State && (a.State == "idle" || a.State == "")
		l.activity = a
		news, l.crewed = l.crewed != a.Assistants, a.Assistants
	})
	if news {
		poke(l.crew)
	}
	if ended { // perhaps somebody wrote in its window
		poke(l.talks)
	}
}

// View implements Source.
func (l *Live) View() View {
	answers := l.link.now() != nil
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.Now()
	v := View{Ready: answers, Pending: int32(len(l.pending)), Mood: l.mood, MoodChoice: l.choice, Since: l.shown.Since, Look: l.look}
	if there(l.Place.Setup) {
		v.Model = l.model
		if a := l.assistant(l.circle.Main); a.ID != memo.Own {
			// Whether it can really answer shows when it is asked.
			v.Model = Model{Configured: true, Kind: "other", Name: a.Name}
		}
	}
	v.Assistants = l.assistants()
	v.State, v.Detail = l.state(now, answers)
	if l.req.running() {
		v.Step = int32(len(l.req.steps))
	}
	if v.Chat = l.goesOn(); v.Chat != "" {
		v.ChatTitle = l.title(l.last.Title)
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
	case !l.model.Configured && l.circle.Main == memo.Own:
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
		if fromMemo(p) && p.Asked.Quote == reason && p.Created >= l.req.began.UnixMilli() {
			out = append(out, p)
		}
	}
	return out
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
	return l.window(chat, token)
}

func (l *Live) window(chat, token string) error {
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
	poke(l.dress)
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
