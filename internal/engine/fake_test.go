package engine

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/policy"
)

const deniz, ada, child = 1000, 1001, 1002

var (
	memo   = Caller{UID: deniz, Actor: api.ActorMemo, Who: "Memo"}
	person = Caller{UID: deniz, Actor: api.ActorUser, Who: "hale"}
)

// bench is an engine on a computer that does not exist.
type bench struct {
	*Engine
	t     *testing.T
	dir   string
	local string

	mu       sync.Mutex
	units    map[string]*action.Unit
	ports    []string
	zoneName string
	power    string
	changes  []string // what was really done, in order
	gate     chan struct{}
	away     map[uint32]bool
	locked   map[uint32]bool
	shows    int
	events   int
	pendings [][]api.Pending
	modes    []policy.Mode
	boom     bool
}

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{t: t, dir: filepath.Join(t.TempDir(), "state"), local: filepath.Join(t.TempDir(), "policy.json"), zoneName: "public", power: "balanced",
		away: map[uint32]bool{}, locked: map[uint32]bool{}, units: map[string]*action.Unit{
			"bluetooth.service": {ID: "bluetooth.service", Load: "loaded", Active: "active", File: "enabled"},
			"cups.service":      {ID: "cups.service", Load: "loaded", Active: "inactive", File: "disabled"},
			"haled.service":     {ID: "haled.service", Load: "loaded", Active: "active", File: "enabled"},
			"polkit.service":    {ID: "polkit.service", Load: "loaded", Active: "active", File: "static"},
		}}
	for i := range 20 {
		name := string(rune('a'+i)) + ".service"
		b.units[name] = &action.Unit{ID: name, Load: "loaded", Active: "active", File: "enabled"}
	}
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
	w := &action.World{Policy: p, Units: b, Programs: b, Firewall: b, Power: benchPower{b}, People: b, Root: b.t.TempDir(), Now: time.Now, NewID: id.New,
		Subvolume: func(string) bool { return false }}
	log := slog.New(slog.DiscardHandler)
	if testing.Verbose() {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	b.Engine = New(w, j, b, b, log)
	b.Times.Hold = 50 * time.Millisecond
	e := b.Engine
	b.t.Cleanup(func() { e.Close(); j.Close() })
}

func (b *bench) did(what string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.changes = append(b.changes, what)
}

func (b *bench) done() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.changes)
}

func (b *bench) Unit(_ context.Context, name string) (action.Unit, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.boom {
		panic("boom")
	}
	if u := b.units[name]; u != nil {
		return *u, nil
	}
	return action.Unit{ID: name, Load: "not-found"}, nil
}

func (b *bench) Similar(context.Context, string) []string { return nil }

func (b *bench) Change(ctx context.Context, verb, name string) error {
	b.mu.Lock()
	gate := b.gate
	b.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	b.did(verb + " " + name)
	b.mu.Lock()
	defer b.mu.Unlock()
	u := b.units[name]
	switch verb {
	case "stop":
		u.Active = "inactive"
	case "start", "restart":
		u.Active = "active"
	case "enable":
		u.File = "enabled"
	case "disable":
		u.File = "disabled"
	}
	return nil
}

func (b *bench) Run(ctx context.Context, p action.Program) (string, error) {
	if strings.HasSuffix(p.Args[0], "/ss") || strings.HasSuffix(p.Args[0], "/journalctl") {
		return "", nil
	}
	if strings.HasSuffix(p.Args[0], "/systemctl") {
		return "LoadState=not-found\n", nil
	}
	return "", errors.New("not here: " + p.Args[0])
}

func (b *bench) Zone(context.Context) (action.Zone, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return action.Zone{Name: b.zoneName, Ports: slices.Clone(b.ports)}, nil
}

func (b *bench) Port(_ context.Context, zone, port, proto string, open bool) error {
	verb := map[bool]string{true: "open ", false: "close "}[open]
	b.did(verb + port + "/" + proto)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ports = slices.DeleteFunc(b.ports, func(p string) bool { return p == port+"/"+proto })
	if open {
		b.ports = append(b.ports, port+"/"+proto)
	}
	return nil
}

type benchPower struct{ b *bench }

func (p benchPower) Profile(context.Context) (string, []string, error) {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	return p.b.power, []string{"balanced", "power-saver", "performance"}, nil
}

func (p benchPower) SetProfile(_ context.Context, name string) error {
	p.b.did("power " + name)
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	p.b.power = name
	return nil
}

func (b *bench) Person(uid uint32) (action.Person, error) {
	return action.Person{UID: uid, Name: "deniz", Home: "/var/home/deniz"}, nil
}

func (b *bench) Present(_ context.Context, uid uint32) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.away[uid], nil
}

func (b *bench) Locked(_ context.Context, uid uint32) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.locked[uid]
}

func (b *bench) Admin(uid uint32) bool { return uid != child }

func (b *bench) EventsChanged() { b.mu.Lock(); b.events++; b.mu.Unlock() }
func (b *bench) Show()          { b.mu.Lock(); b.shows++; b.mu.Unlock() }

func (b *bench) PendingChanged(p []api.Pending) {
	b.mu.Lock()
	b.pendings = append(b.pendings, p)
	b.mu.Unlock()
}

func (b *bench) ModeChanged(m policy.Mode) { b.mu.Lock(); b.modes = append(b.modes, m); b.mu.Unlock() }

func service(action, unit string) api.Request {
	return api.Request{Tool: "sys_systemd_manage", Action: action, Args: map[string]string{"unit": unit}}
}

// send asks for something until there is a decision, as the assistant does.
func (b *bench) send(by Caller, r api.Request) api.Answer {
	b.t.Helper()
	return b.until(func() (api.Answer, error) { return b.Submit(b.t.Context(), by, r, b.Times.Hold) })
}

func (b *bench) until(ask func() (api.Answer, error)) api.Answer {
	b.t.Helper()
	for range 100 {
		a, err := ask()
		if err != nil {
			b.t.Fatal(err)
		}
		if a.Status != api.StatusRunning {
			return a
		}
	}
	b.t.Fatal("this takes too long")
	return api.Answer{}
}

func (b *bench) mode(by Caller, mode string) api.Answer {
	b.t.Helper()
	return b.until(func() (api.Answer, error) { return b.SetMode(b.t.Context(), by, mode, b.Times.Hold) })
}

func (b *bench) undo(by Caller, event string) api.Answer {
	b.t.Helper()
	return b.until(func() (api.Answer, error) { return b.Undo(b.t.Context(), by, event, b.Times.Hold) })
}

func (b *bench) retry(by Caller, event string) api.Answer {
	b.t.Helper()
	return b.until(func() (api.Answer, error) { return b.Retry(b.t.Context(), by, event, b.Times.Hold) })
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
