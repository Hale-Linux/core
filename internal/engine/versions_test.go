package engine

import (
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/worldtest"
)

// The server has another version by the time the approved one is downloaded:
// nothing is installed, and the person is asked once more, about the new one.
func TestAnotherVersionIsAskedForAgain(t *testing.T) {
	b := newBench(t)
	b.With(func() { b.Newer, b.Surprise = "45.2", "45.3" })
	upgrade := api.Request{Tool: "sys_package_env", Action: "bootc_upgrade", Reason: "güncelle"}
	first := b.wants(memo, upgrade)
	if !strings.Contains(first.Rows[0].Text.TR, "45.2") {
		t.Fatalf("%+v", first.Rows)
	}
	b.approve(first)
	var second api.Pending
	eventually(t, "the second question", func() bool {
		for _, p := range b.Pending(memo) {
			second = p
		}
		return second.ID != "" && second.ID != first.ID
	})
	if !strings.Contains(second.Rows[0].Text.TR, "45.3") || second.Hash == first.Hash || second.Asked.Quote != "güncelle" || second.Asked.Who != "Memo" {
		t.Errorf("%+v", second)
	}
	old := b.event(first.ID)
	if old.State != api.StateFailed || !strings.Contains(old.Detail.TR, "başka bir sürüm geldi") {
		t.Errorf("%+v", old)
	}
	same(t, b.Done(), []string{"drop cleanup --pending"})
	b.approve(second)
	eventually(t, "the version that was approved", func() bool { return b.event(second.ID).State == api.StateDone })
	same(t, b.Done(), []string{"drop cleanup --pending", "upgrade 45.3"})
}

// Without a person nobody is asked again: the next look will find it.
func TestAnotherVersionWithoutAPerson(t *testing.T) {
	b := newBench(t)
	b.With(func() { b.Newer, b.Surprise = "45.2", "45.3" })
	if a := b.send(Caller{UID: 0, Actor: api.ActorSystem}, api.Request{Tool: "sys_package_env", Action: "bootc_upgrade"}); a.Status != api.StatusFailed || !a.Remote {
		t.Errorf("%+v", a)
	}
	same(t, b.Done(), []string{"drop cleanup --pending"})
	// Whoever runs this on a timer can tell that nothing is broken here.
	if last := b.Events(Caller{UID: 0}, 1, 0)[0]; !last.Remote || last.State != api.StateFailed {
		t.Errorf("%+v", last)
	}
	if len(b.Pending(Caller{UID: worldtest.Deniz})) != 0 || b.Busy() {
		t.Error("somebody is asked about it")
	}
}

// Somebody takes back an update that runs already. The computer goes back with the
// next restart, and until then that can be taken back too, as the approval says.
func TestGoingBackCanBeTakenBack(t *testing.T) {
	b := newBench(t)
	b.With(func() { b.Newer = "45.2" })
	update := b.send(Caller{UID: 0, Actor: api.ActorSystem}, api.Request{Tool: "sys_package_env", Action: "bootc_upgrade"})
	b.Restart()
	takeBack := func(id string) api.Event {
		t.Helper()
		if a := b.undo(person, id); a.Status != api.StatusPending {
			t.Fatalf("%+v", a)
		}
		p := b.Pending(person)[0]
		b.approve(p)
		eventually(t, "it is taken back", func() bool { return b.event(id).State == api.StateUndone })
		e := b.event(p.ID)
		if e.State != api.StateDone || p.Undo.Possible != (e.Undo == api.UndoYes) {
			t.Errorf("the approval says %q, but %+v", p.Undo.Text.EN, e)
		}
		return e
	}
	back := takeBack(update.SnapshotID)
	if last := takeBack(back.ID); last.Undo != api.UndoNo {
		t.Errorf("without an end: %+v", last)
	}
	same(t, b.Done(), []string{"upgrade 45.2", "change the order", "change the order"})
}
