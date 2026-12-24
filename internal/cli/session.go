package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/text"
)

// Desktop reaches hale-session over the session bus.
type Desktop struct {
	Conn *dbus.Conn
	Look time.Duration // between looks whether a request has ended unheard, default 10 s
}

func (d Desktop) call(ctx context.Context, method string, args ...any) *dbus.Call {
	return d.Conn.Object(api.SessionName, api.SessionPath).CallWithContext(ctx, method, 0, args...)
}

// failed gives the errors of the session service words.
func failed(err error) error {
	e := dbus.Error{}
	if !errors.As(err, &e) {
		return err
	}
	switch strings.TrimPrefix(e.Name, api.SessionName+".Error.") {
	case "Unknown":
		return system.ErrUnknown
	case "Busy":
		return say("Memo şu an çalışıyor. Bitmesini bekle ya da masaüstünden durdur.", "Memo is working. Wait for it or stop it on the desktop.")
	case "NotReady":
		return say("Memo kullanılamıyor: kurulu değil ya da ayarı yapılmadı.", "Memo cannot be used: it is not installed or not set up.")
	case "NotAllowed":
		return say("Buna yalnızca sen karar verebilirsin, Memo senin yerine soramaz.", "Only you can decide that, Memo cannot ask for it in your place.")
	case "Invalid":
		return say("İstek boş ya da çok uzun.", "The request is empty or too long.")
	case "org.freedesktop.DBus.Error.ServiceUnknown", "org.freedesktop.DBus.Error.NameHasNoOwner":
		return system.ErrMissing
	}
	return err
}

// State implements Session.
func (d Desktop) State(ctx context.Context) (State, error) {
	var p map[string]dbus.Variant
	if err := d.call(ctx, "org.freedesktop.DBus.Properties.GetAll", api.SessionName).Store(&p); err != nil {
		return State{}, failed(err)
	}
	get := func(name string) string { s, _ := p[name].Value().(string); return text.Clean(s, 200) }
	pending, _ := p["Pending"].Value().(int32)
	return State{State: get("State"), Word: get("Word"), Detail: get("Detail"), Pending: int(pending)}, nil
}

// Flow implements Session.
func (d Desktop) Flow(ctx context.Context, limit int) (events []api.Event, err error) {
	return events, d.read(ctx, &events, "Flow", int32(limit), int64(0))
}

// Undo implements Session.
func (d Desktop) Undo(ctx context.Context, event string) (api.Answer, error) {
	var a api.Answer
	err := d.read(ctx, &a, "Undo", event)
	return a, err
}

func (d Desktop) read(ctx context.Context, out any, method string, args ...any) error {
	var raw string
	if err := d.call(ctx, api.SessionName+"."+method, args...).Store(&raw); err != nil {
		return failed(err)
	}
	return json.Unmarshal([]byte(raw), out)
}

// Ask implements Session: it returns when the answer is complete.
func (d Desktop) Ask(ctx context.Context, question string, hear func(kind, text string)) error {
	// Listen first, the answer may be quick.
	signals := make(chan *dbus.Signal, 256)
	d.Conn.Signal(signals)
	defer d.Conn.RemoveSignal(signals)
	rule := []dbus.MatchOption{dbus.WithMatchInterface(api.SessionName), dbus.WithMatchMember("Answer")}
	if err := d.Conn.AddMatchSignalContext(ctx, rule...); err != nil {
		return err
	}
	defer func() { _ = d.Conn.RemoveMatchSignal(rule...) }()
	var id string
	if err := d.call(ctx, api.SessionName+".Ask", question).Store(&id); err != nil {
		return failed(err)
	}
	if id == "" { // it was only the word that goes on with the last chat
		hear("onward", "")
		return nil
	}
	// Signals can get lost when the service falls over: look now and then.
	look := time.NewTicker(cmp.Or(d.Look, 10*time.Second))
	defer look.Stop()
	for {
		select {
		case <-ctx.Done():
			late, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = d.call(late, api.SessionName+".Cancel", id).Err
			return ctx.Err()
		case <-look.C:
			var now api.Current
			if err := d.read(ctx, &now, "Current"); err != nil {
				return err
			}
			if now.ID == id && now.State == "done" {
				hear("done", now.Answer)
				return nil
			}
			if now.ID != id || now.State == "failed" || now.State == "cancelled" {
				return say("Yanıt gelmedi.", "There was no answer.")
			}
		case s, ok := <-signals:
			if !ok {
				return system.ErrMissing
			}
			if s.Name != api.SessionName+".Answer" || len(s.Body) != 3 || s.Body[0] != id {
				continue
			}
			kind, _ := s.Body[1].(string)
			piece, _ := s.Body[2].(string)
			if kind == "done" || kind == "error" {
				// Whoever reads what goes on needs no message on the desktop.
				_ = d.read(ctx, &api.Current{}, "Current")
			}
			if kind == "error" {
				return &problem{text: text.Same(piece), code: bad}
			}
			hear(kind, piece)
			if kind == "done" {
				return nil
			}
		}
	}
}
