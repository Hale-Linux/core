package server

import (
	"context"
	_ "embed" // the interface description is served and installed from one file
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/dbusx"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/grants"
	"github.com/Hale-Linux/core/internal/mood"
	"github.com/Hale-Linux/core/internal/text"
)

//go:embed org.halelinux.System1.xml
var interfaceXML string

// busWait is how calls on the bus wait. Whoever calls has a window or a line in a
// terminal that wants to say something soon, and follows the event afterwards.
var busWait = engine.Wait{Hold: 3 * time.Second, Fresh: true, Asked: true}

// Bus is the object on the system bus.
type Bus struct {
	server *Server
	conn   *dbus.Conn
}

// ServeBus exports the object and takes the name.
func (s *Server) ServeBus(conn *dbus.Conn) error {
	b := &Bus{server: s, conn: conn}
	if err := conn.Export(methods{b}, api.SystemPath, api.SystemName); err != nil {
		return err
	}
	if err := dbusx.ExportIntrospection(conn, api.SystemPath, interfaceXML); err != nil {
		return err
	}
	s.mu.Lock()
	s.bus = b
	s.mu.Unlock()
	reply, err := conn.RequestName(api.SystemName, dbus.NameFlagDoNotQueue)
	if err != nil {
		return fmt.Errorf("take the name %s: %w", api.SystemName, err)
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		return errors.New("another haled is already running")
	}
	return nil
}

func (b *Bus) emit(name string, args ...any) {
	if err := b.conn.Emit(api.SystemPath, api.SystemName+"."+name, args...); err != nil {
		b.server.Log.Warn("cannot send a signal", "signal", name, "error", err)
	}
}

// caller asks the bus who sent a message.
func (b *Bus) caller(ctx context.Context, sender dbus.Sender) (engine.Caller, error) {
	var c map[string]dbus.Variant
	if err := b.conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetConnectionCredentials", 0, string(sender)).Store(&c); err != nil {
		return engine.Caller{}, err
	}
	uid, ok := c["UnixUserID"].Value().(uint32)
	if !ok {
		return engine.Caller{}, errors.New("the bus does not know who asks")
	}
	pid, _ := c["ProcessID"].Value().(uint32)
	return b.server.Who(uid, int32(pid)), nil
}

// methods are what others can call.
type methods struct{ bus *Bus }

// Errors on the bus begin with this.
const errorPrefix = api.SystemName + ".Error."

func (m methods) problem(err error) *dbus.Error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, engine.ErrUnknown):
		return dbusx.Error(errorPrefix+"Unknown", err.Error())
	case errors.Is(err, engine.ErrAway):
		return dbusx.Error(errorPrefix+"NotAllowed", engine.ErrAway.Error())
	case errors.Is(err, errAround):
		return dbusx.Error(errorPrefix+"NotAllowed", errAround.Error())
	case errors.Is(err, mood.ErrNobody):
		return dbusx.Error(errorPrefix+"NotAllowed", err.Error())
	case errors.Is(err, mood.ErrWord):
		return dbusx.Error(errorPrefix+"Invalid", err.Error())
	case errors.Is(err, action.ErrBadRequest):
		return dbusx.Error(errorPrefix+"Invalid", err.Error())
	}
	m.bus.server.Log.Error("a call on the bus failed", "error", err)
	return dbusx.Error(errorPrefix+"Failed", "something went wrong")
}

func encode(v any) (string, *dbus.Error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", dbusx.Error(errorPrefix+"Failed", "something went wrong")
	}
	return string(raw), nil
}

// with finds out who calls. act is for what changes something: only somebody who
// sits here may do that.
func (m methods) with(sender dbus.Sender, act bool, do func(context.Context, engine.Caller) error) *dbus.Error {
	m.bus.server.touch()
	defer m.bus.server.touch()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	by, err := m.bus.caller(ctx, sender)
	if err == nil && act && by.Around {
		err = errAround
	}
	if err == nil && act {
		err = m.bus.server.Engine.Present(ctx, by.UID)
	}
	if err == nil {
		err = do(ctx, by)
	}
	return m.problem(err)
}

func (m methods) answer(sender dbus.Sender, do func(context.Context, engine.Caller) (api.Answer, error)) (string, *dbus.Error) {
	var a api.Answer
	if err := m.with(sender, true, func(ctx context.Context, by engine.Caller) (err error) {
		a, err = do(ctx, by)
		return err
	}); err != nil {
		return "", err
	}
	return encode(a)
}

func (m methods) ListEvents(sender dbus.Sender, limit uint32, before int64) (string, *dbus.Error) {
	var events []api.Event
	if err := m.with(sender, false, func(_ context.Context, by engine.Caller) error {
		events = m.bus.server.Engine.Events(by, int(min(limit, 500)), before)
		return nil
	}); err != nil {
		return "", err
	}
	return encode(events)
}

func (m methods) ListPending(sender dbus.Sender) (string, *dbus.Error) {
	var items []api.Pending
	if err := m.with(sender, false, func(_ context.Context, by engine.Caller) error {
		items = m.bus.server.Engine.Pending(by)
		return nil
	}); err != nil {
		return "", err
	}
	return encode(items)
}

func (m methods) Execute(sender dbus.Sender, request string) (string, *dbus.Error) {
	return m.answer(sender, func(ctx context.Context, by engine.Caller) (api.Answer, error) {
		var req api.Request
		if err := json.Unmarshal([]byte(request), &req); len(request) > maxBody || err != nil {
			return api.Answer{}, fmt.Errorf("%w: not a request", action.ErrBadRequest)
		}
		return m.bus.server.Engine.Submit(ctx, by.For(req.Assistant), req, busWait)
	})
}

func (m methods) Undo(sender dbus.Sender, event string) (string, *dbus.Error) {
	return m.answer(sender, func(ctx context.Context, by engine.Caller) (api.Answer, error) {
		return m.bus.server.Engine.Undo(ctx, by, event, busWait)
	})
}

func (m methods) Retry(sender dbus.Sender, event string) (string, *dbus.Error) {
	return m.answer(sender, func(ctx context.Context, by engine.Caller) (api.Answer, error) {
		return m.bus.server.Engine.Retry(ctx, by, event, busWait)
	})
}

func (m methods) SetMode(sender dbus.Sender, mode string) (string, *dbus.Error) {
	return m.answer(sender, func(ctx context.Context, by engine.Caller) (api.Answer, error) {
		return m.bus.server.Engine.SetMode(ctx, by, mode, busWait)
	})
}

// SetMood is about a colour and nothing else: nobody is asked, and nothing goes into
// the journal. The assistant changes looks in the open, and the desktop tells it here.
func (m methods) SetMood(sender dbus.Sender, mood string) *dbus.Error {
	return m.with(sender, false, func(_ context.Context, by engine.Caller) error {
		if by.Actor != api.ActorUser {
			return errAround
		}
		return m.bus.server.Mood(by.UID, mood)
	})
}

// widgetGrant is a grant with the sentences that the person agreed to.
type widgetGrant struct {
	grants.Grant
	Text []text.T `json:"text"`
}

func (m methods) GetWidgetGrants(sender dbus.Sender) (string, *dbus.Error) {
	out := map[string]widgetGrant{}
	if err := m.with(sender, false, func(_ context.Context, by engine.Caller) error {
		all, err := m.bus.server.Grants.All(by.UID)
		for name, g := range all {
			one := widgetGrant{Grant: g, Text: []text.T{}}
			for _, wish := range g.Allows {
				one.Text = append(one.Text, action.Sentence(wish))
			}
			out[name] = one
		}
		return err
	}); err != nil {
		return "", err
	}
	return encode(out)
}

// KeepWidgetGrants only ever takes rights away, so nobody is asked.
func (m methods) KeepWidgetGrants(sender dbus.Sender, names []string) *dbus.Error {
	return m.with(sender, false, func(_ context.Context, by engine.Caller) error { return m.bus.server.Grants.Keep(by.UID, names) })
}

func (m methods) Cancel(sender dbus.Sender, event string) *dbus.Error {
	return m.with(sender, true, func(_ context.Context, by engine.Caller) error { return m.bus.server.Engine.Cancel(by, event) })
}

func (m methods) ShowApproval(sender dbus.Sender) *dbus.Error {
	return m.with(sender, true, func(_ context.Context, by engine.Caller) error { return m.bus.server.Engine.Show(by) })
}

func (m methods) Lockdown(sender dbus.Sender) *dbus.Error {
	return m.with(sender, true, func(ctx context.Context, by engine.Caller) error { return m.bus.server.Engine.Lockdown(ctx, by) })
}

func (m methods) GetRules(sender dbus.Sender) (string, *dbus.Error) {
	var rules api.Rules
	if err := m.with(sender, false, func(_ context.Context, by engine.Caller) error {
		rules = m.bus.server.Engine.Rules(by)
		return nil
	}); err != nil {
		return "", err
	}
	return encode(rules)
}

func (m methods) GetMode(dbus.Sender) (string, *dbus.Error) {
	m.bus.server.touch()
	return string(m.bus.server.Engine.Mode()), nil
}
