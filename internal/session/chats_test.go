package session

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/memotest"
)

const picture = "\x89PNG\r\n\x1a\n and so on"

func answers(r *rig) *rig {
	r.memo.Play = func(turn *memotest.Turn) { turn.Final("Tamam.") }
	return r
}

func (r *rig) chat(name, want string) {
	r.t.Helper()
	r.soon(name+": the next question goes on in "+want, func() bool { return r.desk.view().Chat == want })
}

func (r *rig) sent(want ...string) {
	r.t.Helper()
	if !slices.Equal(r.memo.Heard(), want) {
		r.t.Errorf("Memo heard %q, want %q", r.memo.Heard(), want)
	}
}

func TestTheWord(t *testing.T) {
	for ask, want := range map[string]string{
		"devam": "", "Devam": "", "DEVAM.": "", "continue": "", "CONTİNUE": "", "Contınue …": "", "devam:": "",
		"devam, peki ya pil": "peki ya pil", "Devam peki ya pil": "peki ya pil", "continue: and the battery": "and the battery", "devam\nşunu da yap": "şunu da yap",
		"devam et": "devam et", "Devam et.": "Devam et.", "devam et ve bitir": "et ve bitir",
	} {
		if rest, found := goOn(ask); !found || rest != want {
			t.Errorf("%q: %q, %t", ask, rest, found)
		}
	}
	for _, ask := range []string{"", "devamlı kopuyor", "continued", "filme devam", "devam'ı yaz", "wifi"} {
		if rest, found := goOn(ask); found || rest != ask {
			t.Errorf("%q: %q, %t", ask, rest, found)
		}
	}
}

// Two minutes after an answer a question begins a new chat, unless the word says
// otherwise. While a request runs the time stands still.
func TestTwoMinutes(t *testing.T) {
	r := answers(setUp(t))
	r.chat("at first", "")
	r.end(r.ask("bir"))
	r.chat("soon", "chat1")
	if title := r.desk.view().ChatTitle; title != "bir" {
		t.Errorf("before Memo has a title it is called %q", title)
	}
	r.pass(119 * time.Second)
	r.end(r.ask("iki"))
	r.pass(121 * time.Second)
	r.chat("late", "")
	r.end(r.ask("üç"))
	r.pass(time.Hour)
	r.end(r.ask("Devam, dört"))
	r.pass(time.Hour)
	r.chat("late again", "")
	if id, err := r.Ask("devam"); id != "" || err != nil {
		t.Errorf("the word alone: %q, %v", id, err)
	}
	r.chat("after the word", "chat2")
	r.pass(time.Hour)
	r.end(r.ask("beş"))
	r.pass(time.Hour)
	gate := make(chan struct{})
	r.memo.Play = func(turn *memotest.Turn) { <-gate; turn.Final("Uzun sürdü.") }
	id := r.ask("altı")
	r.chat("at work", "chat3")
	r.pass(time.Hour)
	r.chat("still at work", "chat3")
	close(gate)
	r.end(id)
	r.end(r.ask("yedi"))
	r.sent("chat1: bir", "chat1: iki", "chat2: üç", "chat2: dört", "chat2: beş", "chat3: altı", "chat3: yedi")
}

// A question that failed or was stopped has a chat as well.
func TestGoesOnAfterFailure(t *testing.T) {
	r := setUp(t)
	r.memo.Play = func(turn *memotest.Turn) { turn.End("kota doldu") }
	r.end(r.ask("bir"))
	r.memo.Play = func(turn *memotest.Turn) { <-turn.Gone() }
	id := r.ask("iki")
	r.soon("it arrives", func() bool { return r.Current().Chat == "chat1" && r.memo.Has("chat1") && len(r.memo.Heard()) == 2 })
	if err := r.Cancel(id); err != nil {
		t.Fatal(err)
	}
	r.end(id)
	answers(r)
	r.end(r.ask("üç"))
	r.sent("chat1: bir", "chat1: iki", "chat1: üç")
}

// The next service knows the last chat, and one with a broken note begins anew.
func TestTalkOutlivesTheService(t *testing.T) {
	note := func(content string) func(*rig) {
		return func(r *rig) { r.write(filepath.Join(r.home, "state", "talk.json"), content) }
	}
	ended := func(ago time.Duration) string {
		return fmt.Sprintf(`{"chat":"old","title":"Pil","ended":%d}`, time.Now().Add(-ago).UnixMilli())
	}
	for content, want := range map[string]string{ended(10 * time.Second): "old", ended(time.Hour): "", `{"chat":"old","ended":0}`: "", `{"chat":"old","kept":true}`: "old",
		ended(-time.Hour): "", `{"chat":"--x","kept":true}`: "", "nonsense": ""} {
		r := setUp(t, note(content))
		if v := r.View(); v.Chat != want || (v.ChatTitle != "") != (want != "") {
			t.Errorf("%s: %q, %q", content, v.Chat, v.ChatTitle)
		}
	}
	r := answers(setUp(t, note(ended(time.Hour))))
	r.memo.Put("old", "Pil", map[string]any{"role": "user", "content": "pil"})
	r.end(r.ask("continue: hello"))
	r.sent("old: hello")
	r.soon("it is written down", func() bool {
		raw, _ := os.ReadFile(filepath.Join(r.home, "state", "talk.json"))
		return strings.Contains(string(raw), `"chat":"old"`) && !strings.Contains(string(raw), `"ended":0`)
	})
}

// Somebody deleted the chat in the window of Memo. The field begins a new one, but
// who chose the chat hears that it is gone.
func TestChatIsGone(t *testing.T) {
	r := answers(setUp(t))
	r.end(r.ask("bir"))
	r.memo.Lose("chat1")
	r.end(r.ask("iki"))
	r.sent("chat1: bir", "chat1: iki", "chat2: iki")
	r.memo.Lose("chat2")
	id, err := r.AskIn("chat2", "üç", nil)
	if err != nil {
		t.Fatal(err)
	}
	if now := r.end(id); now.State != Failed || !strings.Contains(now.Answer, "Bu sohbet artık yok") || now.Chat != "chat2" {
		t.Errorf("%+v", now)
	}
	r.chat("a chat that is gone", "")
	if _, err := r.History("chat2"); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
	if err := r.DeleteChat("chat2"); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
}

func TestAskIn(t *testing.T) {
	r := answers(setUp(t))
	r.memo.Put("old", "Eski", map[string]any{"role": "user", "content": "merhaba"})
	r.end(r.ask("bir"))
	for _, c := range [][2]string{{"", "yeni"}, {"old", "devam"}} { // the word means nothing here
		id, err := r.AskIn(c[0], c[1], nil)
		if err != nil {
			t.Fatal(err)
		}
		if now := r.end(id); now.State != done {
			t.Errorf("%+v", now)
		}
	}
	r.end(r.ask("orada"))
	r.sent("chat1: bir", "chat2: yeni", "old: devam", "old: orada")

	gate := make(chan struct{})
	r.memo.Play = func(turn *memotest.Turn) { <-gate; turn.Final("Bitti.") }
	id := r.ask("uzun")
	if _, err := r.AskIn("chat1", "bu arada", nil); !errors.Is(err, ErrBusy) {
		t.Errorf("in another chat while one works: %v", err)
	}
	close(gate)
	r.end(id)
	for _, c := range []struct {
		chat, ask string
		want      error
	}{{"../x", "a", ErrUnknown}, {"--help", "a", ErrUnknown}, {"old", " ", ErrInvalid}, {"old", strings.Repeat("a", MaxAsk+1), ErrTooLong}} {
		if _, err := r.AskIn(c.chat, c.ask, nil); !errors.Is(err, c.want) {
			t.Errorf("%q %.10q: %v", c.chat, c.ask, err)
		}
	}
}

func TestPictures(t *testing.T) {
	r := answers(setUp(t))
	file := func(name, content string) string {
		path := filepath.Join(r.home, name)
		r.write(path, content)
		return path
	}
	good := file("ekran görüntüsü.jpeg", picture)
	big := file("big.png", picture)
	if err := os.Truncate(big, maxPicture+1); err != nil {
		t.Fatal(err)
	}
	for name, paths := range map[string][]string{"missing": {r.home + "/no.png"}, "relative": {"a.png"}, "folder": {r.home}, "text": {file("a.png", "hello")},
		"large": {big}, "empty": {file("e.png", "")}, "too many": {good, good, good, good, good}, "svg": {file("a.svg", "<svg/>")}} {
		if _, err := r.AskIn("", "bak", paths); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	second := file("ikinci.webp", picture+"2")
	id, err := r.AskIn("", "", []string{good, second})
	if err != nil {
		t.Fatal(err)
	}
	if now := r.end(id); now.State != done || now.Ask != "Bu resme bir bak." {
		t.Errorf("%+v", now)
	}
	if got := r.memo.Pictures["/sealed/ekran görüntüsü.png"]; string(got) != picture {
		t.Errorf("Memo got %q", r.memo.Pictures)
	}
	h, err := r.History("chat1")
	if err != nil || len(h.Messages) != 2 || len(h.Messages[0].Pictures) != 2 {
		t.Fatalf("%+v, %v", h, err)
	}
	shown := h.Messages[0].Pictures[0]
	if got, err := os.ReadFile(shown); err != nil || string(got) != picture {
		t.Errorf("%q, %v", got, err)
	}
	if got, err := os.ReadFile(h.Messages[0].Pictures[1]); err != nil || string(got) != picture+"2" {
		t.Errorf("the second one: %q, %v", got, err)
	}
	if info, err := os.Stat(filepath.Dir(shown)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("others can look: %v, %v", info.Mode(), err)
	}
	// The same question again takes the pictures along.
	if err := r.Retry(id); err != nil {
		t.Fatal(err)
	}
	r.soon("it is asked again", func() bool {
		h, _ := r.History("chat1")
		return len(h.Messages) == 4 && len(h.Messages[2].Pictures) == 2
	})
	r.end(r.Current().ID)
	if err := r.DeleteChat("chat1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(shown); !os.IsNotExist(err) {
		t.Error("the picture stays behind")
	}
}

// Pictures that cannot be shown do not take the words away with them, and many do
// not fill the memory.
func TestAlbum(t *testing.T) {
	r := answers(setUp(t))
	r.end(r.ask("uyan"))
	r.album.size = 48 << 10 // the real size takes too long on a computer that has much to do
	var all []map[string]any
	for i := range 5 {
		path := fmt.Sprint("/sealed/", i)
		r.memo.Pictures[path] = append([]byte(picture), bytes.Repeat([]byte{byte(i)}, 15<<10)...)
		all = append(all, map[string]any{"role": "user", "content": path, "image_path": path})
	}
	r.memo.Pictures["/sealed/text"] = []byte("hello")
	all = append(all, map[string]any{"role": "user", "content": "x", "image_path": "/sealed/text"}, map[string]any{"role": "user", "content": "y", "image_path": "/sealed/missing"})
	r.memo.Put("many", "Resimler", all...)
	h, err := r.History("many")
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, m := range h.Messages {
		got = append(got, len(m.Pictures))
	}
	if !slices.Equal(got, []int{0, 0, 1, 1, 1, 0, 0}) {
		t.Errorf("pictures: %v", got)
	}
	r.memo.Put("other", "", all[0])
	if h, err := r.History("other"); err != nil || len(h.Messages[0].Pictures) != 1 || h.Title != "Yeni sohbet" {
		t.Errorf("%+v, %v", h, err)
	}
	size := int64(0)
	entries, _ := os.ReadDir(filepath.Join(r.home, "pictures"))
	for _, e := range entries {
		info, _ := e.Info()
		size += info.Size()
	}
	if size > r.album.size || len(entries) != 3 {
		t.Errorf("%d copies, %d bytes", len(entries), size)
	}
}

func TestChatsAndHistory(t *testing.T) {
	r := setUp(t)
	r.memo.Play = func(turn *memotest.Turn) {
		turn.Step("tool_executing", "s1", "working", "sys_systemd_manage", logs)
		turn.Step("tool_result", "s1", "done", "sys_systemd_manage", logs)
		turn.Found("s1", "done", "7 kez kopmuş.")
		turn.Final("Kart uyuyormuş.")
	}
	r.end(r.ask("wifi kopuyor"))
	r.memo.Put("empty", "")
	r.memo.Put("named", "Tatil planı", map[string]any{"role": "system", "content": "secret"}, map[string]any{"role": "user", "content": "nereye"})
	chats, err := r.Chats(10)
	if err != nil || len(chats) != 2 {
		t.Fatalf("%+v, %v", chats, err)
	}
	if c := chats[0]; c.ID != "named" || c.Title != "Tatil planı" || c.Current || c.Messages != 2 || time.Since(time.UnixMilli(c.Time)) > 2*time.Minute {
		t.Errorf("%+v", c)
	}
	if c := chats[1]; c.ID != "chat1" || !c.Current || c.Title != "Yeni sohbet" {
		t.Errorf("%+v", c)
	}
	if one, err := r.Chats(1); err != nil || len(one) != 1 {
		t.Errorf("%+v, %v", one, err)
	}
	h, err := r.History("chat1")
	if err != nil || h.ID != "chat1" || len(h.Messages) != 2 || h.Messages[0].From != "you" || h.Messages[0].Text != "wifi kopuyor" || h.Messages[1].From != "memo" ||
		!slices.Equal(h.Messages[1].Steps, []api.Step{{Name: "Kayıtları okudu", Found: "7 kez kopmuş.", State: "done"}}) {
		t.Errorf("%+v, %v", h, err)
	}
	if h, err := r.History("named"); err != nil || len(h.Messages) != 1 || h.Title != "Tatil planı" {
		t.Errorf("%+v, %v", h, err)
	}

	// The running request is in Current only, also when the same was asked before.
	gate := make(chan struct{})
	r.memo.Play = func(turn *memotest.Turn) { <-gate; turn.Final("Yine.") }
	id := r.ask("wifi kopuyor")
	r.soon("it arrives", func() bool { return len(r.memo.Heard()) == 2 && r.Current().Chat == "chat1" })
	time.Sleep(20 * time.Millisecond)
	if h, err := r.History("chat1"); err != nil || len(h.Messages) > 2 {
		t.Errorf("%+v, %v", h, err)
	}
	close(gate)
	r.end(id)
	if h, _ := r.History("chat1"); len(h.Messages) != 4 {
		t.Errorf("after the end: %+v", h)
	}

	var many []map[string]any
	for i := range 250 {
		many = append(many, map[string]any{"role": "user", "content": fmt.Sprint(i)})
	}
	r.memo.Put("long", "Uzun", many...)
	if h, err := r.History("long"); err != nil || len(h.Messages) != 100 || h.Messages[0].Text != "150" || h.Messages[99].Text != "249" {
		t.Errorf("%d messages, %v", len(h.Messages), err)
	}
	if err := r.OpenChat("named"); err != nil || !slices.Equal(r.windows, []string{"named "}) {
		t.Errorf("%q, %v", r.windows, err)
	}
	if err := r.OpenChat("--quit"); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
}

// Looking at the chats starts Memo when it sleeps, and says so when it cannot.
func TestChatsWakeMemo(t *testing.T) {
	r := setUp(t)
	if chats, err := r.Chats(10); err != nil || len(chats) != 0 || r.woken != 1 {
		t.Errorf("%v, %v, woken %d times", chats, err, r.woken)
	}
	r = setUp(t, func(r *rig) { r.wake = errors.New("no") })
	if _, err := r.Chats(10); !errors.Is(err, ErrNotReady) {
		t.Error(err)
	}
	r = setUp(t, func(r *rig) { os.Remove(r.settings) })
	if _, err := r.History("a"); !errors.Is(err, ErrNotReady) || r.woken != 0 {
		t.Error(err)
	}
}

func TestDeleteChat(t *testing.T) {
	r := setUp(t)
	r.memo.Play = func(turn *memotest.Turn) { <-turn.Gone() }
	id := r.ask("uzun iş")
	r.soon("it works", func() bool { return r.memo.Has("chat1") && len(r.memo.Heard()) == 1 })
	before := r.desk.chatChanges()
	if err := r.DeleteChat("chat1"); err != nil {
		t.Fatal(err)
	}
	if now := r.end(id); now.State != cancelled || r.memo.Has("chat1") {
		t.Errorf("%+v", now)
	}
	r.chat("a chat that was deleted", "")
	r.soon("the desktop hears of it", func() bool { return r.desk.chatChanges() > before })
	answers(r)
	r.end(r.ask("devam yeni"))
	r.sent("chat1: uzun iş", "chat2: yeni")

	// A title and a chat that went away in the window are seen when Memo rests again.
	r.memo.Put("chat2", "Güzel ad", map[string]any{"role": "user", "content": "yeni"})
	r.memo.Does("thinking", "", "")
	r.ring(Working, "Düşünüyor")
	r.memo.Does("idle", "", "")
	r.soon("the title", func() bool { return r.desk.view().ChatTitle == "Güzel ad" })
}

func TestLook(t *testing.T) {
	r := setUp(t)
	file := filepath.Join(r.home, "config", "hale", "look.json")
	see := func(name, want string) {
		t.Helper()
		r.soon(name, func() bool { return r.desk.view().Look == want })
	}
	see("none", "")
	r.write(file, `{"strip": {"height": 48}}`)
	see("a look", `{"strip": {"height": 48}}`)
	for name, broken := range map[string]string{"half": `{"strip"`, "a list": "[1]", "nothing": "null", "too large": `{"a":"` + strings.Repeat("x", maxLook) + `"}`} {
		r.write(file, broken)
		see(name, "")
		r.write(file, "{}")
		see("again", "{}")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	see("back to the default", "")
}
