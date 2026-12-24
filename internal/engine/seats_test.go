package engine

import (
	"testing"

	"github.com/Hale-Linux/core/internal/api"
)

// lists waits until the approval screen has what it should have.
func (b *bench) lists(what string, ok func(Questions) bool) Questions {
	b.t.Helper()
	eventually(b.t, what, func() bool { return ok(b.onScreen()) })
	return b.onScreen()
}

// Whoever presses the keys at a locked screen learns how much waits there, and can
// do nothing about it.
func TestLockedScreen(t *testing.T) {
	b := newBench(t)
	p := b.wants(memo, restart)
	b.lists("it is shown", func(q Questions) bool { return len(q.Items) == 1 && q.Locked == nil })
	b.With(func() { b.Screen[deniz] = true })
	b.SeatsChanged(t.Context())
	if q := b.onScreen(); len(q.Items) != 0 || q.Count != 1 || q.Locked == nil || *q.Locked != (api.Locked{UID: deniz, Count: 1}) {
		t.Errorf("got %+v, %+v", q, q.Locked)
	}
	if err := b.Approve(t.Context(), p.ID, p.Hash, p.Needs); err != errShut {
		t.Fatalf("holding a key must not be enough when the screen was locked meanwhile: %v", err)
	}
	b.wants(memo, service("restart", "a"))
	b.lists("only the number changes", func(q Questions) bool { return len(q.Items) == 0 && q.Locked != nil && q.Locked.Count == 2 })
	if len(b.Pending(memo)) != 2 {
		t.Error("whoever asks can follow it all the same")
	}

	// The password shows them, and then it goes on as always.
	b.Engine.Reveal(deniz)
	if q := b.onScreen(); len(q.Items) != 2 || q.Locked != nil || q.Items[1].Hash != p.Hash {
		t.Errorf("got %+v", q)
	}
	b.approve(p)
	if a := b.send(memo, restart); a.Status != api.StatusOK {
		t.Errorf("got %+v", a)
	}

	// Once the approval screen is closed there is a lock screen again.
	b.With(func() { b.Shut[deniz] = true })
	b.Engine.Cover()
	if q := b.onScreen(); len(q.Items) != 0 || q.Locked == nil {
		t.Errorf("got %+v", q)
	}
	same(t, b.Done(), []string{"restart bluetooth.service"})
}

// A question that needs the password proves who is there as well.
func TestPasswordProvesThePerson(t *testing.T) {
	b := newBench(t)
	b.mode(memo, "autonomous")
	p := b.Pending(memo)[0]
	if p.Needs != api.NeedsPassword {
		t.Fatalf("got %+v", p)
	}
	b.wants(memo, restart)
	b.With(func() { b.Screen[deniz] = true })
	b.SeatsChanged(t.Context())
	b.approve(p)
	b.lists("the other one is shown", func(q Questions) bool { return q.Count == 1 && len(q.Items) == 1 && q.Locked == nil })
}

// Two people are logged in. Whoever sits there cannot say yes for the other one.
func TestTwoPeople(t *testing.T) {
	b := newBench(t)
	other := Caller{UID: ada, Actor: api.ActorMemo, Asker: memo.Asker}
	p := b.wants(other, restart)
	if p.Needs != api.NeedsHold || p.Asked.Account != "" {
		t.Errorf("she is alone: %+v", p)
	}
	b.With(func() { b.Front = deniz })
	b.SeatsChanged(t.Context())
	q := b.onScreen()
	if len(q.Items) != 1 || q.Items[0].Needs != api.NeedsPassword || q.Items[0].Asked.Account != "ada" || q.Items[0].Hash == p.Hash {
		t.Fatalf("got %+v", q)
	}
	if err := b.Approve(t.Context(), p.ID, p.Hash, api.NeedsHold); err != errOther {
		t.Errorf("with what was on the screen before: %v", err)
	}
	if err := b.Approve(t.Context(), p.ID, q.Items[0].Hash, api.NeedsHold); err != errKind {
		t.Errorf("by holding a key: %v", err)
	}
	mine := b.wants(memo, restart)
	if mine.Needs != api.NeedsHold || mine.Asked.Account != "deniz" {
		t.Errorf("he is in front: %+v", mine)
	}

	// Her screen is locked, his is not: then only his requests are on it.
	b.With(func() { b.Screen[ada] = true })
	b.SeatsChanged(t.Context())
	if q := b.onScreen(); len(q.Items) != 1 || q.Items[0].ID != mine.ID || q.Locked != nil || q.Count != 2 {
		t.Errorf("got %+v, %+v", q, q.Locked)
	}
	// Both are locked: it is his that is there.
	b.With(func() { b.Screen[deniz] = true })
	b.SeatsChanged(t.Context())
	if q := b.onScreen(); len(q.Items) != 0 || q.Locked == nil || *q.Locked != (api.Locked{UID: deniz, Count: 1, Account: "deniz"}) {
		t.Errorf("got %+v, %+v", q, q.Locked)
	}
	// Only hers are locked and nothing else waits.
	b.With(func() { b.Screen[deniz] = false })
	b.approve(mine)
	b.lists("hers are left", func(q Questions) bool {
		return q.Locked != nil && *q.Locked == (api.Locked{UID: ada, Count: 1, Account: "ada"})
	})
	// She takes over with her password.
	b.Engine.Reveal(ada)
	q = b.onScreen()
	if len(q.Items) != 1 || q.Items[0].Needs != api.NeedsPassword {
		t.Fatalf("got %+v", q)
	}
	b.approve(q.Items[0])
	eventually(t, "both are done", func() bool { return len(b.Done()) == 2 })
}
