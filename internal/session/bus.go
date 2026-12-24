// Package session is hale-session: the one thing the desktop talks to. It turns
// what the assistant and the system do into a state, a word and short sentences.
package session

import (
	_ "embed" // the interface description is served and installed from one file
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/dbusx"
	"github.com/Hale-Linux/core/internal/origin"
	"github.com/Hale-Linux/core/internal/words"
)

//go:embed org.halelinux.Session1.xml
var interfaceXML string

// Kinds of the Answer signal.
const (
	KindText     = "text"     // the next piece of the answer; an empty piece clears what came before
	KindThinking = "thinking" // the next piece of what goes through its mind
	KindStep     = "step"     // a step began or ended, in words
	KindDone     = "done"     // finished, with the whole answer
	KindError    = "error"    // it did not work, with a sentence that says why
)

// States of the ring.
const (
	Idle    = "idle"
	Working = "working"
	Waiting = "waiting"
	Failed  = "failed"
	Off     = "off"
)

// View is everything the desktop shows about the assistant at one moment.
type View struct {
	State      string
	Detail     string
	Step       int32
	Steps      int32
	Since      int64
	Ready      bool
	Model      Model
	Pending    int32
	Mood       string
	MoodChoice string
	Chat       string // where the next question goes on
	ChatTitle  string
	Look       string // JSON
	Assistants []api.Assistant
}

func (v View) properties(lang string) map[string]any {
	all, _ := json.Marshal(v.Assistants)
	return map[string]any{
		"State": v.State, "Word": words.State(v.State).In(lang), "Detail": busText(v.Detail),
		"Step": v.Step, "Steps": v.Steps, "Since": v.Since, "Ready": v.Ready,
		"Configured": v.Model.Configured, "ModelKind": v.Model.Kind, "ModelName": v.Model.Name,
		"Pending": v.Pending, "Mood": v.Mood, "MoodChoice": v.MoodChoice,
		"Chat": v.Chat, "ChatTitle": busText(v.ChatTitle), "Look": v.Look, "Assistants": busText(string(all)),
	}
}

// Source is what stands behind the bus object: the real assistant or a script.
type Source interface {
	View() View
	Ask(text string) (string, error)
	Cancel(id string) error
	Current() api.Current
	Flow(limit int, before int64) ([]api.Event, error)
	Undo(event string) (api.Answer, error)
	Retry(event string) error
	Decide(id string, allow bool) error
	OpenApproval() error
	OpenAssistant() error
	SetMood(choice string) error
	AskIn(chat, text string, pictures []string) (string, error)
	Chats(limit int) ([]api.Chat, error)
	History(chat string) (api.History, error)
	OpenChat(chat string) error
	DeleteChat(chat string) error
	AskWith(assistant, text string, pictures []string) (string, error)
	SetAssistant(id string) error
	PrepareAssistant(id string) error
}

// Listener hears about changes of a Source. All methods may be called from any
// goroutine and return quickly.
type Listener interface {
	ViewChanged(View)
	Answered(id, kind, text string)
	FlowChanged()
	ChatsChanged()
}

// Errors a Source returns for what a caller did wrong or cannot have now.
var (
	ErrUnknown   = errors.New("nothing with this id")
	ErrInvalid   = errors.New("not a valid value")
	ErrBusy      = errors.New("the assistant is already working")
	ErrNotReady  = errors.New("the assistant is not available")
	ErrTooLong   = errors.New("the text is too long")
	errNameTaken = errors.New("another hale-session is already running")
	errNotMemo   = errors.New("only a person can do that")
)

// MaxAsk is the longest request the command field accepts, in bytes.
const MaxAsk = 32 << 10

// Bus puts a Source on the session bus.
type Bus struct {
	conn  *dbus.Conn
	lang  string
	props *dbusx.Properties
	log   *slog.Logger
	memo  func(pid int32) bool // whether a process belongs to Memo
}

// NewBus prepares the bus object. Nothing is visible to others before Serve.
func NewBus(conn *dbus.Conn, lang string, log *slog.Logger) *Bus {
	return &Bus{conn: conn, lang: lang, log: log, memo: origin.Memo}
}

// Serve exports the object and takes the name.
func (b *Bus) Serve(src Source) error {
	path := dbus.ObjectPath(api.SessionPath)
	props, err := dbusx.ExportProperties(b.conn, path, api.SessionName, src.View().properties(b.lang))
	if err != nil {
		return err
	}
	b.props = props
	if err := b.conn.Export(methods{src: src, log: b.log, conn: b.conn, memo: b.memo}, path, api.SessionName); err != nil {
		return err
	}
	if err := dbusx.ExportIntrospection(b.conn, path, interfaceXML); err != nil {
		return err
	}
	reply, err := b.conn.RequestName(api.SessionName, dbus.NameFlagDoNotQueue)
	if err != nil {
		return fmt.Errorf("take the name %s: %w", api.SessionName, err)
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		return errNameTaken
	}
	return nil
}

// byPerson makes sure that a call does not come from Memo or a command it runs. It
// must not answer its own questions, and what it wants from haled it has to ask
// for in its own name.
func (m methods) byPerson(sender dbus.Sender) error {
	var pid uint32
	if err := m.conn.BusObject().Call("org.freedesktop.DBus.GetConnectionUnixProcessID", 0, string(sender)).Store(&pid); err != nil {
		return fmt.Errorf("%w: %w", errNotMemo, err) // it is gone and cannot be asked who it was
	}
	if m.memo(int32(pid)) {
		return errNotMemo
	}
	return nil
}

// ViewChanged announces a new view.
func (b *Bus) ViewChanged(v View) {
	if b.props == nil {
		return
	}
	if err := b.props.Update(v.properties(b.lang)); err != nil {
		b.log.Warn("cannot announce a change", "error", err)
	}
}

// Answered passes on a piece of an answer.
func (b *Bus) Answered(id, kind, text string) { b.emit("Answer", id, kind, busText(text)) }

// FlowChanged tells the desktop to read the flow again.
func (b *Bus) FlowChanged() { b.emit("FlowChanged") }

// ChatsChanged tells the desktop to read the chats again.
func (b *Bus) ChatsChanged() { b.emit("ChatsChanged") }

// busText leaves out what cannot be in a text on the bus. The bus closes the
// connection of whoever sends it.
func busText(s string) string { return strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "") }

func (b *Bus) emit(signal string, values ...any) {
	if err := b.conn.Emit(dbus.ObjectPath(api.SessionPath), api.SessionName+"."+signal, values...); err != nil {
		b.log.Warn("cannot send a signal", "signal", signal, "error", err)
	}
}

// methods is what the bus library exports: every method here is callable.
type methods struct {
	src Source
	log *slog.Logger
	// To see who calls.
	conn *dbus.Conn
	memo func(pid int32) bool
}

func (m methods) Ask(text string) (string, *dbus.Error) {
	if len(text) > MaxAsk {
		return "", m.fail(ErrTooLong)
	}
	id, err := m.src.Ask(text)
	return id, m.fail(err)
}

func (m methods) Cancel(id string) *dbus.Error { return m.fail(m.src.Cancel(id)) }

func (m methods) Current() (string, *dbus.Error) { return m.json(m.src.Current(), nil) }

func (m methods) Flow(limit int32, before int64) (string, *dbus.Error) {
	events, err := m.src.Flow(int(min(max(limit, 0), 500)), before)
	if events == nil {
		events = []api.Event{}
	}
	return m.json(events, err)
}

func (m methods) Undo(sender dbus.Sender, event string) (string, *dbus.Error) {
	if err := m.byPerson(sender); err != nil {
		return "", m.fail(err)
	}
	answer, err := m.src.Undo(event)
	return m.json(answer, err)
}

func (m methods) Retry(sender dbus.Sender, event string) *dbus.Error {
	if err := m.byPerson(sender); err != nil {
		return m.fail(err)
	}
	return m.fail(m.src.Retry(event))
}

func (m methods) Decide(sender dbus.Sender, id string, allow bool) *dbus.Error {
	if err := m.byPerson(sender); allow && err != nil {
		return m.fail(err)
	}
	return m.fail(m.src.Decide(id, allow))
}

func (m methods) OpenApproval() *dbus.Error { return m.fail(m.src.OpenApproval()) }

func (m methods) OpenAssistant() *dbus.Error { return m.fail(m.src.OpenAssistant()) }

func (m methods) SetMood(mood string) *dbus.Error { return m.fail(m.src.SetMood(mood)) }

func (m methods) json(v any, err error) (string, *dbus.Error) {
	if err != nil {
		return "", m.fail(err)
	}
	raw, err := json.Marshal(v)
	return string(raw), m.fail(err)
}

// fail gives every kind of error a name of its own on the bus.
func (m methods) fail(err error) *dbus.Error {
	if err == nil {
		return nil
	}
	name := "Failed"
	switch {
	case errors.Is(err, ErrUnknown):
		name = "Unknown"
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrTooLong):
		name = "Invalid"
	case errors.Is(err, ErrBusy):
		name = "Busy"
	case errors.Is(err, ErrNotReady):
		name = "NotReady"
	case errors.Is(err, errNotMemo):
		name = "NotAllowed"
	}
	m.log.Info("a call did not succeed", "error", err)
	return dbusx.Error(api.SessionName+".Error."+name, err.Error())
}
