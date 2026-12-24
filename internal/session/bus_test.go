package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/bustest"
	"github.com/Hale-Linux/core/internal/memotest"
	"github.com/Hale-Linux/core/internal/text"
)

func TestInterface(t *testing.T) {
	bustest.Conforms(t, interfaceXML, api.SessionName, methods{})
}

// stub is a Source that says what it was told to.
type stub struct {
	Source
	view View

	mu     sync.Mutex
	err    error
	called []string
}

func (s *stub) View() View { return s.view }

func (s *stub) Current() api.Current {
	return api.Current{ID: "R1", Answer: "a\x00b\xff", Steps: []api.Step{}}
}

func (s *stub) Ask(string) (string, error)           { return "R1", s.did("ask") }
func (s *stub) Undo(e string) (api.Answer, error)    { return api.Answer{}, s.did("undo " + e) }
func (s *stub) Retry(e string) error                 { return s.did("retry " + e) }
func (s *stub) Flow(int, int64) ([]api.Event, error) { return nil, s.did("flow") }

func (s *stub) Decide(id string, allow bool) error {
	return s.did(map[bool]string{true: "yes ", false: "no "}[allow] + id)
}

func (s *stub) AskIn(chat, ask string, pictures []string) (string, error) {
	return "R2", s.did("askin " + chat + " " + ask + " " + strings.Join(pictures, ","))
}
func (s *stub) Chats(limit int) ([]api.Chat, error) {
	return nil, s.did(fmt.Sprint("chats ", limit))
}
func (s *stub) History(c string) (api.History, error) { return api.History{}, s.did("history " + c) }
func (s *stub) OpenChat(c string) error               { return s.did("open " + c) }
func (s *stub) DeleteChat(c string) error             { return s.did("delete " + c) }

func (s *stub) AskWith(a, t string, p []string) (string, error) {
	return "id", s.did("with " + a + " " + t + " " + strings.Join(p, ","))
}
func (s *stub) SetAssistant(a string) error     { return s.did("set " + a) }
func (s *stub) PrepareAssistant(a string) error { return s.did("prepare " + a) }

func (s *stub) did(what string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.called = append(s.called, what)
	return s.err
}

// fails sets what every call ends with and returns what was called so far.
func (s *stub) fails(err error) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	called := s.called
	s.err, s.called = err, nil
	return called
}

// serve puts a source on a private bus and returns what the desktop would use.
func serve(t *testing.T, src Source, memo func(int32) bool) (*Bus, dbus.BusObject, *dbus.Conn) {
	t.Helper()
	private := bustest.New(t)
	b := NewBus(private.Connect(), "tr", slog.New(slog.DiscardHandler))
	if memo != nil {
		b.memo = memo
	}
	b.FlowChanged() // before anybody listens
	b.ViewChanged(View{})
	if err := b.Serve(src); err != nil {
		t.Fatal(err)
	}
	if err := NewBus(private.Connect(), "tr", b.log).Serve(src); !errors.Is(err, errNameTaken) {
		t.Errorf("two services at once: %v", err)
	}
	conn := private.Connect()
	return b, conn.Object(api.SessionName, api.SessionPath), conn
}

func TestErrorsHaveNames(t *testing.T) {
	src := &stub{}
	_, o, _ := serve(t, src, nil)
	bustest.Describes(t, o, api.SessionName, true)
	for err, want := range map[error]string{ErrUnknown: "Unknown", ErrInvalid: "Invalid", ErrTooLong: "Invalid", ErrBusy: "Busy", ErrNotReady: "NotReady", errors.New("boom"): "Failed"} {
		src.fails(err)
		var e dbus.Error
		if got := o.Call(api.SessionName+".Ask", 0, "a").Err; !errors.As(got, &e) || e.Name != api.SessionName+".Error."+want {
			t.Errorf("%v became %v", err, got)
		}
	}
	src.fails(nil)
	var e dbus.Error
	if got := o.Call(api.SessionName+".Ask", 0, strings.Repeat("a", MaxAsk+1)).Err; !errors.As(got, &e) || e.Name != api.SessionName+".Error.Invalid" {
		t.Errorf("a huge request: %v", got)
	}
	var flow string
	if err := o.Call(api.SessionName+".Flow", 0, int32(-5), int64(0)).Store(&flow); err != nil || flow != "[]" {
		t.Errorf("an empty flow: %q, %v", flow, err)
	}
}

// Memo and its commands cannot say yes to a question of Memo, and cannot get
// something out of haled as if a person had asked.
func TestMemoCannotAnswerItself(t *testing.T) {
	src := &stub{}
	var isMemo atomic.Bool
	_, o, _ := serve(t, src, func(pid int32) bool { return int(pid) == os.Getpid() && isMemo.Load() })
	call := func(method string, args ...any) string {
		var e dbus.Error
		if err := o.Call(api.SessionName+"."+method, 0, args...).Err; errors.As(err, &e) {
			return strings.TrimPrefix(e.Name, api.SessionName+".Error.")
		} else if err != nil {
			t.Fatal(err)
		}
		return "ok"
	}
	all := func() []string {
		return []string{call("Decide", "q", true), call("Decide", "q", false), call("Undo", "E"), call("Retry", "E"),
			call("AskIn", "c", "a", []string{"/p"}), call("Chats", int32(5)), call("History", "c"), call("OpenChat", "c"), call("DeleteChat", "c"),
			call("AskWith", "codex", "a", []string{"/p"}), call("SetAssistant", "codex"), call("PrepareAssistant", "codex")}
	}
	got, called := all(), src.fails(nil)
	if !slices.Equal(got, slices.Repeat([]string{"ok"}, 12)) || !slices.Equal(called, []string{"yes q", "no q", "undo E", "retry E", "askin c a /p", "chats 5", "history c", "open c", "delete c", "with codex a /p", "set codex", "prepare codex"}) {
		t.Errorf("a person: %q, called %q", got, called)
	}
	isMemo.Store(true)
	got, called = all(), src.fails(nil)
	if !slices.Equal(got, append([]string{"NotAllowed", "ok"}, slices.Repeat([]string{"NotAllowed"}, 10)...)) || !slices.Equal(called, []string{"no q"}) {
		t.Errorf("Memo: %q, called %q", got, called)
	}
}

// What a model writes must not be able to cut the connection to the desktop.
func TestStrangeText(t *testing.T) {
	src := &stub{view: View{State: Failed, Detail: "a\x00b\xffc"}}
	b, o, conn := serve(t, src, nil)
	heard := listen(t, conn)
	b.Answered("R1", KindText, "x\x00y\xffz")
	b.FlowChanged()
	b.ViewChanged(View{State: Working, Detail: "1\x002"})
	for _, want := range [][]any{{"R1", "text", "xy�z"}, {}} {
		if got := <-heard; !slices.Equal(got.Body, want) {
			t.Errorf("got %q, want %q", got.Body, want)
		}
	}
	changed := (<-heard).Body[1].(map[string]dbus.Variant)
	if changed["Detail"].Value() != "12" || changed["State"].Value() != Working || changed["Word"].Value() != "Çalışıyor" {
		t.Errorf("together in one signal: %v", changed)
	}
	var now string
	if err := o.Call(api.SessionName+".Current", 0).Store(&now); err != nil || !strings.Contains(now, `"answer":"a\u0000b�"`) {
		t.Errorf("got %q, %v", now, err)
	}
}

func listen(t *testing.T, conn *dbus.Conn) <-chan *dbus.Signal {
	t.Helper()
	all, heard := make(chan *dbus.Signal, 200), make(chan *dbus.Signal, 200)
	conn.Signal(all)
	if err := conn.AddMatchSignal(dbus.WithMatchObjectPath(api.SessionPath)); err != nil {
		t.Fatal(err)
	}
	go func() { // without what the bus itself says
		for s := range all {
			if s.Path == api.SessionPath {
				heard <- s
			}
		}
	}()
	return heard
}

// late is a Listener that can be put in place after the source it listens to.
type late struct{ atomic.Pointer[Bus] }

func (l *late) ViewChanged(v View)             { l.do(func(b *Bus) { b.ViewChanged(v) }) }
func (l *late) Answered(id, kind, text string) { l.do(func(b *Bus) { b.Answered(id, kind, text) }) }
func (l *late) FlowChanged()                   { l.do((*Bus).FlowChanged) }
func (l *late) ChatsChanged()                  { l.do((*Bus).ChatsChanged) }

func (l *late) do(tell func(*Bus)) {
	if b := l.Load(); b != nil {
		tell(b)
	}
}

// The whole way: the desktop asks over the bus, Memo answers, haled wants an
// approval.
func TestOverTheBus(t *testing.T) {
	out := &late{}
	r := setUp(t, func(r *rig) { r.out = out })
	b, o, conn := serve(t, r.Live, nil)
	out.Store(b)
	heard := listen(t, conn)
	r.memo.Play = func(turn *memotest.Turn) {
		if !turn.Ask("q1", "s1", "run_command", `{"command":"ls"}`) {
			t.Error("the answer was yes")
		}
		turn.Step("tool_result", "s1", "done", "run_command", `{"command":"ls"}`)
		turn.Say("Klasör ")
		turn.Say("boş.")
		turn.Final("Klasör boş.")
	}
	var id string
	if err := o.Call(api.SessionName+".Ask", 0, "ne var").Store(&id); err != nil {
		t.Fatal(err)
	}
	props := map[string]any{}
	var answers []string
	for ended := false; !ended; {
		select {
		case s := <-heard:
			switch {
			case strings.HasSuffix(s.Name, ".PropertiesChanged"):
				for k, v := range s.Body[1].(map[string]dbus.Variant) {
					props[k] = v.Value()
				}
				if props["State"] == Waiting {
					var raw string
					if err := o.Call(api.SessionName+".Current", 0).Store(&raw); err != nil {
						t.Fatal(err)
					}
					var now api.Current
					if err := json.Unmarshal([]byte(raw), &now); err != nil {
						t.Fatal(err)
					}
					if now.Pending != nil { // otherwise it was answered already
						if err := o.Call(api.SessionName+".Decide", 0, now.Pending.ID, true).Err; err != nil {
							t.Fatal(err)
						}
					}
				}
			case strings.HasSuffix(s.Name, ".Answer"):
				if s.Body[0] != id {
					t.Errorf("an answer to another request: %q", s.Body)
				}
				answers = append(answers, s.Body[1].(string)+" "+s.Body[2].(string))
				ended = s.Body[1] == KindDone
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("nothing more happens after %v, %q", props, answers)
		}
	}
	if want := []string{"step Komut çalıştırıyor", "step Komut çalıştırdı", "text Klasör boş.", "done Klasör boş."}; !slices.Equal(answers, want) {
		t.Errorf("got %q", answers)
	}
	var flow string
	if err := o.Call(api.SessionName+".Flow", 0, int32(12), int64(0)).Store(&flow); err != nil {
		t.Fatal(err)
	}
	var events []api.Event
	if err := json.Unmarshal([]byte(flow), &events); err != nil || len(events) != 1 || events[0].Title != text.Same("ne var") || events[0].Detail.TR != "Klasör boş." {
		t.Errorf("the flow: %s, %v", flow, err)
	}
}
