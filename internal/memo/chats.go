package memo

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Chat is one conversation with the assistant.
type Chat struct {
	ID        string
	Title     string // empty as long as it has no name of its own
	Assistant string // who answers in it
	Messages  int
	Changed   time.Time // to the minute
}

// Said is a message of a chat.
type Said struct {
	Mine     bool // the assistant said it
	Text     string
	Time     time.Time // zero when nobody knows
	Pictures []string  // where the assistant keeps them, for Client.Picture
	Steps    []Step    // on the way to an answer
}

const (
	maxChats   = 16 << 20
	maxHistory = 64 << 20 // with everything that tools have found
	maxText    = 64 << 10 // of one message
)

// ErrNoChat means that a chat is not there, or not any more.
var ErrNoChat = errors.New("there is no such chat")

// missing recognises the ways in which the assistant says that it does not know a
// chat. In the middle of a stream it only has a sentence for that.
func missing(err error, chat string) error {
	var status *StatusError
	var remote *RemoteError
	switch {
	case errors.As(err, &status) && status.Code == http.StatusNotFound,
		errors.As(err, &status) && strings.Contains(status.Text, "session not found"):
		return errors.Join(ErrNoChat, err)
	case errors.As(err, &remote):
		if about, ok := strings.CutSuffix(strings.TrimSpace(remote.Text), chat); ok &&
			(strings.Contains(about, "sohbet bulunamadı") || strings.Contains(about, "chat not found")) {
			return errors.Join(ErrNoChat, err)
		}
	}
	return err
}

// list fetches an array and hands over its elements while they come. The assistant
// says null for an empty one.
func (c *Client) list(ctx context.Context, path string, most int64, one func(*json.Decoder) error) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	d := json.NewDecoder(io.LimitReader(resp.Body, most))
	begin, err := d.Token()
	if err != nil || begin == nil {
		return err
	}
	if begin != json.Delim('[') {
		return errors.New("the assistant sent no list")
	}
	for d.More() {
		if err := one(d); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

// Chats lists all chats.
func (c *Client) Chats(ctx context.Context) ([]Chat, error) {
	var all []Chat
	err := c.list(ctx, "/api/chats", maxChats, func(d *json.Decoder) error {
		var one struct {
			ID        string `json:"id"`
			Title     string `json:"title"`
			Updated   string `json:"updated_at"`
			Messages  int    `json:"msg_count"`
			Assistant string `json:"assistant"`
		}
		if err := d.Decode(&one); err != nil {
			return err
		}
		if one.Title == "New Chat" || one.Title == "Agent Chat" { // how it calls those without a name
			one.Title = ""
		}
		at, _ := time.ParseInLocation("2006-01-02 15:04", one.Updated, time.Local)
		if one.ID != "" {
			all = append(all, Chat{ID: one.ID, Title: one.Title, Assistant: cmp.Or(one.Assistant, Own), Messages: one.Messages, Changed: at})
		}
		return nil
	})
	return all, err
}

// History returns the last messages of a chat, the oldest of them first.
func (c *Client) History(ctx context.Context, chat string, most int) ([]Said, error) {
	var all []Said
	err := c.list(ctx, "/api/messages?chat_id="+url.QueryEscape(chat), maxHistory, func(d *json.Decoder) error {
		var one struct {
			Role    string            `json:"role"`
			Content string            `json:"content"`
			Image   string            `json:"image_path"`
			More    []string          `json:"more_images"`
			Sent    string            `json:"sent_at"`
			Events  []json.RawMessage `json:"agent_events"`
		}
		if err := d.Decode(&one); err != nil {
			return err
		}
		if one.Role != "user" && one.Role != "assistant" {
			return nil
		}
		at, _ := time.Parse(time.RFC3339, one.Sent)
		if len(one.Content) > maxText {
			one.Content = strings.ToValidUTF8(one.Content[:maxText], "") + "…"
		}
		if len(all) == most {
			all = slices.Delete(all, 0, 1)
		}
		all = append(all, Said{Mine: one.Role == "assistant", Text: one.Content, Time: at, Pictures: pictures(one.Image, one.More), Steps: steps(one.Events)})
		return nil
	})
	return all, missing(err, chat)
}

func pictures(first string, more []string) []string {
	return slices.DeleteFunc(append([]string{first}, more...), func(p string) bool { return p == "" })
}

// steps puts together what the events of an answer say about each step.
func steps(events []json.RawMessage) []Step {
	known := map[string]Step{}
	var order []string
	for _, raw := range events {
		var e event
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		if s, ok := e.take(known); ok && !slices.Contains(order, s.ID) {
			order = append(order, s.ID)
		}
	}
	all := make([]Step, len(order))
	for i, id := range order {
		all[i] = known[id]
	}
	return all
}

// DeleteChat removes a chat for good, and stops what is being done in it.
func (c *Client) DeleteChat(ctx context.Context, chat string) error {
	return missing(c.call(ctx, "/api/chats/delete", map[string]string{"id": chat}, nil), chat)
}
