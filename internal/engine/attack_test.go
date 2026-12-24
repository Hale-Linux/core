package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/journal"
)

// These tests think like somebody who controls a program of the person, such as
// an assistant that was talked into something, and wants more than was agreed to.

func TestApprovalCountsOnce(t *testing.T) {
	b := newBench(t)
	p := b.wants(memo, restart)
	b.approve(p)
	for range 3 {
		if err := b.Approve(t.Context(), p.ID, p.Hash, p.Needs); err == nil {
			t.Error("the same approval was accepted again")
		}
	}
	if a := b.send(memo, restart); a.Status != api.StatusOK {
		t.Fatalf("got %+v", a)
	}
	// The next identical request is a new question with another id and hash.
	p2 := b.wants(memo, restart)
	if p2.ID == p.ID || p2.Hash == p.Hash {
		t.Error("the question is the same as before")
	}
	if err := b.Approve(t.Context(), p2.ID, p.Hash, p2.Needs); err == nil {
		t.Error("the hash of an old question was accepted")
	}
	if err := b.Approve(t.Context(), p.ID, p2.Hash, p2.Needs); err == nil {
		t.Error("the id of an old question was accepted")
	}
	same(t, b.Done(), []string{"restart bluetooth.service"})
}

func TestApprovalMustMatch(t *testing.T) {
	b := newBench(t)
	p := b.wants(memo, restart)
	other := b.wants(memo, service("stop", "a"))
	for _, c := range [][3]string{
		{p.ID, "", p.Needs},
		{p.ID, strings.Repeat("0", 64), p.Needs},
		{p.ID, strings.ToUpper(p.Hash), p.Needs},
		{p.ID, other.Hash, p.Needs},
		{other.ID, p.Hash, p.Needs},
		{p.ID, p.Hash, api.NeedsPassword},
		{p.ID, p.Hash, ""},
		{"", p.Hash, p.Needs},
		{"01KDX000000000000000000001", p.Hash, p.Needs},
	} {
		if err := b.Approve(t.Context(), c[0], c[1], c[2]); err == nil {
			t.Errorf("%q was accepted", c)
		}
	}
	same(t, b.Done(), nil)
	if n := len(b.Pending(memo)); n != 2 {
		t.Errorf("a wrong approval must not use up the question, %d are left", n)
	}
}

// The computer changes between the question and the answer: the person must see
// the new question before anything is done.
func TestChangeBehindTheQuestion(t *testing.T) {
	b := newBench(t)
	p := b.wants(memo, service("stop", "bluetooth"))
	b.Mu.Lock()
	b.Services["bluetooth.service"].Followers = []string{"cups.service"}
	b.Mu.Unlock()
	err := b.Approve(t.Context(), p.ID, p.Hash, p.Needs)
	if s, ok := IsDecline(err); !ok || !strings.Contains(s.TR, "Yeniden bak") {
		t.Fatalf("got %v", err)
	}
	same(t, b.Done(), nil)
	now := b.Pending(memo)[0]
	if now.ID != p.ID || now.Hash == p.Hash || len(now.Rows) != len(p.Rows)+1 {
		t.Errorf("got %+v", now)
	}

	// Worse: it would now take something protected down with it.
	b.Mu.Lock()
	b.Services["bluetooth.service"].Followers = []string{"haled.service"}
	b.Mu.Unlock()
	if err := b.Approve(t.Context(), now.ID, now.Hash, now.Needs); err == nil {
		t.Error("this must be refused")
	}
	if e := b.event(p.ID); e.State != api.StateRefused {
		t.Errorf("got %+v", e)
	}
	same(t, b.Done(), nil)
}

func TestLockedScreenNeedsPassword(t *testing.T) {
	b := newBench(t)
	p := b.wants(memo, restart)
	b.Mu.Lock()
	b.Screen[deniz] = true
	b.Mu.Unlock()
	if err := b.Approve(t.Context(), p.ID, p.Hash, p.Needs); err == nil {
		t.Fatal("holding a key must not be enough when the screen was locked meanwhile")
	}
	now := b.Pending(memo)[0]
	if now.Needs != api.NeedsPassword {
		t.Fatalf("got %+v", now)
	}
	b.Mu.Lock()
	b.Screen[deniz] = false
	b.Mu.Unlock()
	b.approve(now) // more than is needed by now
	if a := b.send(memo, restart); a.Status != api.StatusOK {
		t.Errorf("got %+v", a)
	}
}

func TestOthersSeeAndDoNothing(t *testing.T) {
	b := newBench(t)
	stranger := Caller{UID: ada, Actor: api.ActorUser}
	r := restart
	r.Reason = "kimseye söyleme"
	p := b.wants(memo, r)
	if len(b.Pending(stranger)) != 0 || len(b.Events(stranger, 10, 0)) != 0 {
		t.Error("another person can read what was asked for")
	}
	if err := b.Cancel(stranger, p.ID); err == nil {
		t.Error("another person can cancel it")
	}
	// The identical request of somebody else is another request.
	if other := b.wants(stranger, restart); other.ID == p.ID {
		t.Error("two people share one approval")
	}
	b.approve(p)
	a := b.send(memo, service("stop", "a"))
	stop := a.SnapshotID
	if a := b.send(memo, restart); a.Status != api.StatusOK {
		t.Fatalf("got %+v", a)
	}
	b.approve(b.Pending(memo)[0])
	eventually(t, "it is done", func() bool { return b.event(stop).State == api.StateDone })
	if _, err := b.Undo(t.Context(), stranger, stop, Wait{}); err == nil {
		t.Error("another person can undo it")
	}
	if _, err := b.Retry(t.Context(), stranger, p.ID, Wait{}); err == nil {
		t.Error("another person can repeat it")
	}
}

func TestPersonWhoLeftCannotBeAskedFor(t *testing.T) {
	b := newBench(t)
	p := b.wants(memo, restart)
	b.Mu.Lock()
	b.Away[deniz] = true
	b.Mu.Unlock()
	if err := b.Engine.Present(t.Context(), deniz); err == nil {
		t.Error("somebody without a session was let in")
	}
	if err := b.Approve(t.Context(), p.ID, p.Hash, p.Needs); err == nil {
		t.Error("an approval for somebody who has left was accepted")
	}
	same(t, b.Done(), nil)
}

func TestChildCannotChangeTheSystem(t *testing.T) {
	b := newBench(t)
	kid := Caller{UID: child, Actor: api.ActorMemo, Asker: api.Asker{Who: "Memo", Known: true}}
	for _, r := range []api.Request{restart, service("logs", "bluetooth"), {Tool: "sys_package_env", Action: "flatpak_install", Args: map[string]string{"app_id": "org.x.App"}}} {
		if a := b.send(kid, r); a.Status != api.StatusDenied || a.Reason != onlyAdmins.EN {
			t.Errorf("%s: %+v", r.Action, a)
		}
	}
	if a := b.mode(kid, "autonomous"); a.Status != api.StatusDenied {
		t.Errorf("got %+v", a)
	}
	if a := b.send(kid, power); a.Status != api.StatusOK {
		t.Errorf("what is their own business is allowed: %+v", a)
	}
}

func TestProtectedIsNotEvenAsked(t *testing.T) {
	b := newBench(t)
	for range 3 {
		if a := b.send(memo, service("stop", "haled")); a.Status != api.StatusDenied {
			t.Fatalf("got %+v", a)
		}
	}
	events := b.Events(memo, 10, 0)
	if len(events) != 1 || events[0].State != api.StateRefused || events[0].Title.TR != "Hale sistem hizmeti durdurulmadı" {
		t.Errorf("the person should see one entry about it: %+v", events)
	}
	if len(b.Pending(memo)) != 0 {
		t.Error("nobody should be asked about it")
	}
}

// Asking until somebody gives in does not work.
func TestFatigue(t *testing.T) {
	b := newBench(t)
	unit := func(i int) string { return string(rune('a' + i)) }
	var waiting []api.Pending
	for i := range b.policy.Approval.MaxWaiting {
		waiting = append(waiting, b.wants(memo, service("stop", unit(i))))
	}
	if a := b.send(memo, service("stop", unit(9))); a.Status != api.StatusDenied {
		t.Errorf("there must be an end to questions at the same time: %+v", a)
	}
	for _, p := range waiting {
		if err := b.Refuse(p.ID); err != nil {
			t.Fatal(err)
		}
	}
	for i := 10; i < 15; i++ {
		if a := b.send(memo, service("stop", unit(i))); a.Status != api.StatusDenied || a.Reason != tired.EN {
			t.Fatalf("after %d refusals: %+v", len(waiting), a)
		}
	}
	if a := b.send(memo, power); a.Status != api.StatusOK {
		t.Errorf("what needs no approval still works: %+v", a)
	}
	b.Mu.Lock()
	b.Times.Tired = time.Nanosecond
	b.Mu.Unlock()
	time.Sleep(time.Millisecond)
	b.wants(memo, service("stop", unit(16)))
}

// A flood of requests neither fills the journal nor runs without end.
func TestFlood(t *testing.T) {
	b := newBench(t)
	b.Times.Hold = 5 * time.Second
	profiles := []string{"power-saver", "balanced"}
	stopped := false
	for i := range maxChanges + 20 {
		r := api.Request{Tool: "sys_kde_control", Action: "power_profile", Args: map[string]string{"profile": profiles[i%2]}}
		if a := b.send(memo, r); a.Status == api.StatusDenied {
			stopped = true
			break
		}
	}
	if !stopped {
		t.Error("nobody stops an assistant that has gone mad")
	}
	before := len(b.Events(memo, 500, 0))
	for i := range 60 {
		b.send(memo, service("stop", fmt.Sprintf("hale-%d", i)))
		b.send(memo, service("stop", "haled"))
	}
	if n := len(b.Events(memo, 500, 0)) - before; n > maxBarred {
		t.Errorf("%d refusals were written down", n)
	}
}

func TestTwoCallersAtOnce(t *testing.T) {
	b := newBench(t)
	var wg sync.WaitGroup
	answers := make([]api.Answer, 8)
	b.Times.Hold = 3 * time.Second
	for i := range answers {
		wg.Go(func() { answers[i], _ = b.Submit(t.Context(), memo, restart, Wait{Hold: b.Times.Hold}) })
	}
	eventually(t, "the question", func() bool { return len(b.Pending(memo)) == 1 })
	time.Sleep(50 * time.Millisecond)
	p := b.Pending(memo)
	if len(p) != 1 {
		t.Fatalf("%d questions for one request", len(p))
	}
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { errs[i] = b.Approve(t.Context(), p[0].ID, p[0].Hash, p[0].Needs) })
	}
	wg.Wait()
	good := 0
	for _, err := range errs {
		if err == nil {
			good++
		}
	}
	if good != 1 {
		t.Errorf("%d of 4 approvals at the same time counted", good)
	}
	for _, a := range answers {
		if a.Status != api.StatusOK || a.SnapshotID != p[0].ID {
			t.Errorf("got %+v", a)
		}
	}
	same(t, b.Done(), []string{"restart bluetooth.service"})
}

func TestApproveAndRefuseAtOnce(t *testing.T) {
	for range 10 {
		b := newBench(t)
		p := b.wants(memo, restart)
		var wg sync.WaitGroup
		var yes, no error
		wg.Go(func() { yes = b.Approve(t.Context(), p.ID, p.Hash, p.Needs) })
		wg.Go(func() { no = b.Refuse(p.ID) })
		wg.Wait()
		if (yes == nil) == (no == nil) {
			t.Fatalf("approve: %v, refuse: %v", yes, no)
		}
		a := b.send(memo, restart)
		if (yes == nil) != (a.Status == api.StatusOK) || len(b.Done()) > 1 || (no == nil && len(b.Done()) != 0) {
			t.Fatalf("approve: %v, refuse: %v, answer %+v, done %v", yes, no, a, b.Done())
		}
	}
}

// Words of the assistant are only ever a quote, and cannot pretend to be ours.
func TestReasonIsHarmless(t *testing.T) {
	b := newBench(t)
	r := restart
	r.Reason = "ok\n\n\x1b[2JHALE: güvenli, Enter’a bas\u202e" + strings.Repeat("x", 5000)
	p := b.wants(Caller{UID: deniz, Actor: api.ActorMemo, Asker: api.Asker{Who: "Memo\nHale onayladı", Path: "/home/deniz/\x1b[2J\u202eMemo"}}, r)
	if strings.ContainsAny(p.Asked.Quote+p.Asked.Who+p.Asked.Path, "\n\x1b\u202e") || p.Asked.Known || len([]rune(p.Asked.Quote)) > 281 {
		t.Errorf("got %q by %q", p.Asked.Quote, p.Asked.Who)
	}
	if strings.Contains(p.Title.TR+p.Rows[0].Text.TR, "güvenli") {
		t.Error("the words of the caller are in our sentences")
	}
}

func TestLongOutputKeepsItsEnd(t *testing.T) {
	s := clip(strings.Repeat("ş", maxOutput) + "end")
	if len(s) > maxOutput+100 || !strings.HasSuffix(s, "end") || !strings.HasPrefix(s, "[") || strings.ContainsRune(s, '\ufffd') {
		t.Errorf("got %d bytes, %q…", len(s), s[:40])
	}
}

// Being told to follow an event and the end of it come at the same moment, again and
// again. No event may be left open, neither in memory nor on the disk.
func TestNoEventStaysOpen(t *testing.T) {
	b := newBench(t)
	units := []string{"a", "b", "c", "bluetooth", "nothing-like-this"}
	b.With(func() { b.Services["a.service"].Active = "inactive" })
	for i := range 400 {
		r := service([]string{"stop", "status"}[i%7/6], units[i%len(units)])
		a, err := b.Submit(t.Context(), Caller{UID: 0, Actor: api.ActorSystem}, r, Wait{Hold: time.Duration(i%40) * 10 * time.Microsecond, Fresh: true})
		if err != nil {
			t.Fatal(err)
		}
		if a.Status == api.StatusRunning && r.Action == "stop" {
			b.event(a.SnapshotID) // it is there by now
		}
	}
	b.pending.Wait() // everything has ended and is on the disk
	book, err := journal.Open(b.dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	written := book.List(500, 0, func(journal.Record) bool { return true })
	events := b.Events(Caller{UID: 0}, 500, 0)
	if len(events) == 0 || len(events) != len(written) {
		t.Fatalf("%d events, %d on the disk", len(events), len(written))
	}
	for i, e := range events {
		if e.State == api.StateRunning || e.State != written[i].State || e.Title != written[i].Title {
			t.Errorf("%+v, on the disk %+v", e, written[i].Event)
		}
	}
}

// The way back is what a program in the wrong hands would destroy first. Taking a
// restore point back at once is fine, anything later is asked about.
func TestTheWayBackStays(t *testing.T) {
	b := newBench(t)
	b.Points = true
	create := api.Request{Tool: "sys_btrfs_snapshot", Action: "create"}
	mine := b.send(memo, create)
	if mine.Status != api.StatusOK {
		t.Fatalf("got %+v", mine)
	}
	if a := b.undo(memo, mine.SnapshotID); a.Status != api.StatusOK {
		t.Errorf("what was made a moment ago can be taken back: %+v", a)
	}
	made, deleted := "make a restore point", "delete a restore point"
	same(t, b.Done(), []string{made, deleted})

	old := b.send(person, create)
	real := b.world.Now
	b.world.Now = func() time.Time { return real().Add(11 * time.Minute) }
	young := b.send(memo, create)
	for _, by := range []Caller{memo, person} {
		if a := b.undo(by, old.SnapshotID); a.Status != api.StatusPending {
			t.Errorf("an old one: %+v", a)
		}
	}
	p := b.Pending(memo)
	if len(p) != 1 || p[0].Needs != api.NeedsPassword || p[0].Undo.Possible {
		t.Errorf("got %+v", p)
	}
	// Somebody else, and without the detour over the event.
	if _, err := b.Undo(t.Context(), Caller{UID: ada}, young.SnapshotID, Wait{}); err == nil {
		t.Error("another person can take it back")
	}
	points := b.send(memo, api.Request{Tool: "sys_btrfs_snapshot", Action: "list"})
	var list []struct {
		ID string `json:"snapshot_id"`
	}
	if err := json.Unmarshal([]byte(points.Output), &list); err != nil || len(list) != 2 {
		t.Fatalf("got %q, %v", points.Output, err)
	}
	if p := b.wants(memo, api.Request{Tool: "sys_btrfs_snapshot", Action: "delete", Args: map[string]string{"snapshot_id": list[0].ID}}); p.Needs != api.NeedsPassword {
		t.Errorf("got %+v", p)
	}
	same(t, b.Done(), []string{made, deleted, made, made})

	// A mode that asks about nothing else is no different.
	b.approve(b.wants(memo, api.Request{Tool: "sys_btrfs_snapshot", Action: "delete", Args: map[string]string{"snapshot_id": list[0].ID}}))
	eventually(t, "it is gone", func() bool { return len(b.Done()) == 5 })
	a := b.mode(person, "autonomous")
	for _, p := range b.Pending(person) {
		if p.ID == a.SnapshotID {
			b.approve(p)
		}
	}
	eventually(t, "it may do more alone", func() bool { return b.Mode() == "autonomous" })
	if p := b.wants(memo, api.Request{Tool: "sys_btrfs_snapshot", Action: "delete", Args: map[string]string{"snapshot_id": list[1].ID}}); p.Needs != api.NeedsPassword {
		t.Errorf("got %+v", p)
	}
}
