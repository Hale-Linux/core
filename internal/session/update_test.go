package session

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/text"
)

// version is what haled notes when it has made a version ready.
func version(id, name, actor string, began time.Time) api.Event {
	return api.Event{ID: id, Time: began.UnixMilli(), Actor: actor, Tool: "sys_package_env", Action: "bootc_upgrade", State: api.StateDone, Undo: api.UndoYes,
		Title: text.New("Sistem güncellemesi hazır", "The system update is ready"), Detail: text.New("Bilgisayarı yeniden başlatınca sürüm "+name+" geçer.", "Version "+name+" starts with the next restart.")}
}

func told(name string) string {
	return "Sistem güncellemesi hazır | Bilgisayarı yeniden başlatınca sürüm " + name + " geçer. | "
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
	r.soon("the version after it", func() bool { return slices.Equal(r.board.all(), []string{told("45.2"), told("45.3")}) })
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
