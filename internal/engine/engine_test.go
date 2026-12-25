package engine

import (
	"context"
	"os"
	"path/filepath"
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
	same(t, b.Done(), []string{"power power-saver"})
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
	same(t, b.Done(), nil)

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
	if a = b.undo(person, p.ID); a.Status != api.StatusPending {
		t.Fatalf("got %+v", a)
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
	if a := b.undo(person, p.ID); a.Status != api.StatusOK || a.SnapshotID != back.ID {
		t.Errorf("whoever asks again hears how it went: %+v", a)
	}
	if a := b.undo(person, p.ID); a.Status != api.StatusDenied {
		t.Errorf("undone twice: %+v", a)
	}
	same(t, b.Done(), []string{"stop bluetooth.service", "start bluetooth.service"})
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
	// Programs can use the terminal and the desktop as well, so for these it is no
	// different, and the approval screen does not come up either.
	before := b.shown()
	if a := b.retry(person, p.ID); a.Status != api.StatusDenied || a.Text.TR != "Az önce izin vermedin. Bir dakika sonra yeniden sorulabilir." {
		t.Errorf("tried again at once: %+v", a)
	}
	if a := b.send(person, restart); a.Status != api.StatusDenied || b.shown() != before {
		t.Errorf("asked again from the terminal: %+v", a)
	}
	if a := b.send(person, service("restart", "a")); a.Status != api.StatusPending {
		t.Errorf("something else may be asked: %+v", a)
	}
	// Later the person may change their mind.
	b.Times.Cool = time.Nanosecond
	if a := b.retry(person, p.ID); a.Status != api.StatusPending {
		t.Errorf("got %+v", a)
	}
	same(t, b.Done(), nil)
}

func TestNobodyAnswers(t *testing.T) {
	b := newBench(t)
	b.Times.Expire = 150 * time.Millisecond
	p := b.wants(memo, restart)
	eventually(t, "the question goes away", func() bool { return len(b.Pending(memo)) == 0 && b.event(p.ID).State != api.StateWaiting })
	if e := b.event(p.ID); e.State != api.StateRefused || e.Detail.TR != "Yanıt gelmedi, hiçbir şey değişmedi." {
		t.Errorf("got %+v", e)
	}
	if err := b.Approve(t.Context(), p.ID, p.Hash, p.Needs); err == nil {
		t.Error("an answer that comes too late must not count")
	}
	same(t, b.Done(), nil)
}

func TestModes(t *testing.T) {
	b := newBench(t)
	critical := service("restart", "polkit")
	if p := b.wants(memo, critical); p.Needs != api.NeedsPassword {
		t.Errorf("a protected service needs the password: %+v", p)
	}
	// Down at once, by anyone who sits here.
	if a := b.mode(memo, "locked"); a.Status != api.StatusOK || b.Mode() != policy.Locked {
		t.Fatalf("got %+v", a)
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
	a := b.mode(memo, "autonomous")
	if a.Status != api.StatusPending || b.Mode() != policy.Locked {
		t.Fatalf("got %+v", a)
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
	b.Gate = make(chan struct{})
	running := b.wants(memo, restart)
	b.approve(running)
	eventually(t, "it runs", func() bool { return b.event(running.ID).State == api.StateRunning })
	waiting := b.wants(memo, service("stop", "cups"[:0]+"a"))
	if err := b.Lockdown(t.Context(), person); err != nil {
		t.Fatal(err)
	}
	eventually(t, "nothing is left", func() bool { return b.event(running.ID).State == api.StateFailed })
	if e := b.event(running.ID); e.Detail.TR != "Memo kilitlenince durduruldu." {
		t.Errorf("got %+v", e)
	}
	if e := b.event(waiting.ID); e.State != api.StateRefused {
		t.Errorf("got %+v", e)
	}
	if b.Mode() != policy.Locked {
		t.Error("not locked")
	}
	same(t, b.Done(), nil)
}

func TestCancel(t *testing.T) {
	b := newBench(t)
	b.Gate = make(chan struct{})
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
	same(t, b.Done(), nil)
}

// A crash in the middle: what ran has failed, what waited is gone.
func TestCrash(t *testing.T) {
	b := newBench(t)
	b.Gate = make(chan struct{})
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
	b.Boom = true
	if a := b.send(memo, restart); a.Status != api.StatusFailed {
		t.Errorf("a crash inside an action must not take the service down: %+v", a)
	}
	b.Mu.Lock()
	b.Boom = false
	b.Mu.Unlock()
	if a := b.send(memo, service("status", "bluetooth")); a.Status != api.StatusOK {
		t.Errorf("got %+v", a)
	}
}

// The assistant gives up waiting, the result is there when it asks again, once.
func TestResultWaitsForWhoAsksAgain(t *testing.T) {
	b := newBench(t)
	b.Gate = make(chan struct{})
	p := b.wants(memo, restart)
	b.approve(p)
	eventually(t, "it runs", func() bool { return b.event(p.ID).State == api.StateRunning })
	if a, _ := b.Submit(t.Context(), memo, restart, Wait{Hold: b.Times.Hold}); a.Status != api.StatusRunning || a.SnapshotID != p.ID {
		t.Errorf("got %+v", a)
	}
	close(b.Gate)
	eventually(t, "it is done", func() bool { return b.event(p.ID).State == api.StateDone })
	if !b.Busy() {
		t.Error("the service must stay for the result")
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.Submit(gone, memo, restart, Wait{Hold: time.Second}); err != nil {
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
	same(t, b.Done(), []string{"restart bluetooth.service"})
}

// Whoever is told to wait has something to follow from that moment on, and it comes
// to an end whatever happens.
func TestAnswerBeforeThePlan(t *testing.T) {
	upgrade := api.Request{Tool: "sys_package_env", Action: "bootc_upgrade"}
	soon := Wait{Hold: 20 * time.Millisecond, Fresh: true, Asked: true}
	begin := func(newer string) (*bench, string) {
		t.Helper()
		b := newBench(t)
		b.Newer, b.Server = newer, make(chan struct{})
		a, err := b.Submit(t.Context(), person, upgrade, soon)
		if err != nil || a.Status != api.StatusRunning {
			t.Fatalf("got %+v, %v", a, err)
		}
		if e := b.event(a.SnapshotID); e.State != api.StateRunning || e.Title.TR != "Yeni sürüm aranıyor" || e.Undo != api.UndoNo {
			t.Errorf("got %+v", e)
		}
		return b, a.SnapshotID
	}

	b, id := begin("45.1")
	close(b.Server)
	eventually(t, "it ends", func() bool { return b.event(id).State != api.StateRunning })
	if e := b.event(id); e.State != api.StateDone || e.Title.TR != "Yeni sürüm arandı" || e.Detail.TR != "Sistem güncel, sürüm 45.1." || e.Undo != api.UndoNo {
		t.Errorf("nothing to do: %+v", e)
	}
	// Whoever asks once more means it. Only an answer that nobody has got waits.
	if a := b.send(person, upgrade); a.Status != api.StatusOK || a.SnapshotID != id {
		t.Errorf("got %+v", a)
	}
	if a := b.send(person, upgrade); a.Status != api.StatusOK || a.SnapshotID != "" {
		t.Errorf("got %+v", a)
	}

	b, id = begin("45.2")
	if err := b.Cancel(person, id); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it is called off", func() bool { return b.event(id).State != api.StateRunning })
	if e := b.event(id); e.State != api.StateFailed || e.Title.TR != "Yeni sürüm aranamadı" || e.Detail.TR != "Vazgeçildi." {
		t.Errorf("called off: %+v", e)
	}
	b.With(func() { b.Newer = "" }) // the server is gone
	if a := b.retry(person, id); a.Status != api.StatusFailed {
		t.Errorf("got %+v", a)
	}

	b, id = begin("45.2")
	close(b.Server)
	eventually(t, "the person is asked", func() bool { return b.event(id).State == api.StateWaiting })
	p := b.Pending(person)[0]
	if e := b.event(id); p.ID != id || e.Title.TR != "Sistem güncellenecek" {
		t.Errorf("got %+v, %+v", p, e)
	}
	if err := b.Refuse(id); err != nil {
		t.Fatal(err)
	}
	if e := b.event(id); e.State != api.StateRefused || e.Title.TR != "Sistem güncellenmedi" {
		t.Errorf("got %+v", e)
	}
	same(t, b.Done(), nil)
}

func TestProgress(t *testing.T) {
	b := newBench(t)
	b.Newer, b.Lines = "45.2", make(chan string)
	p := b.wants(person, api.Request{Tool: "sys_package_env", Action: "bootc_upgrade"})
	b.approve(p)
	b.Lines <- `{"type":"ProgressBytes","task":"pulling","bytes":100,"bytesTotal":400}`
	eventually(t, "it says how far it is", func() bool { return b.event(p.ID).Progress != nil })
	if e := b.event(p.ID); e.State != api.StateRunning || *e.Progress != (api.Progress{Part: 0.25, Bytes: 100, Total: 400}) || e.Detail.TR != "Sürüm 45.2 indiriliyor." {
		t.Errorf("got %+v, %+v", e, e.Progress)
	}
	b.Lines <- `{"type":"ProgressSteps","task":"importing"}`
	eventually(t, "the download is over", func() bool { return b.event(p.ID).Progress == nil })
	b.Lines <- `{"type":"ProgressBytes","task":"pulling","bytes":0,"bytesTotal":500}`
	close(b.Lines)
	eventually(t, "it is done", func() bool { return b.event(p.ID).State == api.StateDone })
	if e := b.event(p.ID); e.Progress != nil || e.Undo != api.UndoYes || !strings.Contains(e.Detail.TR, "sürüm 45.2 açılır") {
		t.Errorf("got %+v", e)
	}
	raw, err := os.ReadFile(filepath.Join(b.dir, "journal.jsonl"))
	if err != nil || strings.Contains(string(raw), "progress") {
		t.Errorf("how far something was is of no use later: %v\n%s", err, raw)
	}
}

// What only looks has no event. Its result waits a moment for whoever was told that
// it takes longer.
func TestSlowLook(t *testing.T) {
	b := newBench(t)
	b.Newer, b.Server = "45.2", make(chan struct{})
	check := api.Request{Tool: "sys_package_env", Action: "bootc_check"}
	soon := Wait{Hold: 20 * time.Millisecond, Fresh: true}
	if a, err := b.Submit(t.Context(), person, check, soon); err != nil || a.Status != api.StatusRunning {
		t.Fatalf("got %+v, %v", a, err)
	}
	b.Server <- struct{}{} // answers this one and no other
	eventually(t, "it has looked", func() bool {
		a, err := b.Submit(t.Context(), person, check, soon)
		if err != nil {
			t.Fatal(err)
		}
		return a.Status == api.StatusOK && a.Text.TR == "Yeni bir sürüm var: 45.2."
	})
	if n := len(b.Events(person, 10, 0)); n != 0 || b.Busy() {
		t.Errorf("%d events", n)
	}
	b.Times.Look = 0
	if a, _ := b.Submit(t.Context(), person, check, soon); a.Status != api.StatusRunning {
		t.Fatalf("got %+v", a)
	}
	b.Server <- struct{}{}
	eventually(t, "an old result is forgotten", func() bool { return !b.Busy() })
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

// Trying something again or taking it back does not change who wanted it, and why.
func TestFirstAskerStays(t *testing.T) {
	stranger := Caller{UID: deniz, Actor: api.ActorUser, Asker: api.Asker{Who: "Memo", Path: "/home/deniz/Memo"}}
	for _, by := range []Caller{memo, stranger} {
		b := newBench(t)
		r := service("stop", "bluetooth")
		r.Reason = "bluetooth pili bitiriyor"
		first := b.wants(by, r)
		want := api.Asked{Asker: by.Asker, Quote: r.Reason}
		if first.Asked != want {
			t.Errorf("got %+v, want %+v", first.Asked, want)
		}
		if err := b.Refuse(first.ID); err != nil {
			t.Fatal(err)
		}
		b.start() // it is known after a restart, too
		b.Times.Cool = 0
		if e := b.event(first.ID); e.Asked == nil || *e.Asked != by.Asker || e.Reason != r.Reason || e.Actor != by.Actor {
			t.Errorf("got %+v, %+v", e, e.Asked)
		}

		again := b.retry(person, first.ID)
		p := b.Pending(person)[0]
		if p.ID != again.SnapshotID || p.Asked != want {
			t.Errorf("tried again from the desktop: %+v", p.Asked)
		}
		if e := b.event(p.ID); e.Actor != api.ActorUser || *e.Asked != by.Asker {
			t.Errorf("got %+v, %+v", e, e.Asked)
		}
		b.approve(p)
		eventually(t, "it is done", func() bool { return b.event(p.ID).State == api.StateDone })

		back := b.undo(person, p.ID)
		q := b.Pending(person)[0]
		if q.ID != back.SnapshotID || q.Asked != want {
			t.Errorf("taken back from the desktop: %+v", q.Asked)
		}
		b.approve(q)
		eventually(t, "it is as before", func() bool { return b.event(p.ID).State == api.StateUndone })
	}
}
