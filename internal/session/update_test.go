package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/notify"
	"github.com/Hale-Linux/core/internal/text"
)

// version is what haled notes when it has made a version ready.
func version(id, name, actor string, began time.Time) api.Event {
	return api.Event{ID: id, Time: began.UnixMilli(), Actor: actor, Tool: "sys_package_env", Action: "bootc_upgrade", State: api.StateDone, Undo: api.UndoYes,
		Title: text.New("Sistem güncellemesi hazır", "The system update is ready"), Detail: text.New("Bilgisayarı yeniden başlatınca sürüm "+name+" açılır.", "Version "+name+" starts with the next restart.")}
}

func told(name string) string {
	return "Sistem güncellemesi hazır | Bilgisayarı yeniden başlatınca sürüm " + name + " açılır. | Hale Merkezi’nde aç, Yeniden başlat"
}

// A new version that got ready by itself is told while somebody works, once.
func TestUpdateIsTold(t *testing.T) {
	r := setUp(t)
	r.soon("haled is heard", func() bool { r.haled.mu.Lock(); defer r.haled.mu.Unlock(); return r.haled.hear != nil })
	does := func(e api.Event) { r.haled.does(e); time.Sleep(20 * time.Millisecond) }
	nothing := version("NOTHING", "", api.ActorSystem, time.Now())
	nothing.Undo, nothing.Detail = api.UndoNo, text.New("Sistem güncel, sürüm 45.1.", "The system is up to date, version 45.1.")
	does(nothing)
	does(version("ASKED", "45.1", api.ActorUser, time.Now())) // who asked for it knows
	failed := version("FAILED", "45.2", api.ActorSystem, time.Now())
	failed.State, failed.Undo = api.StateFailed, api.UndoNo
	does(failed)
	if got := r.board.all(); len(got) > 0 {
		t.Errorf("nobody needs to know: %q", got)
	}
	began := time.Now().Add(-time.Hour) // before the login
	loading := version("NEW", "45.2", api.ActorSystem, began)
	loading.State, loading.Undo = api.StateRunning, api.UndoNo
	does(loading)
	for i := range 10 { // it takes a while
		does(api.Event{ID: fmt.Sprint("MEANWHILE", i), Time: time.Now().UnixMilli(), Action: "restart", State: api.StateDone, Undo: api.UndoYes})
	}
	does(version("NEW", "45.2", api.ActorSystem, began))
	want := []string{told("45.2")}
	r.soon("the message", func() bool { return slices.Equal(r.board.all(), want) })
	does(api.Event{ID: "X", Action: "restart", Undo: api.UndoNo})
	if got := r.board.all(); !slices.Equal(got, want) {
		t.Errorf("told again: %q", got)
	}
	does(version("NEWER", "45.3", api.ActorSystem, time.Now()))
	r.soon("only the version after it", func() bool { return slices.Equal(r.board.all(), []string{told("45.3")}) })
}

// One click on the message is enough for the new version. It is Hale Center that
// tells, and the message waits for somebody who is away.
func TestUpdateFromItsMessage(t *testing.T) {
	r := setUp(t)
	r.soon("haled is heard", func() bool { r.haled.mu.Lock(); defer r.haled.mu.Unlock(); return r.haled.hear != nil })
	ready := func(name, actor string) api.Event {
		e := version(name, name, actor, time.Now())
		r.haled.does(e)
		return e
	}
	is := func(what string, want ...string) {
		t.Helper()
		r.soon(what, func() bool { return slices.Equal(r.board.all(), want) })
	}
	first := ready("45.2", api.ActorSystem)
	is("the message", told("45.2"))
	r.board.mu.Lock()
	for _, m := range r.board.messages {
		if m.From != (notify.Sender{Name: "Hale Merkezi", Entry: "org.halelinux.center"}) || !m.Stay {
			t.Errorf("the message is %+v", m)
		}
	}
	r.board.mu.Unlock()
	r.board.choose("restart")
	r.board.choose(notify.Default)
	r.restart = errors.New("no such name")
	r.board.choose("restart")
	if want := []string{"restart", "updates token", "restart", "updates token"}; !slices.Equal(r.center, want) {
		t.Errorf("the choices did %q, want %q", r.center, want)
	}
	first.State, first.Undo = api.StateUndone, api.UndoDone
	r.haled.does(first)
	is("nothing once it is cancelled")
	ready("45.3", api.ActorSystem)
	is("the version after it", told("45.3"))
	ready("45.4", api.ActorUser)
	is("nothing for who fetched a newer one")
	ready("45.5", api.ActorSystem)
	is("the version after that", told("45.5"))
	other := api.Event{ID: "OTHER", Action: "bootc_undo_rollback", State: api.StateRunning, Undo: api.UndoNo}
	r.haled.does(other)
	time.Sleep(20 * time.Millisecond)
	is("the same while nothing is certain", told("45.5"))
	other.State = api.StateDone
	r.haled.does(other)
	is("nothing once another version was chosen")
}

// The desktop may take all the time it gets for its question. Hale Center opens then, too.
func TestUpdateWhenTheDesktopDoesNotAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &board{messages: map[uint32]notify.Message{}, chosen: map[uint32]func(string, string){}}
		opened := errors.New("nobody tried")
		l := &Live{ctx: t.Context(), notices: map[string]uint32{}, Parts: Parts{Notices: b, Log: slog.New(slog.DiscardHandler),
			Restart: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
			Center:  func(ctx context.Context, _, _ string) error { opened = ctx.Err(); return opened }}}
		l.tellVersion(version("NEW", "45.2", api.ActorSystem, time.Now()))
		b.choose("restart")
		if opened != nil {
			t.Errorf("Hale Center does not open: %v", opened)
		}
	})
}

// Whoever logs in after it got ready is told too: once for each version, and not
// when it runs already or somebody cancelled it.
func TestUpdateFromBeforeTheLoginIsTold(t *testing.T) {
	hours := func(ago time.Duration) time.Time { return time.Now().Add(-ago * time.Hour) } // the computer runs for two
	undone := version("UNDONE", "45.2", api.ActorSystem, hours(1))
	undone.State, undone.Undo = api.StateUndone, api.UndoDone
	back := version("BACK", "45.1", api.ActorUser, hours(0))
	back.Action = "bootc_rollback"
	other := api.Event{ID: "OTHER", Time: hours(0).UnixMilli(), Action: "restart", State: api.StateDone, Undo: api.UndoYes}
	login := func(state string, events ...api.Event) *rig {
		return setUp(t, func(r *rig) {
			r.haled.events = events
			if state != "" {
				if err := os.CopyFS(filepath.Join(r.home, "state"), os.DirFS(state)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
	tells := func(r *rig, version string) {
		t.Helper()
		r.soon("the message", func() bool { return slices.Equal(r.board.all(), []string{told(version)}) })
	}
	silent := func(r *rig, why string) {
		t.Helper()
		time.Sleep(100 * time.Millisecond)
		if got := r.board.all(); len(got) > 0 {
			t.Errorf("%s: %q", why, got)
		}
	}
	ready := version("READY", "45.2", api.ActorSystem, hours(1))
	r := login("", slices.Concat(slices.Repeat([]api.Event{other}, 20), []api.Event{ready})...)
	tells(r, "45.2")
	state := filepath.Join(r.home, "state")
	r.soon("it is remembered", func() bool { _, err := os.Stat(filepath.Join(state, "update-told")); return err == nil })
	silent(login(state, ready), "at the next login")
	tells(login(state, version("NEXT", "45.3", api.ActorSystem, hours(1)), ready), "45.3")

	silent(login("", version("RUNS", "45.2", api.ActorSystem, hours(3))), "it runs already")
	silent(login("", undone), "it was cancelled")
	silent(login("", back, ready), "somebody went back")
	silent(login("", version("ASKED", "45.2", api.ActorUser, hours(1))), "somebody asked for it")
}

// busy is a haled that does not answer when it is asked for the first time.
type busy struct {
	*haled
	asked atomic.Int32
}

func (b *busy) Events(ctx context.Context, limit int, before int64) ([]api.Event, error) {
	if b.asked.Add(1) == 1 {
		return nil, errors.New("no answer in time")
	}
	return b.haled.Events(ctx, limit, before)
}

// A computer that has much to do after the login may not answer at once, and then no
// change comes that would make the session look again.
func TestUpdateIsToldWhenTheFirstLookFails(t *testing.T) {
	r := setUp(t, func(r *rig) {
		r.haled.events = []api.Event{version("READY", "45.2", api.ActorSystem, time.Now().Add(-time.Hour))}
		r.system = &busy{haled: r.haled}
	})
	r.soon("the message", func() bool { return slices.Equal(r.board.all(), []string{told("45.2")}) })
}

// The clock can be hours behind until the computer has reached the network, such as
// next to a Windows. What seems to happen later than now was before the start.
func TestUpdateThatRunsIsNotToldWhileTheClockIsWrong(t *testing.T) {
	r := setUp(t, func(r *rig) {
		r.haled.events = []api.Event{version("RUNS", "45.2", api.ActorSystem, time.Now().Add(-time.Hour))}
		r.shift.Store(int64(-5 * time.Hour))
		r.booted = func() time.Time { return r.clock().Add(-time.Minute) }
	})
	time.Sleep(100 * time.Millisecond)
	if got := r.board.all(); len(got) > 0 {
		t.Errorf("it runs already: %q", got)
	}
}

// A message that is there stays, also when somebody sets the clock.
func TestUpdateStaysWhenTheClockIsSet(t *testing.T) {
	r := setUp(t, func(r *rig) { r.booted = func() time.Time { return r.clock().Add(-2 * time.Hour) } })
	r.soon("haled is heard", func() bool { r.haled.mu.Lock(); defer r.haled.mu.Unlock(); return r.haled.hear != nil })
	r.haled.does(version("READY", "45.2", api.ActorSystem, time.Now().Add(-time.Hour)))
	want := []string{told("45.2")}
	r.soon("the message", func() bool { return slices.Equal(r.board.all(), want) })
	for _, by := range []time.Duration{-3 * time.Hour, 6 * time.Hour} {
		r.pass(by)
		r.haled.does(api.Event{ID: by.String(), Action: "restart"})
		time.Sleep(50 * time.Millisecond)
		if got := r.board.all(); !slices.Equal(got, want) {
			t.Errorf("the clock was set by %s: %q", by, got)
		}
	}
}
