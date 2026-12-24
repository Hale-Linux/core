package session

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/memotest"
)

// withOthers is a Memo that also runs Claude, and Codex once somebody signs in.
func withOthers(t *testing.T, before ...func(*rig)) *rig {
	t.Helper()
	r := answers(setUp(t, append([]func(*rig){func(r *rig) {
		r.memo.Others = map[string]string{"claude-code": "ready", "codex": "sign-in"}
		r.memo.Wake()
	}}, before...)...))
	r.circle("at first", "memo ready main, claude-code ready, codex sign-in")
	return r
}

// circle waits until the desktop was told who can answer.
func (r *rig) circle(name, want string) {
	r.t.Helper()
	r.soon(name+": "+want, func() bool { return drawn(r.desk.view().Assistants) == want })
}

func drawn(all []api.Assistant) string {
	var out []string
	for _, a := range all {
		s := a.ID + " " + a.State
		if a.Main {
			s += " main"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func (r *rig) choose(id string) {
	r.t.Helper()
	if err := r.SetAssistant(id); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) got(id string, err error) api.Current {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
	return r.end(id)
}

// Whoever is the main one answers in new chats, of the field and of the panel. A
// chat keeps the one that it began with.
func TestMainAssistant(t *testing.T) {
	r := withOthers(t)
	if c := r.end(r.ask("bir")); c.Assistant != "memo" {
		t.Errorf("got %+v", c)
	}
	r.choose("claude-code")
	r.circle("chosen", "memo ready, claude-code ready main, codex sign-in")
	r.chat("another one answers now", "")
	if v := r.View(); !v.Model.Configured || v.Model.Name != "Claude" || v.Model.Kind != "other" {
		t.Errorf("the name beside the field: %+v", v.Model)
	}
	if c := r.end(r.ask("iki")); c.Assistant != "claude-code" || c.Chat != "chat2" {
		t.Errorf("got %+v", c)
	}
	r.chat("within two minutes", "chat2")
	r.end(r.ask("üç"))
	r.choose("memo")
	if c := r.end(r.ask("devam, dört")); c.Assistant != "claude-code" { // the chat, not the choice
		t.Errorf("got %+v", c)
	}
	if c := r.got(r.AskIn("chat1", "beş", nil)); c.Assistant != "memo" {
		t.Errorf("got %+v", c)
	}
	if c := r.got(r.AskIn("chat2", "altı", nil)); c.Assistant != "claude-code" {
		t.Errorf("got %+v", c)
	}
	if c := r.got(r.AskWith("claude-code", "yedi", nil)); c.Assistant != "claude-code" || c.Chat != "chat3" {
		t.Errorf("got %+v", c)
	}
	if c := r.got(r.AskIn("", "sekiz", nil)); c.Assistant != "memo" || c.Chat != "chat4" {
		t.Errorf("got %+v", c)
	}
	r.sent("chat1: bir", "chat2: iki", "chat2: üç", "chat2: dört", "chat1: beş", "chat2: altı", "chat3: yedi", "chat4: sekiz")

	chats, err := r.Chats(10)
	who := map[string]string{}
	for _, c := range chats {
		who[c.ID] = c.Assistant
	}
	if h, herr := r.History("chat3"); err != nil || herr != nil || h.Assistant != "claude-code" || who["chat2"] != "claude-code" || who["chat4"] != "memo" {
		t.Errorf("%v, %v, %+v, %v", who, h, err, herr)
	}
}

// The word alone keeps the last chat, but choosing another assistant is the later word.
func TestChoiceAfterTheWord(t *testing.T) {
	r := withOthers(t)
	r.end(r.ask("bir"))
	r.pass(time.Hour)
	r.ask("devam")
	r.choose("claude-code")
	if c := r.end(r.ask("iki")); c.Chat != "chat2" || c.Assistant != "claude-code" {
		t.Errorf("got %+v", c)
	}
	r.choose("memo")
	r.ask("devam")
	r.chat("the word alone", "chat2")
	if c := r.end(r.ask("üç")); c.Chat != "chat2" || c.Assistant != "claude-code" {
		t.Errorf("got %+v", c)
	}
}

func TestWhoCanBeChosen(t *testing.T) {
	r := withOthers(t)
	if err := r.SetAssistant("codex"); !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "Codex") {
		t.Errorf("nobody is signed in: %v", err)
	}
	for _, id := range []string{"", "nobody", "--chat", "../x"} {
		_, err := r.AskWith(id, "a", nil)
		if !errors.Is(r.SetAssistant(id), ErrUnknown) || !errors.Is(r.PrepareAssistant(id), ErrUnknown) || !errors.Is(err, ErrUnknown) {
			t.Errorf("%q is known", id)
		}
	}
	if err := errors.Join(r.PrepareAssistant("codex"), r.PrepareAssistant("memo")); err != nil || !slices.Equal(r.windows, []string{"assistant codex", " "}) {
		t.Errorf("opened %q, %v", r.windows, err)
	}
	r.memo.Becomes("codex", "ready") // the person signs in there
	r.circle("signed in", "memo ready main, claude-code ready, codex ready")
	r.choose("codex")
	r.memo.Becomes("codex", "") // Memo does not know it any more
	r.circle("the choice stays", "memo ready, claude-code ready, codex missing main")
}

// Nothing that was written for one assistant goes to another one.
func TestNeverAnotherAssistant(t *testing.T) {
	for _, one := range []struct{ lang, state, want string }{
		{"tr", "sign-in", "Claude için oturum açman gerekiyor, isteğin iletilmedi."},
		{"tr", "missing", "Claude bu bilgisayarda kurulu değil, isteğin iletilmedi."},
		{"en", "sign-in", "You need to sign in to Claude, so your request was not sent."},
		{"en", "", "Claude cannot be used in Memo’s chats on this computer, so your request was not sent."},
	} {
		r := withOthers(t, func(r *rig) { r.lang = one.lang })
		r.choose("claude-code")
		r.end(r.ask("bir"))
		r.memo.Becomes("claude-code", one.state)
		id := r.ask("iki") // in the chat that is there
		if c := r.end(id); c.State != Failed || !strings.HasPrefix(c.Answer, one.want) {
			t.Errorf("%+v: %+v", one, c)
		}
		if c := r.got(r.AskIn("", "üç", nil)); c.State != Failed || !strings.HasPrefix(c.Answer, one.want) {
			t.Errorf("a new chat, %+v: %+v", one, c)
		}
		r.sent("chat1: bir")
		// Later the same words go where they were meant to go.
		r.choose("memo")
		r.memo.Becomes("claude-code", "ready")
		if err := r.Retry(id); err != nil {
			t.Fatal(err)
		}
		r.soon("it is asked again", func() bool { return len(r.memo.Heard()) == 2 })
		r.soon("and answered", func() bool { return r.Current().State == done })
		if c := r.Current(); c.Assistant != "claude-code" || c.Ask != "iki" {
			t.Errorf("again: %+v", c)
		}
	}
}

// It happens between the look and the question.
func TestTurnedAwayAtTheDoor(t *testing.T) {
	r := withOthers(t)
	r.memo.Slip = "claude-code"
	c := r.got(r.AskWith("claude-code", "bir", nil))
	if c.State != Failed || c.Answer != "Claude bu bilgisayarda kullanılamıyor." {
		t.Errorf("got %+v", c)
	}
	r.sent()
}

// The chat of another assistant is gone: a new one begins, with the same.
func TestNewChatKeepsTheAssistant(t *testing.T) {
	r := withOthers(t)
	r.got(r.AskWith("claude-code", "bir", nil))
	r.memo.Lose("chat1")
	if c := r.end(r.ask("devam, iki")); c.Assistant != "claude-code" || c.Chat != "chat2" {
		t.Errorf("got %+v", c)
	}
}

// The choice and the list outlive the service, also while Memo sleeps.
func TestChoiceOutlivesTheService(t *testing.T) {
	first := withOthers(t)
	first.choose("claude-code")
	first.end(first.ask("bir"))
	next := setUp(t, func(r *rig) {
		for _, name := range []string{"assistants.json", "talk.json"} {
			raw, err := os.ReadFile(filepath.Join(first.home, "state", name))
			if err != nil {
				t.Fatal(err)
			}
			r.write(filepath.Join(r.home, "state", name), string(raw))
		}
	})
	if got := drawn(next.View().Assistants); got != "memo ready, claude-code ready main, codex sign-in" || next.woken != 0 {
		t.Errorf("got %s, woken %d times", got, next.woken)
	}
	if v := next.View(); v.Chat != "chat1" {
		t.Errorf("got %+v", v)
	}

	broken := setUp(t, func(r *rig) {
		r.write(filepath.Join(r.home, "state", "assistants.json"), `{"main":"--evil","others":[{"id":"--evil","name":"x","state":"ready"},{"id":"memo","name":"Not Memo"},{"id":"a","name":"","state":"?"},{"id":"a"}]}`)
	})
	if got := drawn(broken.View().Assistants); got != "memo ready main, a missing" {
		t.Errorf("got %s", got)
	}
}

// Memo runs the others without having a model of its own.
func TestWithoutAModelOfItsOwn(t *testing.T) {
	r := answers(setUp(t, func(r *rig) {
		r.status = func() (Model, error) { return Model{}, nil }
		r.memo.Others = map[string]string{"codex": "ready"}
		r.memo.Wake()
	}))
	r.circle("who is there", "memo sign-in main, codex ready")
	if _, err := r.Ask("bir"); !errors.Is(err, ErrNotReady) {
		t.Errorf("Memo has nothing to answer with: %v", err)
	}
	r.choose("codex")
	if c := r.end(r.ask("iki")); c.State != done || c.Assistant != "codex" {
		t.Errorf("got %+v", c)
	}
	if err := r.SetAssistant("memo"); !errors.Is(err, ErrNotReady) {
		t.Errorf("got %v", err)
	}
	if v := r.View(); v.State != Idle || !v.Model.Configured {
		t.Errorf("got %+v", v)
	}
}

// A Memo from before there were others.
func TestMemoAlone(t *testing.T) {
	r := answers(setUp(t, func(r *rig) { r.memo.Old = true }))
	if c := r.end(r.ask("bir")); c.State != done || c.Assistant != "memo" {
		t.Errorf("got %+v", c)
	}
	r.circle("alone", "memo ready main")
}

// A question that an assistant asks comes with its name and is answered here.
func TestAnotherAssistantAsks(t *testing.T) {
	r := withOthers(t)
	r.memo.Play = func(turn *memotest.Turn) {
		if turn.Ask("q1", "s1", "mail_send", `{"to":"a@example.org"}`) {
			turn.Final("Gönderdim.")
		} else {
			turn.Final("Göndermedim.")
		}
	}
	id, err := r.AskWith("claude-code", "postayı gönder", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.soon("it asks", func() bool { return r.Current().Pending != nil })
	if p := r.Current().Pending; p.Title != "Claude bir posta göndermek istiyor" || p.Where != api.WhereHere {
		t.Errorf("got %+v", p)
	}
	if err := r.Decide("q1", false); err != nil {
		t.Fatal(err)
	}
	if c := r.end(id); c.Answer != "Göndermedim." {
		t.Errorf("got %+v", c)
	}
}

// Memo that thinks with Claude itself calls its chats those of Claude. They go on all
// the same, and switching between the two is no change of who reads along.
func TestMemoThroughAnother(t *testing.T) {
	r := withOthers(t, func(r *rig) { r.memo.Through = "claude-code" })
	r.soon("its name", func() bool { return r.View().Assistants[0].Name == "Memo (Claude)" })
	r.end(r.ask("bir"))
	if _, err := r.Chats(5); err != nil { // here it learns whose chat that is
		t.Fatal(err)
	}
	r.end(r.ask("iki"))
	r.choose("claude-code")
	r.end(r.ask("üç"))
	r.choose("memo")
	r.end(r.ask("dört"))
	r.sent("chat1: bir", "chat1: iki", "chat1: üç", "chat1: dört")
}

// Memo knows better than its settings whether it can answer.
func TestMemoNeedsASignIn(t *testing.T) {
	r := withOthers(t)
	r.choose("claude-code")
	r.memo.Becomes("memo", "sign-in")
	r.circle("nobody is signed in", "memo sign-in, claude-code ready main, codex sign-in")
	if err := r.SetAssistant("memo"); !errors.Is(err, ErrNotReady) {
		t.Errorf("got %v", err)
	}
	if c := r.got(r.AskWith("memo", "bir", nil)); c.State != Failed || c.Answer != "Bir hesapla giriş yapman gerekiyor." {
		t.Errorf("got %+v", c)
	}
	r.memo.Becomes("memo", "ready")
	r.choose("memo")
	if c := r.end(r.ask("iki")); c.State != done {
		t.Errorf("got %+v", c)
	}
}
