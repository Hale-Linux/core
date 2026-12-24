package cli

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/bustest"
	"github.com/Hale-Linux/core/internal/session"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/text"
)

// desktop is a session service that says what a test wants.
type desktop struct {
	session.Source
	out *session.Bus

	mu     sync.Mutex
	err    error
	now    api.Current
	play   func(id string)
	called []string
}

func (d *desktop) did(what string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.called = append(d.called, what)
	return d.err
}

func (d *desktop) View() session.View {
	return session.View{State: session.Waiting, Detail: "Bluetooth yeniden\nbaşlatılacak", Pending: 2}
}

func (d *desktop) Ask(ask string) (string, error) {
	if err := d.did("ask " + ask); err != nil {
		return "", err
	}
	if ask == "devam" { // only the word
		return "", nil
	}
	d.set(func() { go d.play("R1") })
	return "R1", nil
}

func (d *desktop) Current() api.Current {
	_ = d.did("current")
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.now
}

func (d *desktop) Cancel(id string) error { return d.did("cancel " + id) }

func (d *desktop) Undo(e string) (api.Answer, error) {
	return api.Answer{Status: api.StatusOK, SnapshotID: "U1"}, d.did("undo " + e)
}

func (d *desktop) Flow(limit int, before int64) ([]api.Event, error) {
	return []api.Event{{ID: "E1", Title: text.New("Bir", "One")}}, d.did("flow")
}

func (d *desktop) set(edit func()) { d.mu.Lock(); defer d.mu.Unlock(); edit() }

// plays sets what happens after somebody has asked.
func (d *desktop) plays(play func(id string)) { d.set(func() { d.play = play }) }

func (d *desktop) calls() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.called, ", ")
}

func onBus(t *testing.T) (*desktop, Desktop) {
	t.Helper()
	bus := bustest.New(t)
	d := &desktop{now: api.Current{Steps: []api.Step{}}}
	d.out = session.NewBus(bus.Connect(), "tr", slog.New(slog.DiscardHandler))
	if err := d.out.Serve(d); err != nil {
		t.Fatal(err)
	}
	return d, Desktop{Conn: bus.Connect(), Look: 50 * time.Millisecond}
}

func TestDesktop(t *testing.T) {
	d, c := onBus(t)
	ctx := t.Context()
	if s, err := c.State(ctx); err != nil || s != (State{State: "waiting", Word: "Onayını bekliyor", Detail: "Bluetooth yeniden başlatılacak", Pending: 2}) {
		t.Errorf("state: %+v, %v", s, err)
	}
	if events, err := c.Flow(ctx, 3); err != nil || len(events) != 1 || events[0].Title.EN != "One" {
		t.Errorf("flow: %+v, %v", events, err)
	}
	if a, err := c.Undo(ctx, "E1"); err != nil || a.SnapshotID != "U1" {
		t.Errorf("undo: %+v, %v", a, err)
	}
	d.plays(func(id string) {
		d.out.Answered("R0", session.KindDone, "of another request")
		d.out.Answered(id, session.KindStep, "Bakıyor")
		d.out.Answered(id, session.KindText, "Bit")
		d.out.Answered(id, session.KindDone, "Bitti.")
		d.out.Answered(id, session.KindDone, "too late")
	})
	var heard []string
	hear := func(kind, piece string) { heard = append(heard, kind+" "+piece) }
	if err := c.Ask(ctx, "soru", hear); err != nil || !slices.Equal(heard, []string{"step Bakıyor", "text Bit", "done Bitti."}) {
		t.Errorf("heard %q, %v", heard, err)
	}
	if got := d.calls(); got != "flow, undo E1, ask soru, current" { // so that no message follows
		t.Errorf("called: %s", got)
	}
	heard = nil
	if err := c.Ask(ctx, "devam", hear); err != nil || !slices.Equal(heard, []string{"onward "}) {
		t.Errorf("the word alone: %q, %v", heard, err)
	}
	d.plays(func(id string) { d.out.Answered(id, session.KindError, "Olmadı, sebebi şu.") })
	if err := c.Ask(ctx, "soru", hear); err == nil || err.(*problem).text.TR != "Olmadı, sebebi şu." {
		t.Errorf("got %v", err)
	}
}

// Signals can get lost, for example when the service is started again.
func TestAnswerNobodyHeard(t *testing.T) {
	d, c := onBus(t)
	d.plays(func(string) {})
	for state, want := range map[string]string{"done": "Bitti.", "failed": "", "cancelled": "", "": ""} {
		d.set(func() { d.now = api.Current{ID: "R1", State: state, Answer: "Bitti.", Steps: []api.Step{}} })
		if state == "" { // it does not know the request any more
			d.set(func() { d.now.ID = "" })
		}
		got := ""
		err := c.Ask(t.Context(), "soru", func(_, piece string) { got = piece })
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q, %v", state, got, err)
		}
	}
}

func TestStopFromTheTerminal(t *testing.T) {
	d, c := onBus(t)
	d.set(func() { d.now = api.Current{ID: "R1", State: "working", Steps: []api.Step{}} })
	ctx, cancel := context.WithCancel(t.Context())
	d.plays(func(string) { time.Sleep(120 * time.Millisecond); cancel() })
	if err := c.Ask(ctx, "soru", func(string, string) {}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if got := d.calls(); !strings.HasSuffix(got, "cancel R1") {
		t.Errorf("called: %s", got)
	}
}

func TestProblemsOfTheDesktop(t *testing.T) {
	d, c := onBus(t)
	for err, want := range map[error]string{session.ErrBusy: "Memo şu an çalışıyor", session.ErrNotReady: "Memo kullanılamıyor", session.ErrInvalid: "İstek boş", session.ErrUnknown: system.ErrUnknown.Error()} {
		d.set(func() { d.err = err })
		got := c.Ask(t.Context(), "soru", func(string, string) {})
		if p := (*problem)(nil); errors.As(got, &p) {
			got = errors.New(p.text.TR)
		}
		if got == nil || !strings.HasPrefix(got.Error(), want) {
			t.Errorf("%v became %v", err, got)
		}
	}
	alone := Desktop{Conn: bustest.New(t).Connect()}
	if _, err := alone.State(t.Context()); !errors.Is(err, system.ErrMissing) {
		t.Errorf("without the service: %v", err)
	}
	if err := alone.Ask(t.Context(), "soru", nil); !errors.Is(err, system.ErrMissing) {
		t.Errorf("without the service: %v", err)
	}
}
