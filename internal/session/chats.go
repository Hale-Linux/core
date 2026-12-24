package session

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/memo"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/words"
)

const (
	titleLength = 120 // of a chat
	historySize = 100 // messages
	// chatLimit is for one look at the chats, with starting the assistant. Whoever
	// calls over the bus waits 25 seconds.
	chatLimit = 22 * time.Second
)

// awake returns Memo for a look at what it has, and starts it if it has to.
func (l *Live) awake(ctx context.Context) (*memo.Client, error) {
	l.mu.Lock()
	usable := !l.over && (l.model.Configured || len(l.circle.Others) > 0) // it runs others without a model of its own
	l.mu.Unlock()
	if !usable || !there(l.Place.Setup) {
		return nil, ErrNotReady
	}
	c, err := l.link.reach(ctx)
	if err != nil {
		return nil, errors.Join(ErrNotReady, err)
	}
	return c, nil
}

// Chats implements Source.
func (l *Live) Chats(limit int) ([]api.Chat, error) {
	ctx, cancel := context.WithTimeout(l.ctx, chatLimit)
	defer cancel()
	c, err := l.awake(ctx)
	if err != nil {
		return nil, err
	}
	all, err := c.Chats(ctx)
	if err != nil {
		return nil, err
	}
	l.learn(all)
	l.mu.Lock()
	current := l.goesOn()
	l.mu.Unlock()
	all = slices.DeleteFunc(all, func(c memo.Chat) bool { return c.Messages == 0 })
	slices.SortStableFunc(all, func(a, b memo.Chat) int { return b.Changed.Compare(a.Changed) })
	out := []api.Chat{}
	for _, c := range all[:min(limit, len(all))] {
		out = append(out, api.Chat{ID: c.ID, Title: l.title(c.Title), Time: unixMilli(c.Changed), Messages: c.Messages, Current: c.ID == current, Assistant: c.Assistant})
	}
	return out, nil
}

func (l *Live) title(s string) string {
	if s = text.Clean(s, titleLength); s != "" {
		return s
	}
	return words.NewChat.In(l.Lang)
}

func unixMilli(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// History implements Source.
func (l *Live) History(chat string) (api.History, error) {
	if !chatID.MatchString(chat) {
		return api.History{}, ErrUnknown
	}
	ctx, cancel := context.WithTimeout(l.ctx, chatLimit)
	defer cancel()
	c, err := l.awake(ctx)
	if err != nil {
		return api.History{}, err
	}
	// Two more, because the running request is not shown.
	said, err := c.History(ctx, chat, historySize+2)
	if err != nil {
		return api.History{}, gone(err)
	}
	h := api.History{ID: chat, Title: l.title(""), Assistant: memo.Own, Messages: []api.Message{}}
	if all, err := c.Chats(ctx); err == nil {
		if i := slices.IndexFunc(all, func(c memo.Chat) bool { return c.ID == chat }); i >= 0 {
			h.Title, h.Assistant = l.title(all[i].Title), all[i].Assistant
		}
	}
	said = l.settled(chat, said)
	said = said[max(0, len(said)-historySize):]
	pictures := l.album.fetch(ctx, c, said)
	for _, s := range said {
		m := api.Message{From: api.FromPerson, Text: s.Text, Time: unixMilli(s.Time), Pictures: []string{}, Steps: []api.Step{}}
		if s.Mine {
			m.From = api.FromMemo
		}
		for _, path := range s.Pictures {
			if file := pictures[path]; file != "" {
				m.Pictures = append(m.Pictures, file)
			}
		}
		for _, step := range s.Steps {
			m.Steps = append(m.Steps, ended(shown(step, l.Lang), l.Lang))
		}
		h.Messages = append(h.Messages, m)
	}
	return h, nil
}

// settled leaves out the running request, which Current has.
func (l *Live) settled(chat string, said []memo.Said) []memo.Said {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.req
	if !r.running() || r.chat != chat {
		return said
	}
	began := r.began.Add(-time.Second).Truncate(time.Second) // the assistant writes whole seconds
	for i, s := range slices.Backward(said) {
		if !s.Mine && strings.TrimSpace(s.Text) == r.ask && !s.Time.Before(began) {
			return said[:i]
		}
	}
	return said
}

// gone translates what the assistant says about a chat that it does not have.
func gone(err error) error {
	if errors.Is(err, memo.ErrNoChat) {
		return errors.Join(ErrUnknown, err)
	}
	return err
}

// OpenChat implements Source.
func (l *Live) OpenChat(chat string) error {
	if !chatID.MatchString(chat) {
		return ErrUnknown
	}
	return l.window(chat, "")
}

// DeleteChat implements Source. What is being done in the chat ends before.
func (l *Live) DeleteChat(chat string) error {
	if !chatID.MatchString(chat) {
		return ErrUnknown
	}
	ctx, cancel := context.WithTimeout(l.ctx, chatLimit)
	defer cancel()
	c, err := l.awake(ctx)
	if err != nil {
		return err
	}
	l.mu.Lock()
	r := l.req
	busy := r.running() && r.chat == chat
	l.mu.Unlock()
	if busy {
		if err := l.Cancel(r.id); err != nil {
			return err
		}
		select {
		case <-r.over:
		case <-ctx.Done():
			return ErrBusy
		}
	}
	if err := c.DeleteChat(ctx, chat); err != nil && !errors.Is(err, memo.ErrNoChat) {
		return err
	} else if err != nil {
		l.lost(chat)
		return gone(err)
	}
	l.lost(chat)
	return nil
}

// lost forgets a chat that is not there any more.
func (l *Live) lost(chat string) {
	l.talked(func(t *talk) {
		if t.Chat == chat {
			*t = talk{}
		}
	})
	l.album.clear()
	poke(l.talks)
}
