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
	return l.begin(wish{ask: rest, in: func() (string, string) {
		if word && l.last.Chat != "" {
			return l.last.Chat, l.last.Assistant
		}
		chat := l.goesOn()
		if chat != "" {
			return chat, l.last.Assistant
		}
		return "", l.circle.Main
	}})
}

// AskIn implements Source.
func (l *Live) AskIn(chat, ask string, pictures []string) (string, error) {
	if chat != "" && !chatID.MatchString(chat) {
		return "", ErrUnknown
	}
	return l.begin(wish{ask: l.about(ask, pictures), pictures: pictures, only: chat != "", in: func() (string, string) {
		switch chat {
		case "":
			return "", l.circle.Main
		case l.last.Chat:
			return chat, l.last.Assistant
		}
		return chat, ""
	}})
}

// AskWith implements Source.
func (l *Live) AskWith(assistant, ask string, pictures []string) (string, error) {
	l.mu.Lock()
	known := l.assistant(assistant) != nil
	l.mu.Unlock()
	if !known {
		return "", ErrUnknown
	}
	return l.begin(wish{ask: l.about(ask, pictures), pictures: pictures, in: func() (string, string) { return "", assistant }})
}

// about is what a person asks, also when they only show something.
func (l *Live) about(ask string, pictures []string) string {
	if ask = strings.TrimSpace(ask); ask == "" && len(pictures) > 0 {
		return words.LookAtIt.In(l.Lang)
	}
	return ask
}

// wish is a request that has not begun.
type wish struct {
	ask      string
	pictures []string
	// in says in which chat and who answers there, with the lock held. Without a chat
	// a new one begins; without an assistant the chat has to tell.
	in   func() (chat, assistant string)
	only bool // no other chat will do
}

// begin starts a request.
func (l *Live) begin(w wish) (string, error) {
	switch {
	case w.ask == "":
		return "", ErrInvalid
	case len(w.ask) > MaxAsk:
		return "", ErrTooLong
	}
	files, err := attach(w.pictures)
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
	chat, assistant := w.in()
	if !there(l.Place.Setup) || l.over || !l.model.Configured && (assistant == memo.Own || len(l.circle.Others) == 0) {
		l.mu.Unlock()
		files.close()
		return "", ErrNotReady
	}
	ctx, stop := context.WithCancelCause(l.ctx)
	r := &request{id: id.New(), ask: w.ask, chat: chat, assistant: assistant, only: w.only, paths: w.pictures, files: files, began: l.Now(), state: Working, doing: doing, stop: stop, over: make(chan struct{})}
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
	err = l.turnedAway(r, err)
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
	if err := l.mayAnswer(ctx, c, r); err != nil {
		return "", err
	}
	if r.chat != "" {
		l.isIn(r, r.chat)
		answer, err := c.Send(ctx, r.chat, r.ask, r.files, hearing{l, r})
		refused := (*memo.StatusError)(nil)
		if r.only || errors.Is(err, memo.ErrAssistant) || !errors.As(err, &refused) && !errors.Is(err, memo.ErrNoChat) {
			return answer, err
		}
		l.Log.Info("the last chat cannot go on, a new one begins with the same assistant", "error", err)
	}
	chat, err := c.NewChat(ctx, r.assistant)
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
			*t = talk{Chat: chat, Title: text.Clean(r.ask, 60), Assistant: r.assistant} // until the assistant finds a better one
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
		kind, r.state, r.answer = KindError, cancelled, why(err, l.Lang, r.name)
	default:
		kind, r.state, r.answer = KindError, Failed, why(err, l.Lang, r.name)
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
	args := map[string]string{"assistant": r.assistant}
	if r.assistant == "" { // then only the chat can tell
		args["chat"] = r.chat
	}
	if len(r.paths) > 0 {
		args["pictures"] = strings.Join(r.paths, "\n")
	}
	rec.Request.Args = args
	l.mu.Unlock()
	if err := l.Diary.Put(rec); err != nil {
		l.Log.Error("the diary of requests cannot be written", "error", err)
	}
	poke(l.flow)
}
