package session

import (
	"context"
	"time"
	"unicode/utf8"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/notify"
	"github.com/Hale-Linux/core/internal/text"
)

// Messages appear only when nobody looks at the desktop's own view of the matter:
// it reads Current when it shows it and something changes.

var (
	waitsMemo  = text.New("Memo onayını bekliyor", "Memo is waiting for your approval")
	waitsKnown = text.New("%s onayını bekliyor", "%s is waiting for your approval")
	waitsOther = text.New("Bir program onayını bekliyor", "A program is waiting for your approval")
	openIt     = text.New("Onay ekranını aç", "Open the approval screen")
	giveUp     = text.New("Vazgeç", "Cancel")
	allowIt    = text.New("İzin ver", "Allow")
	refuseIt   = text.New("İzin verme", "Don’t allow")
	inMemo     = text.New("Memo’da aç", "Open in Memo")
	againIt    = text.New("Yeniden dene", "Try again")
	inCenter   = text.New("Hale Merkezi’nde aç", "Open in Hale Center")
	restartIt  = text.New("Yeniden başlat", "Restart")
	centerName = text.New("Hale Merkezi", "Hale Center")
	tooLong    = text.New("Buraya sığmıyor, tamamı Memo’nun penceresinde.", "It does not fit here. All of it is in Memo’s window.")
	notWorked  = text.New("Olmadı: %s", "Didn’t work: %s")
)

// Programs that ask on behalf of a person who is looking: haled opens the approval
// screen for them by itself.
var direct = map[string]bool{"Hale": true, "Terminal (hale)": true}

// fromMemo reports whether the assistant asks, and not a program that is only
// called like it.
func fromMemo(p api.Pending) bool { return p.Asked.Known && p.Asked.Who == "Memo" }

// seen tells whether somebody has looked at the request since a moment.
func (l *Live) seen(since time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.looked.After(since)
}

// tell shows a message and reports whether it could. The desktop gets time to start
// before it answers: a message whose number is not known would stay, and its buttons
// would do nothing.
func (l *Live) tell(key string, m notify.Message, chosen func(action, token string)) bool {
	ctx, cancel := context.WithTimeout(l.ctx, 2*time.Minute)
	defer cancel()
	shown, err := l.Notices.Show(ctx, m, chosen)
	if err != nil {
		l.Log.Warn("a message cannot be shown", "error", err)
		return false
	}
	if key != "" {
		l.mu.Lock()
		l.notices[key] = shown
		l.mu.Unlock()
	}
	return true
}

// forget takes the message about something away.
func (l *Live) forget(key string) {
	l.mu.Lock()
	shown, ok := l.notices[key]
	delete(l.notices, key)
	l.mu.Unlock()
	if !ok {
		return
	}
	l.later(0, func() { // nothing waits for the desktop
		ctx, cancel := context.WithTimeout(l.ctx, busLimit)
		defer cancel()
		if err := l.Notices.Close(ctx, shown); err != nil {
			l.Log.Info("a message was gone already", "error", err)
		}
	})
}

func (l *Live) action(key string, label text.T) notify.Action {
	return notify.Action{Key: key, Label: label.In(l.Lang)}
}

func (l *Live) try(what string, do func() error) {
	if err := do(); err != nil {
		l.Log.Warn("a choice on a message had no effect", "choice", what, "error", err)
	}
}

// tellPending says that something waits for the approval screen.
func (l *Live) tellPending(p api.Pending) {
	if p.Asked.Known && direct[p.Asked.Who] || !l.waits(p.ID) || l.seen(time.UnixMilli(p.Created)) {
		return
	}
	title := waitsOther
	if fromMemo(p) {
		title = waitsMemo
		if name := text.Clean(p.Asked.Assistant, nameLength); name != "" {
			title = waitsKnown.With(name)
		}
	} else if p.Asked.Known {
		title = waitsKnown.With(p.Asked.Who)
	}
	l.tell(p.ID, notify.Message{Title: title.In(l.Lang), Text: p.Title.In(l.Lang), Stay: true,
		Actions: []notify.Action{l.action(notify.Default, openIt), l.action("open", openIt), l.action("no", giveUp)}},
		func(action, _ string) {
			if action == "no" {
				l.try(action, func() error { return l.Decide(p.ID, false) })
				return
			}
			l.try(action, l.OpenApproval)
		})
	if !l.waits(p.ID) { // decided while the message was on its way
		l.forget(p.ID)
	}
}

// newVersion is the message about a version of the system that waits for a restart.
const newVersion = "version"

// tellVersion says that a new version of the system waits. It stays until somebody
// has seen it: whoever restarts from here has the new version with one click.
func (l *Live) tellVersion(e api.Event) bool {
	from := notify.Sender{Name: centerName.In(l.Lang), Entry: "org.halelinux.center"}
	return l.tell(newVersion, notify.Message{From: from, Title: e.Title.In(l.Lang), Text: e.Detail.In(l.Lang), Stay: true,
		Actions: []notify.Action{l.action(notify.Default, inCenter), l.action("restart", restartIt)}},
		func(action, token string) {
			if action == "restart" {
				// The desktop's question has to start first, which a slow computer takes long for.
				ctx, cancel := context.WithTimeout(l.ctx, time.Minute)
				defer cancel()
				err := l.Restart(ctx)
				if err == nil {
					return
				}
				l.Log.Warn("the desktop cannot restart the computer", "error", err) // Hale Center can
			}
			ctx, cancel := context.WithTimeout(l.ctx, busLimit)
			defer cancel()
			l.try(action, func() error { return l.Center(ctx, "updates", token) })
		})
}

// legible is how long something may be to be allowed on a message, where the
// rest of a longer text might not be visible.
const legible = 160

// tellQuestion says that the assistant itself wants to know something.
func (l *Live) tellQuestion(r *request, q *question) {
	open := func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return r.question == q
	}
	if !open() || l.seen(q.asked) {
		return
	}
	m := notify.Message{Title: q.title.In(l.Lang), Text: q.about.In(l.Lang), Stay: true}
	fits := utf8.RuneCountInString(m.Text) <= legible
	// Plasma presses a button for any program that names its key. So the key of this
	// one differs each time, and the assistant cannot answer itself by guessing.
	yes := l.action("yes-"+id.New(), allowIt)
	if q.clear && fits {
		m.Actions = []notify.Action{yes, l.action("no", refuseIt)}
	} else { // nobody can say yes to what they do not see
		if !fits {
			m.Text = tooLong.In(l.Lang)
		}
		m.Actions = []notify.Action{l.action(notify.Default, inMemo), l.action("open", inMemo), l.action("no", refuseIt)}
	}
	l.tell(q.step, m, func(action, token string) {
		switch action {
		case yes.Key, "no":
			l.try(action, func() error { return l.Decide(q.id, action == yes.Key) })
		case notify.Default, "open":
			l.try(action, func() error { return l.openWindow(token) })
		}
	})
	if !open() {
		l.forget(q.step)
	}
}

// tellEnd says that a request has come to its end.
func (l *Live) tellEnd(r *request) {
	if l.seen(r.ended) {
		return
	}
	ask := text.Clean(r.ask, 80)
	if r.state == Failed {
		l.tell("", notify.Message{Title: notWorked.With(ask).In(l.Lang), Text: r.answer,
			Actions: []notify.Action{l.action("again", againIt)}}, func(action, _ string) {
			if action == "again" {
				l.try(action, func() error { return l.Retry(r.id) })
			}
		})
		return
	}
	l.tell("", notify.Message{Title: ask, Text: gist(r.answer, 280),
		Actions: []notify.Action{l.action(notify.Default, inMemo), l.action("open", inMemo)}},
		func(_, token string) { l.try("open", func() error { return l.openWindow(token) }) })
}
