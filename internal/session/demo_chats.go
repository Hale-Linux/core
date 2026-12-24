package session

import (
	"slices"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/words"
)

// ScriptChat is a chat that is there from the beginning.
type ScriptChat struct {
	ID       string          `json:"id"`
	Title    text.T          `json:"title"`
	Ago      string          `json:"ago"` // when the last message came; the others are a minute apart
	Messages []ScriptMessage `json:"messages"`
}

// ScriptMessage is a message in both languages.
type ScriptMessage struct {
	From     string       `json:"from"` // you, memo
	Text     text.T       `json:"text"`
	Pictures []string     `json:"pictures"`
	Steps    []ScriptStep `json:"steps"`
}

func (d *Demo) chat(c ScriptChat) api.History {
	ago, _ := time.ParseDuration(c.Ago)
	last := d.now().Add(-ago)
	h := api.History{ID: orElse(c.ID, id.New()), Title: c.Title.In(d.lang), Messages: []api.Message{}}
	for i, m := range c.Messages {
		one := api.Message{From: orElse(m.From, api.FromPerson), Text: m.Text.In(d.lang), Pictures: append([]string{}, m.Pictures...), Steps: []api.Step{},
			Time: last.Add(time.Duration(i+1-len(c.Messages)) * time.Minute).UnixMilli()}
		for _, s := range m.Steps {
			one.Steps = append(one.Steps, api.Step{Name: s.Name.In(d.lang), Found: s.Found.In(d.lang), State: orElse(s.State, done)})
		}
		h.Messages = append(h.Messages, one)
	}
	return h
}

// find returns the place of a chat, or -1. The caller holds the lock.
func (d *Demo) find(chat string) int {
	return slices.IndexFunc(d.chats, func(h api.History) bool { return h.ID == chat })
}

func (d *Demo) title(chat string) string {
	if i := d.find(chat); i >= 0 {
		return d.chats[i].Title
	}
	return words.NewChat.In(d.lang)
}

// keep moves the request that ends now into its chat. The caller holds the lock.
func (d *Demo) keep() {
	now, c := d.now().UnixMilli(), d.current
	h := api.History{ID: c.Chat, Title: text.Clean(c.Ask, 60)}
	if i := d.find(c.Chat); i >= 0 {
		h = d.chats[i]
		d.chats = slices.Delete(slices.Clone(d.chats), i, i+1)
	}
	h.Messages = append(slices.Clone(h.Messages),
		api.Message{From: api.FromPerson, Text: c.Ask, Time: now, Pictures: []string{}, Steps: []api.Step{}},
		api.Message{From: api.FromMemo, Text: c.Answer, Time: now, Pictures: []string{}, Steps: slices.Clone(c.Steps)})
	d.chats = append([]api.History{h}, d.chats...)
	d.view.ChatTitle = h.Title
}

// AskIn implements Source.
func (d *Demo) AskIn(chat, ask string, pictures []string) (string, error) {
	if ask = strings.TrimSpace(ask); ask == "" && len(pictures) > 0 {
		ask = words.LookAtIt.In(d.lang)
	}
	if ask == "" {
		return "", ErrInvalid
	}
	if d.script.OnAsk == "" {
		return "", ErrNotReady
	}
	return d.play(d.script.OnAsk, chat, ask), nil
}

// Chats implements Source.
func (d *Demo) Chats(limit int) ([]api.Chat, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []api.Chat{}
	for _, h := range d.chats[:min(limit, len(d.chats))] {
		if n := len(h.Messages); n > 0 {
			out = append(out, api.Chat{ID: h.ID, Title: h.Title, Time: h.Messages[n-1].Time, Messages: n, Current: h.ID == d.view.Chat})
		}
	}
	return out, nil
}

// History implements Source.
func (d *Demo) History(chat string) (api.History, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if i := d.find(chat); i >= 0 {
		return d.chats[i], nil
	}
	if d.current.ID != "" && chat == d.current.Chat {
		return api.History{ID: chat, Title: d.title(chat), Messages: []api.Message{}}, nil
	}
	return api.History{}, ErrUnknown
}

// OpenChat implements Source.
func (d *Demo) OpenChat(chat string) error {
	_, err := d.History(chat)
	return err
}

// DeleteChat implements Source.
func (d *Demo) DeleteChat(chat string) error {
	d.mu.Lock()
	i := d.find(chat)
	if i >= 0 {
		d.chats = slices.Delete(slices.Clone(d.chats), i, i+1)
	}
	if d.current.Chat == chat {
		d.current.Chat = ""
	}
	d.mu.Unlock()
	if i < 0 {
		return ErrUnknown
	}
	d.change("", func() {
		if d.view.Chat == chat {
			d.view.Chat, d.view.ChatTitle = "", ""
		}
	})
	d.out.ChatsChanged()
	return nil
}
