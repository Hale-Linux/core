// Package system is the other end of haled's object on the system bus: what the
// session service, the hale command and the background units use.
package system

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/api"
)

// Errors of a call. Everything else is a surprise.
var (
	ErrUnknown = errors.New("nothing with this id")
	ErrAway    = errors.New("only somebody who sits at this computer can do that")
	ErrInvalid = errors.New("the request makes no sense")
	ErrMissing = errors.New("the system service is not there")
)

// Client calls haled. Its methods start it when it is not running, unless they
// say otherwise.
type Client struct{ conn *dbus.Conn }

// New uses a connection to the system bus.
func New(conn *dbus.Conn) *Client { return &Client{conn: conn} }

func (c *Client) call(ctx context.Context, flags dbus.Flags, out any, method string, args ...any) error {
	call := c.conn.Object(api.SystemName, api.SystemPath).CallWithContext(ctx, api.SystemName+"."+method, flags, args...)
	if e := (dbus.Error{}); errors.As(call.Err, &e) {
		switch strings.TrimPrefix(e.Name, api.SystemName+".Error.") {
		case "Unknown":
			return ErrUnknown
		case "NotAllowed":
			return ErrAway
		case "Invalid":
			return ErrInvalid
		case "org.freedesktop.DBus.Error.ServiceUnknown", "org.freedesktop.DBus.Error.NameHasNoOwner", "org.freedesktop.systemd1.NoSuchUnit":
			return ErrMissing
		}
	}
	if call.Err != nil || out == nil {
		return call.Err
	}
	if s, ok := out.(*string); ok {
		return call.Store(s)
	}
	var raw string
	if err := call.Store(&raw); err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), out)
}

// Events lists what happened, newest first.
func (c *Client) Events(ctx context.Context, limit int, before int64) ([]api.Event, error) {
	var events []api.Event
	err := c.call(ctx, 0, &events, "ListEvents", uint32(max(limit, 0)), before)
	return events, err
}

// Pending lists what waits for approval. It does not start haled: when that is
// not running, nothing waits.
func (c *Client) Pending(ctx context.Context) ([]api.Pending, error) {
	var items []api.Pending
	err := c.call(ctx, dbus.FlagNoAutoStart, &items, "ListPending")
	if errors.Is(err, ErrMissing) {
		return nil, nil
	}
	return items, err
}

// Execute asks for one typed action.
func (c *Client) Execute(ctx context.Context, req api.Request) (a api.Answer, err error) {
	raw, err := json.Marshal(req)
	if err == nil {
		err = c.call(ctx, 0, &a, "Execute", string(raw))
	}
	return a, err
}

// Undo takes an event back.
func (c *Client) Undo(ctx context.Context, event string) (a api.Answer, err error) {
	err = c.call(ctx, 0, &a, "Undo", event)
	return a, err
}

// Retry asks once more for something that failed or was refused.
func (c *Client) Retry(ctx context.Context, event string) (a api.Answer, err error) {
	err = c.call(ctx, 0, &a, "Retry", event)
	return a, err
}

// Mode returns how much may be done without asking.
func (c *Client) Mode(ctx context.Context) (mode string, err error) {
	err = c.call(ctx, 0, &mode, "GetMode")
	return mode, err
}

// SetMode changes it.
func (c *Client) SetMode(ctx context.Context, mode string) (a api.Answer, err error) {
	err = c.call(ctx, 0, &a, "SetMode", mode)
	return a, err
}

// SetMood says whether the desktop of whoever calls is dark or bright.
func (c *Client) SetMood(ctx context.Context, mood string) error {
	return c.call(ctx, 0, nil, "SetMood", mood)
}

// Cancel withdraws a request or stops it.
func (c *Client) Cancel(ctx context.Context, event string) error {
	return c.call(ctx, 0, nil, "Cancel", event)
}

// ShowApproval opens the approval screen.
func (c *Client) ShowApproval(ctx context.Context) error {
	return c.call(ctx, 0, nil, "ShowApproval")
}

// Lockdown is the emergency brake.
func (c *Client) Lockdown(ctx context.Context) error { return c.call(ctx, 0, nil, "Lockdown") }

// Watch reports the names of haled's signals until ctx ends. It does not start
// haled. When haled comes or goes, that is reported as "Owner".
func (c *Client) Watch(ctx context.Context, heard func(name string, count uint32)) error {
	signals := make(chan *dbus.Signal, 64)
	rules := [][]dbus.MatchOption{
		{dbus.WithMatchSender(api.SystemName), dbus.WithMatchInterface(api.SystemName), dbus.WithMatchObjectPath(api.SystemPath)},
		{dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, api.SystemName)},
	}
	c.conn.Signal(signals)
	for _, r := range rules {
		if err := c.conn.AddMatchSignalContext(ctx, r...); err != nil {
			c.conn.RemoveSignal(signals)
			return err
		}
	}
	go func() {
		defer func() {
			c.conn.RemoveSignal(signals)
			for _, r := range rules {
				_ = c.conn.RemoveMatchSignal(r...)
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case s, ok := <-signals:
				if !ok {
					return
				}
				name, count := "", uint32(0)
				if s.Path == api.SystemPath {
					name, ok = strings.CutPrefix(s.Name, api.SystemName+".")
				} else if s.Name == "org.freedesktop.DBus.NameOwnerChanged" && len(s.Body) > 0 && s.Body[0] == api.SystemName {
					name = "Owner"
				}
				if !ok || name == "" {
					continue
				}
				if name == "PendingChanged" && len(s.Body) > 0 {
					count, _ = s.Body[0].(uint32)
				}
				heard(name, count)
			}
		}
	}()
	return nil
}

// Finish asks for an action and waits until it has come to its end. When there
// was nothing to do, or it was refused at once, the event may have no id.
func (c *Client) Finish(ctx context.Context, req api.Request) (api.Event, error) {
	a, err := c.Execute(ctx, req)
	if err != nil {
		return api.Event{}, err
	}
	if a.SnapshotID == "" {
		state := map[string]string{api.StatusOK: api.StateDone, api.StatusDenied: api.StateRefused}[a.Status]
		if state == "" {
			state = api.StateFailed
		}
		return api.Event{State: state, Detail: a.Text}, nil
	}
	return c.Follow(ctx, a.SnapshotID, func(api.Event) {})
}

// Follow tells how an event goes on until it has come to its end, and returns it.
func (c *Client) Follow(ctx context.Context, id string, tell func(api.Event)) (api.Event, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	news := make(chan struct{}, 1)
	if err := c.Watch(ctx, func(string, uint32) {
		select {
		case news <- struct{}{}:
		default:
		}
	}); err != nil {
		return api.Event{}, err
	}
	// A signal can be missed, a look now and then cannot.
	now := time.NewTicker(5 * time.Second)
	defer now.Stop()
	var last api.Event
	for {
		events, err := c.Events(ctx, 100, 0)
		if err != nil {
			return last, err
		}
		found := false
		for _, e := range events {
			if e.ID == id {
				found = true
				if !reflect.DeepEqual(e, last) {
					last = e
					tell(e)
				}
			}
		}
		if !found {
			return last, ErrUnknown
		}
		if last.State != api.StateWaiting && last.State != api.StateRunning {
			return last, nil
		}
		select {
		case <-news:
		case <-now.C:
		case <-ctx.Done():
			return last, ctx.Err()
		}
	}
}
