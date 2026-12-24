package memo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// States of a step.
const (
	StepWorking = "working"
	StepWaiting = "waiting"
	StepDone    = "done"
	StepFailed  = "failed"
	StepRefused = "refused"
)

// Step is one use of a tool on the way to an answer.
type Step struct {
	ID     string
	State  string
	Found  string // one sentence about what it brought to light; it can come later
	Tool   string
	Action string // of the system tools
	Args   string // JSON
	// Ask is set when the assistant itself wants to know whether it may do this.
	// It is the id for Permit.
	Ask string
}

// ErrSilent means that the assistant stopped in the middle without a word.
var ErrSilent = errors.New("the assistant has gone silent")

// silence is how long the assistant may say nothing. While it works it says at
// least every ten seconds that it is still there.
var silence = 90 * time.Second

// Listener hears how a request goes on. Its methods are called one at a time.
type Listener interface {
	// Text is the next piece of the answer, Thought of what goes through its mind.
	Text(piece string)
	Thought(piece string)
	// Aside says that the pieces so far were said on the way and are not the answer.
	Aside()
	Step(Step)
}

// RemoteError is what the assistant says when a request fails, for the log.
type RemoteError struct{ Text string }

func (e *RemoteError) Error() string { return e.Text }

type chunk struct {
	Content  string `json:"content"`
	Thinking string `json:"thinking"`
	Done     bool   `json:"done"`
	Error    string `json:"error"`
	Reason   string `json:"finish_reason"`
	Code     string `json:"error_code"`
}

type event struct {
	Type    string          `json:"type"`
	Request string          `json:"request_id"`
	Tool    string          `json:"tool"`
	Args    json.RawMessage `json:"args"` // an object; action and arguments of the system tools side by side
	Content string          `json:"content"`
	Step    *struct {
		ID    string `json:"id"`
		State string `json:"state"`
		Found string `json:"found"`
	} `json:"step"`
}

// Send asks for something, with pictures if there are any, and returns the whole
// answer. Ending ctx stops the work.
func (c *Client) Send(ctx context.Context, chat, message string, pictures []File, l Listener) (string, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	quiet := time.AfterFunc(silence, func() { cancel(ErrSilent) })
	defer quiet.Stop()
	resp, err := c.ask(ctx, chat, message, pictures)
	if err == nil {
		defer resp.Body.Close()
		r := reading{l: l, steps: map[string]Step{}}
		err = events(resp.Body, func(raw []byte) error {
			quiet.Reset(silence)
			return r.hear(raw)
		})
		if errors.Is(err, errEnd) {
			return r.said, nil
		}
	}
	if ctx.Err() != nil {
		err = context.Cause(ctx)
		late, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if stopErr := c.Stop(late, chat); stopErr != nil {
			err = fmt.Errorf("%w (and it may go on: %w)", err, stopErr)
		}
	}
	return "", missing(refused(err), chat)
}

// reading is one answer on its way. The assistant sends the answer up to three
// times: in pieces while the model is writing, and then the whole of it twice, as
// text and as an event, in either order.
type reading struct {
	l     Listener
	said  string // what counts as the answer so far
	whole bool   // text repeats what was said, it is not the next piece
	again string // the repetition so far
	steps map[string]Step
}

func (r *reading) hear(raw []byte) error {
	var c chunk
	if json.Unmarshal(raw, &c) != nil {
		return nil // not one of ours
	}
	switch {
	case unusable(c.Code):
		return errors.Join(ErrAssistant, &RemoteError{c.Error})
	case c.Error != "":
		return &RemoteError{c.Error}
	case c.Reason == "agent_event":
		r.event(c.Content)
	case c.Reason == "" || c.Done:
		if c.Thinking != "" {
			r.l.Thought(c.Thinking)
		}
		if !r.whole {
			r.piece(c.Content)
		} else if r.again += c.Content; !strings.HasPrefix(r.said, r.again) {
			r.is(r.again)
		}
	}
	if c.Done {
		return errEnd
	}
	return nil
}

func (r *reading) piece(s string) {
	if s != "" {
		r.said += s
		r.l.Text(s)
	}
}

// is puts the complete answer in the place of its pieces. Usually they say the
// same and nothing has to be repeated.
func (r *reading) is(s string) {
	if strings.TrimSpace(s) == strings.TrimSpace(r.said) {
		return
	}
	if rest, ok := strings.CutPrefix(s, r.said); ok {
		r.piece(rest)
		return
	}
	r.aside()
	r.piece(s)
}

func (r *reading) aside() {
	if r.said != "" {
		r.said = ""
		r.l.Aside()
	}
}

func (r *reading) event(raw string) {
	var e event
	if json.Unmarshal([]byte(raw), &e) != nil {
		return
	}
	switch e.Type {
	case "narration_delta": // only the end of the step tells whether this is the answer
		r.whole, r.again = true, ""
		r.piece(e.Content)
	case "narration":
		r.aside()
		r.whole, r.again = false, ""
	case "final_response":
		if e.Content != "" {
			r.whole = true
			r.is(e.Content)
		}
	}
	if s, ok := e.take(r.steps); ok {
		r.l.Step(s)
	}
}

// take adds what an event says about a step to the steps that are known.
func (e event) take(steps map[string]Step) (Step, bool) {
	if e.Step == nil || e.Step.ID == "" {
		return Step{}, false
	}
	s := steps[e.Step.ID]
	s.ID, s.State, s.Ask = e.Step.ID, e.Step.State, ""
	if e.Step.Found != "" {
		s.Found = e.Step.Found
	}
	if e.Tool != "" {
		s.Tool = e.Tool
	}
	if len(e.Args) > 0 {
		s.Args = string(e.Args)
		var args struct {
			Action string `json:"action"`
		}
		if json.Unmarshal(e.Args, &args) == nil {
			s.Action = args.Action
		}
	}
	if e.Type == "permission_request" {
		s.Ask = e.Request
	}
	steps[s.ID] = s
	return s, true
}
