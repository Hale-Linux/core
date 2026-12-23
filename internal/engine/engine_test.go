package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
)

var (
	restart = service("restart", "bluetooth")
	power   = api.Request{Tool: "sys_kde_control", Action: "power_profile", Args: map[string]string{"profile": "power-saver"}}
)

func TestReadingLeavesNoTrace(t *testing.T) {
	b := newBench(t)
	a := b.send(memo, service("status", "bluetooth"))
	if a.Status != api.StatusOK || a.Ring != 0 || !strings.Contains(a.Output, "state: active") || a.SnapshotID != "" {
		t.Errorf("got %+v", a)
	}
	if got := b.Events(memo, 10, 0); len(got) != 0 {
		t.Errorf("reading is not worth an entry: %+v", got)
	}
}

func TestSessionThingsJustHappen(t *testing.T) {
	b := newBench(t)
	a := b.send(memo, power)
	if a.Status != api.StatusOK || a.Ring != 1 || !a.UndoAvailable {
		t.Fatalf("got %+v", a)
	}
	e := b.event(a.SnapshotID)
	if e.State != api.StateDone || e.Title.TR != "Güç tasarrufu açıldı" || e.Undo != api.UndoYes || e.Actor != api.ActorMemo || e.UID != deniz {
		t.Errorf("got %+v", e)
	}
	// Asking again changes nothing and is not worth another entry.
	if a := b.send(memo, power); a.Status != api.StatusOK || a.SnapshotID != "" {
		t.Errorf("got %+v", a)
	}
	if n := len(b.Events(memo, 10, 0)); n != 1 {
		t.Errorf("%d events", n)
	}
	same(t, b.done(), []string{"power power-saver"})
}

func TestAskApproveUndo(t *testing.T) {
	b := newBench(t)
	r := service("stop", "bluetooth")
	r.Reason = "bluetooth pili bitiriyor"
	p := b.wants(memo, r)
	if p.Title.TR != "Bluetooth durdurulacak" || p.Needs != api.NeedsHold || p.Asked.Who != "Memo" || p.Asked.Quote != r.Reason || !p.Undo.Possible || len(p.Rows) < 2 || len(p.Hash) != 64 {
		t.Errorf("got %+v", p)
	}
	if e := b.event(p.ID); e.State != api.StateWaiting || e.Title.TR != "Bluetooth durdurulacak" {
		t.Errorf("got %+v", e)
	}
	same(t, b.done(), nil)

	b.approve(p)
	a := b.send(memo, r) // the same request again hears the result
	if a.Status != api.StatusOK || a.SnapshotID != p.ID || !a.UndoAvailable || a.Ring != 2 {
		t.Fatalf("got %+v", a)
	}
	e := b.event(p.ID)
	if e.State != api.StateDone || e.Title.TR != "Bluetooth durduruldu" || !strings.HasPrefix(e.Detail.TR, "Onayınla yapıldı.") || e.Undo != api.UndoYes {
		t.Errorf("got %+v", e)
	}

	// Taking it back is a change of the system like any other.
	a, err := b.Undo(t.Context(), person, p.ID, b.Times.Hold)
	if err != nil || a.Status != api.StatusPending {
		t.Fatalf("got %+v, %v", a, err)
	}
	eventually(t, "what a person asks for opens the approval screen", func() bool { return b.shown() > 0 })
	back := b.Pending(person)[0]
	b.approve(back)
	eventually(t, "the event is marked", func() bool { return b.event(p.ID).State == api.StateUndone })
	if e := b.event(p.ID); e.Undo != api.UndoDone {
		t.Errorf("got %+v", e)
	}
	if e := b.event(back.ID); e.State != api.StateDone || e.Title.TR != "Bluetooth başlatıldı" || e.Undo != api.UndoNo || e.Actor != api.ActorUser {
		t.Errorf("got %+v", e)
	}
	if a, err := b.Undo(t.Context(), person, p.ID, b.Times.Hold); err != nil || a.Status != api.StatusDenied {
		t.Errorf("undone twice: %+v, %v", a, err)
	}
	same(t, b.done(), []string{"stop bluetooth.service", "start bluetooth.service"})
}

func TestRefusal(t *testing.T) {
	b := newBench(t)
	p := b.wants(memo, restart)
	if err := b.Refuse(p.ID); err != nil {
		t.Fatal(err)
	}
	if a := b.send(memo, restart); a.Status != api.StatusDenied || a.Reason == "" {
		t.Errorf("got %+v", a)
	}
	if e := b.event(p.ID); e.State != api.StateRefused || e.Title.TR != "Bluetooth yeniden başlatılmadı" || e.Detail.TR != "İzin vermedin, hiçbir şey değişmedi." {
		t.Errorf("got %+v", e)
	}
	// It must not come back at once.
	if a := b.send(memo, restart); a.Status != api.StatusDenied || len(b.Pending(memo)) != 0 {
		t.Errorf("asked again: %+v", a)
	}
	if n := len(b.Events(memo, 10, 0)); n != 1 {
		t.Errorf("%d events, the repetition is not worth one", n)
	}
	// The person may change their mind.
	if a, err := b.Retry(t.Context(), person, p.ID, b.Times.Hold); err != nil || a.Status != api.StatusPending {
		t.Errorf("got %+v, %v", a, err)
	}
	same(t, b.done(), nil)
}

func TestNobodyAnswers(t *testing.T) {
	b := newBench(t)
	b.Times.Expire = 150 * time.Millisecond
	p := b.wants(memo, restart)
	eventually(t, "the question goes away", func() bool { return len(b.Pending(memo)) == 0 })
	if e := b.event(p.ID); e.State != api.StateRefused || e.Detail.TR != "Yanıt gelmedi, hiçbir şey değişmedi." {
		t.Errorf("got %+v", e)
	}
	if err := b.Approve(t.Context(), p.ID, p.Hash, p.Needs); err == nil {
		t.Error("an answer that comes too late must not count")
	}
	same(t, b.done(), nil)
}

func TestModes(t *testing.T) {
	b := newBench(t)
	critical := service("restart", "polkit")
	if p := b.wants(memo, critical); p.Needs != api.NeedsPassword {
		t.Errorf("a protected service needs the password: %+v", p)
	}
	// Down at once, by anyone who sits here.
	a, err := b.SetMode(t.Context(), memo, "locked", b.Times.Hold)
	if err != nil || a.Status != api.StatusOK || b.Mode() != policy.Locked {
		t.Fatalf("got %+v, %v", a, err)
	}
	if len(b.Pending(memo)) != 0 {
		t.Error("locking must withdraw what waits")
	}
	if a := b.send(memo, restart); a.Status != api.StatusDenied || a.Reason != modeLocked.EN {
		t.Errorf("got %+v", a)
	}
	if p := b.wants(memo, power); p.Needs != api.NeedsHold {
		t.Errorf("got %+v", p)
	}
	if a := b.send(memo, service("status", "bluetooth")); a.Status != api.StatusOK {
		t.Errorf("looking is always allowed: %+v", a)
	}
	// Up only with the password.
	a, err = b.SetMode(t.Context(), memo, "autonomous", b.Times.Hold)
	if err != nil || a.Status != api.StatusPending || b.Mode() != policy.Locked {
		t.Fatalf("got %+v, %v", a, err)
	}
	var up api.Pending
	for _, p := range b.Pending(memo) {
		if p.ID == a.SnapshotID {
			up = p
		}
	}
	if up.Needs != api.NeedsPassword || b.Approve(t.Context(), up.ID, up.Hash, api.NeedsHold) == nil {
		t.Errorf("raising the mode must need the password: %+v", up)
	}
	b.approve(up)
	eventually(t, "the mode is raised", func() bool { return b.Mode() == policy.Autonomous })
	if a := b.send(memo, restart); a.Status != api.StatusOK {
		t.Errorf("got %+v", a)
	}
	if a := b.send(memo, critical); a.Status != api.StatusDenied {
		t.Errorf("the refusal of the lock was not heard yet: %+v", a)
	}
	if p := b.wants(memo, critical); p.Needs != api.NeedsPassword {
		t.Errorf("what is critical is always asked about: %+v", p)
	}
	b.start()
	if b.Mode() != policy.Autonomous {
		t.Error("the mode must survive a restart")
	}
}

func TestLockdownStopsEverything(t *testing.T) {
	b := newBench(t)
	b.gate = make(chan struct{})
	running := b.wants(memo, restart)
	b.approve(running)
	eventually(t, "it runs", func() bool { return b.event(running.ID).State == api.StateRunning })
	waiting := b.wants(memo, service("stop", "cups"[:0]+"a"))
	if err := b.Lockdown(t.Context(), person); err != nil {
		t.Fatal(err)
	}
	eventually(t, "nothing is left", func() bool { return b.event(running.ID).State == api.StateFailed })
	if e := b.event(running.ID); e.Detail.TR != "Yardımcı kilitlenince durduruldu." {
		t.Errorf("got %+v", e)
	}
	if e := b.event(waiting.ID); e.State != api.StateRefused {
		t.Errorf("got %+v", e)
	}
	if b.Mode() != policy.Locked {
		t.Error("not locked")
	}
	same(t, b.done(), nil)
}

func TestCancel(t *testing.T) {
	b := newBench(t)
	b.gate = make(chan struct{})
	p := b.wants(memo, restart)
	if err := b.Cancel(Caller{UID: ada}, p.ID); err == nil {
		t.Error("somebody else must not cancel it")
	}
	if err := b.Cancel(person, p.ID); err != nil {
		t.Fatal(err)
	}
	if e := b.event(p.ID); e.State != api.StateRefused {
		t.Errorf("got %+v", e)
	}
	p = b.wants(memo, service("stop", "a"))
	b.approve(p)
	eventually(t, "it runs", func() bool { return b.event(p.ID).State == api.StateRunning })
	if err := b.Cancel(person, p.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it stops", func() bool { return b.event(p.ID).State == api.StateFailed })
	if err := b.Cancel(person, p.ID); err == nil {
		t.Error("there is nothing left to cancel")
	}
	same(t, b.done(), nil)
}

// A crash in the middle: what ran has failed, what waited is gone.
func TestCrash(t *testing.T) {
	b := newBench(t)
	b.gate = make(chan struct{})
	running := b.wants(memo, restart)
	b.approve(running)
	eventually(t, "it runs", func() bool { return b.event(running.ID).State == api.StateRunning })
	waiting := b.wants(memo, service("stop", "a"))

	old := b.Engine
	b.start() // a new process with the same files; the old one never came to its end
	if e := b.event(running.ID); e.State != api.StateFailed || !strings.HasPrefix(e.Detail.TR, "Yarıda kaldı") {
		t.Errorf("got %+v", e)
	}
	if e := b.event(waiting.ID); e.State != api.StateRefused {
		t.Errorf("got %+v", e)
	}
	if err := b.Approve(t.Context(), waiting.ID, waiting.Hash, waiting.Needs); err == nil {
		t.Error("an approval from before the crash must not count")
	}
	old.Close()
}

func TestWhatFailsSaysSo(t *testing.T) {
	b := newBench(t)
	a := b.send(memo, service("restart", "bluetoothd"))
	if a.Status != api.StatusFailed || !strings.Contains(a.Output, "does not exist") || len(b.Events(memo, 10, 0)) != 0 {
		t.Errorf("got %+v", a)
	}
	b.boom = true
	if a := b.send(memo, restart); a.Status != api.StatusFailed {
		t.Errorf("a crash inside an action must not take the service down: %+v", a)
	}
	b.mu.Lock()
	b.boom = false
	b.mu.Unlock()
	if a := b.send(memo, service("status", "bluetooth")); a.Status != api.StatusOK {
		t.Errorf("got %+v", a)
	}
}

// The assistant gives up waiting, the result is there when it asks again, once.
func TestResultWaitsForWhoAsksAgain(t *testing.T) {
	b := newBench(t)
	b.gate = make(chan struct{})
	p := b.wants(memo, restart)
	b.approve(p)
	eventually(t, "it runs", func() bool { return b.event(p.ID).State == api.StateRunning })
	if a, _ := b.Submit(t.Context(), memo, restart, b.Times.Hold); a.Status != api.StatusRunning || a.SnapshotID != p.ID {
		t.Errorf("got %+v", a)
	}
	close(b.gate)
	eventually(t, "it is done", func() bool { return b.event(p.ID).State == api.StateDone })
	if !b.Busy() {
		t.Error("the service must stay for the result")
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.Submit(gone, memo, restart, time.Second); err != nil {
		t.Fatal(err)
	}
	if a := b.send(memo, restart); a.Status != api.StatusOK || a.SnapshotID != p.ID {
		t.Errorf("a caller that had gone must not use up the result: %+v", a)
	}
	if b.Busy() {
		t.Error("nothing is left to do")
	}
	if p2 := b.wants(memo, restart); p2.ID == p.ID {
		t.Error("the next request is a new one")
	}
	same(t, b.done(), []string{"restart bluetooth.service"})
}

func TestRootIsNotAsked(t *testing.T) {
	b := newBench(t)
	root := Caller{UID: 0, Actor: api.ActorSystem}
	a := b.send(root, restart)
	if a.Status != api.StatusOK {
		t.Fatalf("got %+v", a)
	}
	if events := b.Events(memo, 10, 0); len(events) != 1 || events[0].Actor != api.ActorSystem {
		t.Errorf("everybody may see what the computer did by itself: %+v", events)
	}
}
