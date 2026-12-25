package session

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/atomicfile"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/memo"
	"github.com/Hale-Linux/core/internal/system"
)

// followSystem keeps up with haled. It does not start it: when haled is not
// running, nothing waits.
func (l *Live) followSystem() {
	if err := l.System.Watch(l.ctx, func(name string, _ uint32) {
		switch name {
		case "PendingChanged", "Owner":
			poke(l.asked)
		case "EventsChanged":
			poke(l.flow)
			poke(l.news)
		}
	}); err != nil {
		l.Log.Error("approvals and events of the system will not be seen", "error", err)
		return
	}
	poke(l.asked)
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-l.asked:
			l.readPending()
		}
	}
}

func (l *Live) readPending() {
	ctx, cancel := context.WithTimeout(l.ctx, busLimit)
	defer cancel()
	items, err := l.System.Pending(ctx)
	if err != nil {
		l.Log.Warn("what waits for approval cannot be read", "error", err)
		return
	}
	items = slices.DeleteFunc(items, func(p api.Pending) bool { return p.UID != l.UID })
	var fresh []api.Pending
	var gone []string
	l.change(func() {
		has := func(all []api.Pending, id string) bool {
			return slices.ContainsFunc(all, func(p api.Pending) bool { return p.ID == id })
		}
		for _, p := range items {
			if !has(l.pending, p.ID) {
				fresh = append(fresh, p)
			}
		}
		for _, p := range l.pending {
			if !has(items, p.ID) {
				gone = append(gone, p.ID)
			}
		}
		l.pending = items
	})
	for _, id := range gone {
		l.forget(id)
	}
	for _, p := range fresh {
		l.later(l.Pace.NotSeen, func() { l.tellPending(p) })
	}
}

// followUpdates says that a new version of the system got ready by itself, once for
// each version, also when that was before the login. Everything else that nobody
// asked for can wait until somebody reads the flow.
func (l *Live) followUpdates() {
	file := filepath.Join(l.State, "update-told")
	raw, _ := os.ReadFile(file)
	told := string(raw)
	look := func() (looked bool) {
		ctx, cancel := context.WithTimeout(l.ctx, busLimit)
		defer cancel()
		// A download can take hours, and much can happen meanwhile.
		events, err := l.System.Events(ctx, 50, 0)
		if err != nil {
			l.Log.Warn("the events of the system cannot be read", "error", err)
			return false
		}
		// The last thing that changed which version starts next. Taking something back does
		// that too, and the event that it undoes stays where it was in the list.
		i := slices.IndexFunc(events, func(e api.Event) bool {
			return strings.HasPrefix(e.Action, "bootc_") && (e.Undo != api.UndoNo || e.State == api.StateDone && strings.HasPrefix(e.Action, "bootc_undo_"))
		})
		if i < 0 {
			return true
		}
		e := events[i]
		ready := e.Action == "bootc_upgrade" && e.State == api.StateDone && e.Actor == api.ActorSystem
		if ready && e.Detail.EN == told {
			return true // whatever the clock says by now
		}
		l.forget(newVersion) // cancelled, or something else starts next
		// What got ready before the computer started runs by now. So does what seems to lie
		// ahead: the clock can be hours behind until the computer has reached the network.
		began := time.UnixMilli(e.Time)
		if !ready || began.Before(l.Booted()) || began.After(l.Now()) {
			return true
		}
		if !l.tellVersion(e) {
			return false
		}
		told = e.Detail.EN // it names the version
		if err := errors.Join(os.MkdirAll(l.State, 0o700), atomicfile.Write(file, []byte(told), 0o600)); err != nil {
			l.Log.Warn("the message about the update will come again after the next login", "error", err)
		}
		return true
	}
	l.sleep(l.Pace.AfterLogin)
	poke(l.news)
	l.announce(l.news, l.Pace.News, func() {
		// A computer that has much to do may not answer, and no other news may follow.
		for wait := l.Pace.News; !look() && l.ctx.Err() == nil && wait <= 100*l.Pace.News; wait *= 4 {
			l.sleep(wait)
		}
	})
}

// waits tells whether something still waits for approval.
func (l *Live) waits(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.ContainsFunc(l.pending, func(p api.Pending) bool { return p.ID == id })
}

// Flow implements Source: the events of haled with the requests to the assistant
// merged in.
func (l *Live) Flow(limit int, before int64) ([]api.Event, error) {
	ctx, cancel := context.WithTimeout(l.ctx, busLimit)
	defer cancel()
	events, err := l.System.Events(ctx, limit, before)
	if err != nil && !errors.Is(err, system.ErrMissing) {
		return nil, err // half of the flow would look like all of it
	}
	for _, rec := range l.Diary.List(limit, before, func(journal.Record) bool { return true }) {
		events = append(events, rec.Event)
	}
	slices.SortStableFunc(events, func(a, b api.Event) int { return cmp.Or(cmp.Compare(b.Time, a.Time), cmp.Compare(b.ID, a.ID)) })
	events = events[:min(limit, len(events))]

	// What a request changed is found by its reason, which is shorter than some
	// requests are.
	l.mu.Lock()
	ask := ""
	if l.req != nil {
		ask = l.req.ask
	}
	l.mu.Unlock()
	if reason := quote(ask); ask != "" && reason != ask {
		for i := range events {
			if events[i].Reason == reason {
				events[i].Reason = ask
			}
		}
	}
	return events, nil
}

// Undo implements Source.
func (l *Live) Undo(event string) (api.Answer, error) {
	if _, ok := l.Diary.Get(event); ok {
		return api.Answer{}, ErrInvalid // an answer cannot be taken back
	}
	ctx, cancel := context.WithTimeout(l.ctx, busLimit)
	defer cancel()
	a, err := l.System.Undo(ctx, event)
	return a, fail(err)
}

// Retry implements Source.
func (l *Live) Retry(event string) error {
	if rec, ok := l.Diary.Get(event); ok {
		if rec.Request == nil {
			return ErrInvalid
		}
		var pictures []string
		if all := rec.Request.Args["pictures"]; all != "" {
			pictures = strings.Split(all, "\n")
		}
		// The same words go to the same assistant, whoever is the main one by now.
		who, chosen := rec.Request.Args["assistant"], rec.Request.Args["chat"]
		if who == "" && chosen == "" {
			who = memo.Own // from before there were others
		}
		_, err := l.begin(wish{ask: rec.Request.Reason, pictures: pictures, only: chosen != "", in: func() (string, string) {
			if chosen != "" {
				return chosen, ""
			}
			if chat := l.goesOn(); l.circle.same(l.last.Assistant, who) {
				return chat, who
			}
			return "", who
		}})
		return err
	}
	ctx, cancel := context.WithTimeout(l.ctx, busLimit)
	defer cancel()
	_, err := l.System.Retry(ctx, event)
	return fail(err)
}

// Cancel implements Source: it stops the running request, or an event of haled.
func (l *Live) Cancel(event string) error {
	l.mu.Lock()
	r := l.req
	mine := r != nil && r.id == event
	var waiting []api.Pending
	if mine {
		waiting = l.mine()
	}
	l.mu.Unlock()
	if mine {
		r.stop(errStopped)
		ctx, cancel := context.WithTimeout(l.ctx, busLimit)
		defer cancel()
		for _, p := range waiting { // nobody wants it any more
			if err := l.System.Cancel(ctx, p.ID); err != nil {
				l.Log.Warn("what the stopped request asked for cannot be withdrawn", "error", err)
			}
		}
		return nil
	}
	if _, ok := l.Diary.Get(event); ok {
		return nil // it ended long ago
	}
	ctx, cancel := context.WithTimeout(l.ctx, busLimit)
	defer cancel()
	return fail(l.System.Cancel(ctx, event))
}

// Decide implements Source.
func (l *Live) Decide(id string, allow bool) error {
	l.mu.Lock()
	r := l.req
	own := r.running() && r.question != nil && r.question.id == id
	l.mu.Unlock()
	switch {
	case own:
		c := l.link.now()
		if c == nil {
			return ErrNotReady
		}
		ctx, cancel := context.WithTimeout(l.ctx, busLimit)
		defer cancel()
		if err := c.Permit(ctx, id, allow); err != nil {
			return err
		}
		l.change(func() {
			if r.question != nil && r.question.id == id {
				r.question = nil
			}
		})
		return nil
	case !l.waits(id):
		return ErrUnknown
	case allow: // only the approval screen approves
		return l.OpenApproval()
	}
	ctx, cancel := context.WithTimeout(l.ctx, busLimit)
	defer cancel()
	return fail(l.System.Cancel(ctx, id))
}

// OpenApproval implements Source.
func (l *Live) OpenApproval() error {
	ctx, cancel := context.WithTimeout(l.ctx, busLimit)
	defer cancel()
	return fail(l.System.ShowApproval(ctx))
}
