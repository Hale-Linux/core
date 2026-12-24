package session

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/memo"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/words"
)

// Ask implements Source.
func (l *Live) Ask(ask string) (string, error) {
	ask = strings.TrimSpace(ask)
	if len(ask) > MaxAsk {
		return "", ErrTooLong
	}
	rest, word := goOn(ask)
	if word && rest == "" {
		l.talked(func(t *talk) { t.Kept = t.Chat != "" })
		return "", nil
	}
	return l.begin(rest, nil, func() string {
		if word {
			return l.last.Chat
		}
		return l.goesOn()
	}, false)
}

// AskIn implements Source.
func (l *Live) AskIn(chat, ask string, pictures []string) (string, error) {
	if chat != "" && !chatID.MatchString(chat) {
		return "", ErrUnknown
	}
	if ask = strings.TrimSpace(ask); ask == "" && len(pictures) > 0 {
		ask = words.LookAtIt.In(l.Lang)
	}
	return l.begin(ask, pictures, func() string { return chat }, chat != "")
}

// begin starts a request. in says in which chat, with the lock held; only is set
// when no other one will do.
func (l *Live) begin(ask string, pictures []string, in func() string, only bool) (string, error) {
	switch {
	case ask == "":
		return "", ErrInvalid
	case len(ask) > MaxAsk:
		return "", ErrTooLong
	}
	files, err := attach(pictures)
	if err != nil {
		return "", err
	}
	doing := words.Thinking
	if l.link.now() == nil {
		doing = words.WakingUp
	}
	l.mu.Lock()
	if l.req.running() {
		l.mu.Unlock()
		files.close()
		return "", ErrBusy
	}
	if !l.model.Configured || !there(l.Place.Setup) || l.over {
		l.mu.Unlock()
		files.close()
		return "", ErrNotReady
	}
	ctx, stop := context.WithCancelCause(l.ctx)
	r := &request{id: id.New(), ask: ask, chat: in(), only: only, paths: pictures, files: files, began: l.Now(), state: Working, doing: doing, stop: stop, over: make(chan struct{})}
	r.pieces.out = func(kind, s string) { l.Out.Answered(r.id, kind, s) }
	l.req = r
	l.work.Go(func() { l.do(ctx, r) })
	l.mu.Unlock()
	poke(l.view)
	return r.id, nil
}

func (l *Live) do(ctx context.Context, r *request) {
	defer close(r.over)
	l.keep(r)
	answer, err := l.carry(ctx, r)
	r.files.close()
	if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	if l.ctx.Err() == nil { // otherwise the diary closes it at the next start
		l.finish(r, answer, err)
	}
	r.stop(nil)
}

// carry brings the request to the assistant and the answer back.
func (l *Live) carry(ctx context.Context, r *request) (string, error) {
	c, err := l.link.reach(ctx)
	if err != nil {
		return "", err
	}
	l.change(func() { r.doing = words.Thinking })
	if r.chat != "" {
		l.isIn(r, r.chat)
		answer, err := c.Send(ctx, r.chat, r.ask, r.files, hearing{l, r})
		refused := (*memo.StatusError)(nil)
		if r.only || !errors.As(err, &refused) && !errors.Is(err, memo.ErrNoChat) {
			return answer, err
		}
		l.Log.Info("the last chat cannot go on, a new one begins", "error", err)
	}
	chat, err := c.NewChat(ctx)
	if err != nil {
		return "", err
	}
	l.isIn(r, chat)
	return c.Send(ctx, chat, r.ask, r.files, hearing{l, r})
}

// isIn says to which chat a request belongs. That chat is the last one from now on,
// whatever happens to the request.
func (l *Live) isIn(r *request, chat string) {
	l.change(func() { r.chat = chat })
	l.talked(func(t *talk) {
		if t.Chat != chat {
			*t = talk{Chat: chat, Title: text.Clean(r.ask, 60)} // until the assistant finds a better one
		}
		t.Ended, t.Kept = 0, false
	})
	poke(l.talks)
}

// hearing takes in what the assistant says about a request.
type hearing struct {
	l *Live
	r *request
}

func (h hearing) Text(piece string) {
	first := false
	h.l.mu.Lock()
	first = h.r.answer == ""
	h.r.answer += piece
	h.r.doing = words.Answering
	h.l.mu.Unlock()
	h.r.pieces.add(KindText, piece)
	if first {
		poke(h.l.view)
	}
}

func (h hearing) Thought(piece string) { h.r.pieces.add(KindThinking, piece) }

func (h hearing) Aside() {
	h.l.change(func() { h.r.answer, h.r.doing = "", words.Thinking })
	h.r.pieces.send(KindText, "")
}

func (h hearing) Step(s memo.Step) {
	name, seen := "", false
	h.l.change(func() {
		name, seen = h.r.step(s, h.l.Now(), h.l.Lang)
		h.r.doing = words.Thinking
	})
	if !seen {
		return
	}
	h.r.pieces.send(KindStep, name)
	h.l.mu.Lock()
	question := h.r.question
	h.l.mu.Unlock()
	if s.Ask != "" && question != nil {
		h.l.later(h.l.Pace.NotSeen, func() { h.l.tellQuestion(h.r, question) })
	} else {
		h.l.forget(s.ID)
	}
}

// finish writes down how a request ended and tells the desktop.
func (l *Live) finish(r *request, answer string, err error) {
	kind := KindDone
	l.mu.Lock()
	r.ended, r.question, r.state, l.activity = l.Now(), nil, done, memo.Activity{}
	switch {
	case err == nil:
		if r.answer = strings.TrimSpace(answer); r.answer == "" {
			r.answer = words.Finished.In(l.Lang)
		}
	case errors.Is(err, errStopped):
		kind, r.state, r.answer = KindError, cancelled, why(err, l.Lang)
	default:
		kind, r.state, r.answer = KindError, Failed, why(err, l.Lang)
	}
	switch {
	case r.chat == "" || l.last.Chat != r.chat:
	case errors.Is(err, memo.ErrNoChat):
		l.last = talk{}
	default: // the two minutes begin
		l.last.Ended = r.ended.UnixMilli()
	}
	said := r.answer
	steps := slices.Clone(r.steps)
	l.mu.Unlock()
	l.keepTalk()
	if kind == KindError {
		l.Log.Warn("a request was not answered", "id", r.id, "error", err)
	}
	for _, s := range steps {
		l.forget(s.ID)
	}
	l.keep(r)
	poke(l.view)
	r.pieces.send(kind, said)
	l.untilNew()
	poke(l.talks)
	if r.state != cancelled {
		l.later(l.Pace.NotSeen, func() { l.tellEnd(r) })
	}
	l.later(l.Pace.Aftermath, func() { poke(l.view) })
	l.later(l.Pace.FailureShows, func() { poke(l.view) })
}

// keep writes a request into the diary, where the flow finds it.
func (l *Live) keep(r *request) {
	l.mu.Lock()
	e := api.Event{ID: r.id, Time: r.began.UnixMilli(), Actor: api.ActorMemo, UID: l.UID, Tool: api.ToolAsk,
		Title: text.Same(text.Clean(r.ask, 120)), Reason: quote(r.ask), State: api.StateRunning}
	switch r.state {
	case done:
		e.State, e.Detail = api.StateDone, text.Same(gist(r.answer, 200))
	case cancelled:
		// It ended the way the person wanted, and there is nothing to take back.
		e.State, e.Detail = api.StateDone, words.Cancelled
	case Failed:
		e.State, e.Detail = api.StateFailed, text.Same(text.Clean(r.answer, 300))
	}
	rec := journal.Record{Event: e, Request: &api.Request{Tool: api.ToolAsk, Reason: r.ask}}
	if len(r.paths) > 0 {
		rec.Request.Args = map[string]string{"pictures": strings.Join(r.paths, "\n")}
	}
	l.mu.Unlock()
	if err := l.Diary.Put(rec); err != nil {
		l.Log.Error("the diary of requests cannot be written", "error", err)
	}
	poke(l.flow)
}
