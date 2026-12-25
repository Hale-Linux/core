package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/memotest"
	"github.com/Hale-Linux/core/internal/notify"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/words"
)

// rig is a session with a pretend assistant, haled and desktop.
type rig struct {
	*Live
	t        *testing.T
	memo     *memotest.Memo
	haled    *haled
	board    *board
	desk     *desk
	home     string
	lang     string // tr unless a test says otherwise
	wake     error  // what waking the assistant ends with
	woken    int
	windows  []string // chat and token of each time the window was opened
	center   []string // page and token of each time Hale Center was opened, or "restart"
	restart  error    // what a restart ends with
	status   func() (Model, error)
	settings string
	out      Listener     // instead of desk
	system   System       // instead of haled
	place    *Place       // instead of memo
	shift    atomic.Int64 // of the clock, in nanoseconds
	booted   func() time.Time
}

const deniz = 1000

// setUp returns a session with an assistant that is installed and set up, and
// asleep.
func setUp(t *testing.T, before ...func(*rig)) *rig {
	t.Helper()
	dir := t.TempDir()
	r := &rig{t: t, home: dir, haled: &haled{}, desk: &desk{}, board: &board{messages: map[uint32]notify.Message{}, chosen: map[uint32]func(string, string){}},
		memo: memotest.NewMemo(t, filepath.Join(dir, "run", "memo", "address")), settings: filepath.Join(dir, ".memo", "config", "config.yaml"),
		status: func() (Model, error) {
			return Model{Configured: true, Kind: "key", Name: "Google Gemini, gemini-3.8-flash"}, nil
		}}
	r.write(r.settings, "x")
	r.write(filepath.Join(dir, "setup"), "x")
	r.write(filepath.Join(dir, "kdeglobals"), "[General]\nColorScheme=HaleGece\n[KDE]\nAutomaticLookAndFeel=true\n")
	for _, do := range before {
		do(r)
	}
	diary, err := journal.Open(filepath.Join(dir, "requests"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var out strings.Builder
	if r.out == nil {
		r.out = r.desk
	}
	if r.system == nil {
		r.system = r.haled
	}
	if r.place == nil {
		r.place = r.pretend()
	}
	if r.booted == nil {
		r.booted = func() time.Time { return time.Now().Add(-2 * time.Hour) }
	}
	r.Live = NewLive(ctx, Parts{
		Lang: orElse(r.lang, "tr"), UID: deniz, Log: slog.New(slog.NewTextHandler(&locked{b: &out}, nil)), Now: r.clock, Out: r.out, System: r.system, Notices: r.board, Diary: diary,
		State: filepath.Join(dir, "state"), Booted: r.booted, Copies: filepath.Join(dir, "pictures"), Design: filepath.Join(dir, "config", "hale", "look.json"),
		Pace: Pace{FailureShows: 400 * time.Millisecond, NotSeen: 60 * time.Millisecond, SameTopic: Normal.SameTopic, Aftermath: 20 * time.Millisecond, Settled: 10 * time.Millisecond, AfterLogin: time.Millisecond, News: time.Millisecond},
		Looks: &Looks{Files: []string{filepath.Join(dir, "kdeglobals")}, Names: names, Now: time.Now, Run: func(_ context.Context, name string, args ...string) error {
			if name == "plasma-apply-lookandfeel" {
				r.write(filepath.Join(dir, "kdeglobals"), "[General]\nColorScheme=HaleGunduz\n[KDE]\nAutomaticLookAndFeel=false\n")
			}
			return nil
		}},
		Place: *r.place,
		Center: func(_ context.Context, page, token string) error {
			r.center = append(r.center, page+" "+token)
			return nil
		},
		Restart: func(context.Context) error {
			r.center = append(r.center, "restart")
			return r.restart
		},
	})
	ended := make(chan struct{})
	go func() { r.Run(); close(ended) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Error("the service does not end")
		}
		r.memo.Sleep(true)
		diary.Close()
		if t.Failed() {
			t.Log(out.String())
		}
	})
	return r
}

// pretend is the place of an assistant that is installed, set up, and asleep.
func (r *rig) pretend() *Place {
	return &Place{Address: filepath.Join(r.home, "run", "memo", "address"), Setup: filepath.Join(r.home, "setup"), Settings: []string{r.settings}, Verdict: filepath.Join(r.home, "state", "memo-status.json"),
		Status: func(context.Context) (Model, error) { return r.status() },
		Wake: func(context.Context) error {
			r.woken++
			time.Sleep(20 * time.Millisecond)
			if r.wake == nil {
				r.memo.Wake()
			}
			return r.wake
		},
		Window: func(_ context.Context, chat, token string) error {
			r.windows = append(r.windows, chat+" "+token)
			return nil
		},
		Prepare: func(_ context.Context, id string) error {
			r.windows = append(r.windows, "assistant "+id)
			return nil
		}}
}

// clock is the time for the session. Tests move it with pass.
func (r *rig) clock() time.Time { return time.Now().Add(time.Duration(r.shift.Load())) }

func (r *rig) pass(d time.Duration) {
	r.shift.Add(int64(d))
	poke(r.Live.view)
}

type locked struct {
	mu sync.Mutex
	b  *strings.Builder
}

func (l *locked) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }

func (r *rig) write(file, content string) {
	r.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file+".new", []byte(content), 0o600), os.Rename(file+".new", file)); err != nil {
		r.t.Fatal(err)
	}
}

// soon waits for something to become true.
func (r *rig) soon(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			r.t.Fatalf("%s: does not happen; the ring shows %+v", what, r.View())
		}
	}
}

// ring waits until the desktop was told a state and the sentence beside it.
func (r *rig) ring(state, detail string) {
	r.t.Helper()
	r.soon(state+", "+detail, func() bool { v := r.desk.view(); return v.State == state && v.Detail == detail })
}

func (r *rig) ask(question string) string {
	r.t.Helper()
	id, err := r.Ask(question)
	if err != nil {
		r.t.Fatal(err)
	}
	return id
}

// end waits for the end of a request.
func (r *rig) end(id string) api.Current {
	r.t.Helper()
	r.soon("the end of the request", func() bool { return r.desk.ended(id) })
	return r.Current()
}

// desk is the desktop: it writes down what it is told.
type desk struct {
	mu    sync.Mutex
	last  View
	views []string
	said  []string // "kind text"
	ends  []string
	flows int
	chats int
}

func (d *desk) ViewChanged(v View) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if v.State != d.last.State || v.Detail != d.last.Detail {
		d.views = append(d.views, v.State+" "+v.Detail)
	}
	d.last = v
}

func (d *desk) Answered(id, kind, s string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.said = append(d.said, kind+" "+s)
	if kind == KindDone || kind == KindError {
		d.ends = append(d.ends, id)
	}
}

func (d *desk) flowChanges() int { d.mu.Lock(); defer d.mu.Unlock(); return d.flows }

func (d *desk) FlowChanged() { d.mu.Lock(); defer d.mu.Unlock(); d.flows++ }

func (d *desk) ChatsChanged() { d.mu.Lock(); defer d.mu.Unlock(); d.chats++ }

func (d *desk) chatChanges() int { d.mu.Lock(); defer d.mu.Unlock(); return d.chats }

func (d *desk) view() View { d.mu.Lock(); defer d.mu.Unlock(); return d.last }

func (d *desk) ended(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Contains(d.ends, id)
}

func (d *desk) showed() []string { d.mu.Lock(); defer d.mu.Unlock(); return slices.Clone(d.views) }

func (d *desk) heard() []string { d.mu.Lock(); defer d.mu.Unlock(); return slices.Clone(d.said) }

// haled pretends to be the system service.
type haled struct {
	mu      sync.Mutex
	hear    func(string, uint32)
	events  []api.Event
	waiting []api.Pending
	calls   []string
	broken  error
	moods   []string
	away    error // what SetMood ends with
}

func (h *haled) Watch(_ context.Context, heard func(string, uint32)) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hear = heard
	return nil
}

func (h *haled) Pending(context.Context) ([]api.Pending, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.waiting), h.broken
}

func (h *haled) Events(_ context.Context, limit int, before int64) ([]api.Event, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []api.Event
	for _, e := range h.events {
		if (before <= 0 || e.Time < before) && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, h.broken
}

func (h *haled) did(call string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, call)
	if strings.HasSuffix(call, " nothing") {
		return system.ErrUnknown
	}
	return nil
}

func (h *haled) Undo(_ context.Context, id string) (api.Answer, error) {
	return api.Answer{Status: api.StatusOK, SnapshotID: id}, h.did("undo " + id)
}

func (h *haled) Retry(_ context.Context, id string) (api.Answer, error) {
	return api.Answer{}, h.did("retry " + id)
}

func (h *haled) Cancel(_ context.Context, id string) error {
	err := h.did("cancel " + id)
	h.settle(id)
	return err
}

func (h *haled) ShowApproval(context.Context) error { return h.did("show") }

func (h *haled) SetMood(_ context.Context, mood string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.moods = append(h.moods, mood)
	return h.away
}

func (h *haled) told() string { h.mu.Lock(); defer h.mu.Unlock(); return strings.Join(h.moods, " ") }

func (h *haled) called() string { h.mu.Lock(); defer h.mu.Unlock(); return strings.Join(h.calls, ", ") }

// does lets something happen that nobody asked for.
func (h *haled) does(e api.Event) {
	h.mu.Lock()
	if i := slices.IndexFunc(h.events, func(old api.Event) bool { return old.ID == e.ID }); i >= 0 {
		h.events[i] = e // it stays where it began
	} else {
		h.events = append([]api.Event{e}, h.events...)
	}
	hear := h.hear
	h.mu.Unlock()
	hear("EventsChanged", 0)
}

// asks puts something before the person. haled does not know a program that begins
// with a tilde.
func (h *haled) asks(id, who, reason string, uid uint32) {
	asker := api.Asker{Who: strings.TrimPrefix(who, "~/"), Known: !strings.HasPrefix(who, "~/")}
	if who, assistant, ok := strings.Cut(asker.Who, "/"); ok {
		asker.Who, asker.Assistant = who, assistant
	}
	if !asker.Known {
		asker.Path = "/home/deniz/" + asker.Who
	}
	h.mu.Lock()
	h.waiting = append([]api.Pending{{ID: id, UID: uid, Created: time.Now().UnixMilli(), Title: text.New("Bluetooth yeniden başlatılacak", "Bluetooth will restart"),
		Rows: []api.Row{{Text: text.New("Hizmet kapanıp yeniden açılır.", "The service restarts.")}, {Text: text.New("Kulaklık kopar.", "Headphones drop.")}},
		Undo: api.PendingUndo{Text: words.NoUndoNeeded}, Asked: api.Asked{Asker: asker, Quote: reason}}}, h.waiting...)
	hear := h.hear
	h.mu.Unlock()
	hear("PendingChanged", 1)
}

func (h *haled) settle(id string) {
	h.mu.Lock()
	h.waiting = slices.DeleteFunc(h.waiting, func(p api.Pending) bool { return p.ID == id })
	hear := h.hear
	h.mu.Unlock()
	if hear != nil {
		hear("PendingChanged", 0)
	}
}

// board is where messages appear.
type board struct {
	mu       sync.Mutex
	next     uint32
	messages map[uint32]notify.Message
	chosen   map[uint32]func(action, token string)
}

func (b *board) Show(_ context.Context, m notify.Message, chosen func(action, token string)) (uint32, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	b.messages[b.next], b.chosen[b.next] = m, chosen
	return b.next, nil
}

func (b *board) Close(_ context.Context, id uint32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.messages, id)
	return nil
}

// all lists the messages that are there as "title | text | actions".
func (b *board) all() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, m := range b.messages {
		var labels []string
		for _, a := range m.Actions {
			labels = append(labels, a.Label)
		}
		out = append(out, fmt.Sprintf("%s | %s | %s", m.Title, m.Text, strings.Join(slices.Compact(labels), ", ")))
	}
	slices.Sort(out)
	return out
}

// choose names an action of the newest message, as the desktop does after a click.
func (b *board) choose(action string) {
	b.mu.Lock()
	do := b.chosen[b.next]
	b.mu.Unlock()
	do(action, "token")
}

// press clicks on the button of the newest message that says so.
func (b *board) press(label string) {
	b.mu.Lock()
	i := slices.IndexFunc(b.messages[b.next].Actions, func(a notify.Action) bool { return a.Label == label })
	key := b.messages[b.next].Actions[i].Key
	b.mu.Unlock()
	b.choose(key)
}
