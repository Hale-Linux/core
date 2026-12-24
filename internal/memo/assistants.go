package memo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Own is the id of the assistant itself among those that it can run.
const Own = "memo"

// Assistant is one that answers in a chat: Memo, or another one that it runs.
type Assistant struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"` // ready, sign-in, missing
	// Away is set for one that Memo does not name any more.
	Away bool `json:"-"`
}

// ErrAssistant means that the assistant of a chat cannot be used now: nobody is
// signed in, or it is not installed.
var ErrAssistant = errors.New("this assistant cannot be used now")

// Sentence is what the assistant says in err to the person, or empty.
func Sentence(err error) string {
	var status *StatusError
	var remote *RemoteError
	var said struct {
		Error string `json:"error"`
	}
	switch {
	case errors.As(err, &remote):
		return remote.Text
	case errors.As(err, &status) && json.Unmarshal([]byte(status.Text), &said) == nil:
		return said.Error
	}
	return ""
}

// unusable are the codes for that.
func unusable(code string) bool {
	return code == "assistant_not_ready" || code == "assistant_unknown"
}

// refused recognises an answer that says so.
func refused(err error) error {
	var status *StatusError
	var said struct {
		Code string `json:"error_code"`
	}
	if errors.As(err, &status) && json.Unmarshal([]byte(status.Text), &said) == nil && unusable(said.Code) {
		return errors.Join(ErrAssistant, err)
	}
	return err
}

// Assistants lists who can answer. A Memo from before there were others knows only
// itself.
func (c *Client) Assistants(ctx context.Context) ([]Assistant, error) {
	var all []Assistant
	err := c.list(ctx, "/api/assistants", maxReply, func(d *json.Decoder) error {
		var one Assistant
		if err := d.Decode(&one); err != nil {
			return err
		}
		all = append(all, one)
		return nil
	})
	var status *StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return nil, nil
	}
	return all, err
}

// NewChat opens a chat with an assistant. The window keeps showing what it shows.
func (c *Client) NewChat(ctx context.Context, assistant string) (string, error) {
	wish := map[string]any{"activate": false}
	if assistant != Own {
		wish["assistant"] = assistant
	}
	var chat struct {
		ID string `json:"id"`
	}
	if err := c.call(ctx, "/api/chats/new", wish, &chat); err != nil {
		return "", refused(err)
	}
	if strings.TrimSpace(chat.ID) == "" {
		return "", errors.New("the assistant opened no chat")
	}
	return chat.ID, nil
}
