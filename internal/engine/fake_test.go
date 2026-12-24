package engine

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/worldtest"
)

const deniz, ada, child = worldtest.Deniz, worldtest.Ada, worldtest.Child

var (
	memo   = Caller{UID: deniz, Actor: api.ActorMemo, Asker: api.Asker{Who: "Memo", Known: true}}
	person = Caller{UID: deniz, Actor: api.ActorUser, Asker: api.Asker{Who: "Terminal (hale)", Known: true}, Direct: true}
)

// bench is an engine on a computer that does not exist.
type bench struct {
	*Engine
	*worldtest.Computer
	t     *testing.T
	dir   string
	local string

	mu     sync.Mutex
	shows  int
	screen Questions // what the approval screen has
}

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{t: t, Computer: worldtest.New(), dir: filepath.Join(t.TempDir(), "state"), local: filepath.Join(t.TempDir(), "policy.json")}
	b.start()
	return b
}

// start begins as haled does, also after a crash.
func (b *bench) start() {
	b.t.Helper()
	p, problem, err := policy.Load("../../data/share/policy.json", b.local)
	if err != nil || problem != nil {
		b.t.Fatal(err, problem)
	}
	j, err := journal.Open(b.dir, 1<<20)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := j.Settle(); err != nil {
		b.t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	if testing.Verbose() {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	b.Engine = New(b.World(b.t, p), j, b.Computer, b, log)
	b.Times.Hold = 50 * time.Millisecond
	e := b.Engine
	b.t.Cleanup(func() { e.Close(); j.Close() })
}

func (b *bench) EventsChanged()             {}
func (b *bench) PendingChanged(q Questions) { b.mu.Lock(); b.screen = q; b.mu.Unlock() }
func (b *bench) ModeChanged(policy.Mode)    {}
func (b *bench) Show()                      { b.mu.Lock(); b.shows++; b.mu.Unlock() }

func service(action, unit string) api.Request {
	return api.Request{Tool: "sys_systemd_manage", Action: action, Args: map[string]string{"unit": unit}}
}

// patient waits long enough for everything here on a busy computer. Whoever stops
// waiting earlier gets an event to follow, which not every test wants.
var patient = Wait{Hold: 20 * time.Second, Asked: true}

// send asks for something until there is a decision, as the assistant does.
func (b *bench) send(by Caller, r api.Request) api.Answer {
	b.t.Helper()
	return b.said(b.Submit(b.t.Context(), by, r, patient))
}

// said returns an answer or that the person is asked.
func (b *bench) said(a api.Answer, err error) api.Answer {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
	if a.Status == api.StatusRunning {
		b.t.Fatal("this takes too long")
	}
	return a
}

func (b *bench) mode(by Caller, mode string) api.Answer {
	b.t.Helper()
	return b.said(b.SetMode(b.t.Context(), by, mode, patient))
}

func (b *bench) undo(by Caller, event string) api.Answer {
	b.t.Helper()
	return b.said(b.Undo(b.t.Context(), by, event, patient))
}

func (b *bench) retry(by Caller, event string) api.Answer {
	b.t.Helper()
	again := patient
	again.Fresh = true
	return b.said(b.Retry(b.t.Context(), by, event, again))
}

func (b *bench) onScreen() Questions {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.screen
}

func (b *bench) shown() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.shows
}

// wants asks for something and returns the question that is then on the screen.
func (b *bench) wants(by Caller, r api.Request) api.Pending {
	b.t.Helper()
	a := b.send(by, r)
	if a.Status != api.StatusPending {
		b.t.Fatalf("%s %v: %+v", r.Action, r.Args, a)
	}
	for _, p := range b.Pending(by) {
		if p.ID == a.SnapshotID {
			return p
		}
	}
	b.t.Fatal("the question is not on the list")
	return api.Pending{}
}

func (b *bench) approve(p api.Pending) {
	b.t.Helper()
	if err := b.Approve(b.t.Context(), p.ID, p.Hash, p.Needs); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) event(id string) api.Event {
	b.t.Helper()
	for _, e := range b.Events(Caller{UID: 0}, 500, 0) {
		if e.ID == id {
			return e
		}
	}
	b.t.Fatalf("no event %s", id)
	return api.Event{}
}

func same(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("done: %q, want %q", got, want)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 400 {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("never happened: %s", what)
}
