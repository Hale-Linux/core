package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/memotest"
)

const logs = `{"action":"logs","unit":"NetworkManager.service"}`

// A whole request: Memo sleeps, wakes up, works and answers.
func TestRequest(t *testing.T) {
	r := setUp(t)
	r.ring(Idle, "yazmaya başla")
	if v := r.View(); v.Ready || !v.Model.Configured {
		t.Errorf("asleep: %+v", v)
	}
	step := make(chan struct{})
	r.memo.Play = func(turn *memotest.Turn) {
		turn.Think("Kayıtlara bakmalı.")
		turn.Say("Önce ", "bakayım.")
		turn.Event(map[string]any{"type": "narration", "content": "Önce bakayım."})
		turn.Step("tool_executing", "s1", "working", "sys_systemd_manage", logs)
		<-step
		turn.Step("tool_result", "s1", "done", "sys_systemd_manage", logs)
		turn.Found("s1", "done", "7 kez kopmuş.")
		<-step
		turn.Say("Kart ", "uyuyormuş.")
		turn.Final("Kart uyuyormuş.")
	}
	id := r.ask("  wifi sürekli kopuyor, bak bakalım ")
	r.ring(Working, "Kayıtları okuyor")
	if v := r.desk.view(); !v.Ready || v.Step != 1 || time.Since(time.UnixMilli(v.Since)) > 5*time.Second {
		t.Errorf("at work: %+v", v)
	}
	if now := r.Current(); now.ID != id || now.Ask != "wifi sürekli kopuyor, bak bakalım" || now.State != Working || now.Answer != "" || len(now.Steps) != 1 ||
		now.Steps[0] != (api.Step{Name: "Kayıtları okuyor", State: "working"}) || now.Pending != nil {
		t.Errorf("at work: %+v", now)
	}
	if _, err := r.Ask("bir şey daha"); !errors.Is(err, ErrBusy) {
		t.Errorf("a second request at the same time: %v", err)
	}
	step <- struct{}{}
	r.soon("what was found", func() bool {
		s := r.Current().Steps
		return s[0] == api.Step{Name: "Kayıtları okudu", Found: "7 kez kopmuş.", State: "done"}
	})
	r.ring(Working, "Düşünüyor")
	step <- struct{}{}
	now := r.end(id)
	if now.State != "done" || now.Answer != "Kart uyuyormuş." {
		t.Errorf("at the end: %+v", now)
	}
	r.ring(Idle, "yazmaya başla")
	want := []string{"thinking Kayıtlara bakmalı.", "text Önce bakayım.", "text ", "step Kayıtları okuyor", "step Kayıtları okudu", "step Kayıtları okudu", "text Kart uyuyormuş.", "done Kart uyuyormuş."}
	if got := r.desk.heard(); !slices.Equal(got, want) {
		t.Errorf("heard %q", got)
	}
	events, err := r.Flow(10, 0)
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	if e := events[0]; e.ID != id || e.Title.TR != now.Ask || e.Detail.TR != "Kart uyuyormuş." || e.State != api.StateDone || e.Undo != "" || e.Actor != api.ActorMemo || e.UID != deniz || e.Tool != "ask" {
		t.Errorf("in the flow: %+v", e)
	}
	// What follows soon belongs to the same talk, unless Memo has forgotten it.
	r.memo.Play = func(turn *memotest.Turn) { turn.Final("Evet.") }
	r.end(r.ask("emin misin"))
	r.memo.Refuse = true
	r.end(r.ask("gerçekten"))
	if want := []string{"chat1: wifi sürekli kopuyor, bak bakalım", "chat1: emin misin", "chat1: gerçekten", "chat2: gerçekten"}; !slices.Equal(r.memo.Sent, want) || r.woken != 1 {
		t.Errorf("Memo was woken %d times and heard %q", r.woken, r.memo.Sent)
	}
}

// Memo from before there were keys works as well, and one that starts anew has
// another key.
func TestMemoWithAndWithoutKeys(t *testing.T) {
	r := setUp(t)
	r.memo.Play = func(turn *memotest.Turn) { turn.Final("Tamam.") }
	for _, old := range []bool{false, false, true, false} {
		r.memo.Old = old
		if now := r.end(r.ask("saat kaç")); now.State != "done" || now.Answer != "Tamam." {
			t.Errorf("old %t: %+v", old, now)
		}
		r.memo.Sleep(true)
		r.soon("it sleeps", func() bool { return !r.View().Ready })
		if old {
			continue
		}
		if err := os.Remove(filepath.Join(r.home, "run", "memo", "token")); err != nil {
			t.Errorf("it had no key: %v", err)
		}
	}
}

func TestWhatTheRingShows(t *testing.T) {
	t.Run("not installed", func(t *testing.T) {
		r := setUp(t, func(r *rig) { os.Remove(r.home + "/setup") })
		r.ring(Off, "Memo kurulu değil")
		if _, err := r.Ask("a"); !errors.Is(err, ErrNotReady) || r.OpenAssistant() == nil {
			t.Error("it can be asked", err)
		}
	})
	t.Run("not set up", func(t *testing.T) {
		r := setUp(t, func(r *rig) { os.Remove(r.settings) })
		r.ring(Off, "Memo’nun ayarı yapılmadı")
		if _, err := r.Ask("a"); !errors.Is(err, ErrNotReady) || r.woken != 0 {
			t.Error("it can be asked", err)
		}
		r.write(r.settings, "x")
		r.ring(Idle, "yazmaya başla")
		if err := os.Remove(r.settings); err != nil {
			t.Fatal(err)
		}
		r.ring(Off, "Memo’nun ayarı yapılmadı")
	})
	t.Run("set up halfway", func(t *testing.T) {
		var asked atomic.Int32
		r := setUp(t, func(r *rig) { r.status = func() (Model, error) { asked.Add(1); return Model{}, nil } })
		r.ring(Off, "Memo’nun ayarı yapılmadı")
		// The next session knows it from the start, without asking again.
		if model, sure := r.Place.known(); model.Configured || !sure {
			t.Errorf("remembered: %v, %v", model, sure)
		}
		r.write(r.settings, "xx")
		r.soon("it is asked about the new settings", func() bool { return asked.Load() == 2 })
		r.write(r.Place.Verdict, "nonsense")
		if model, sure := r.Place.known(); !model.Configured || sure {
			t.Errorf("from nonsense: %v, %v", model, sure)
		}
	})
	t.Run("the closer look fails", func(t *testing.T) {
		tried := make(chan struct{}, 1)
		r := setUp(t, func(r *rig) { r.status = func() (Model, error) { poke(tried); return Model{}, errors.New("boom") } })
		<-tried
		time.Sleep(30 * time.Millisecond)
		if v := r.View(); v.State != Idle || !v.Model.Configured {
			t.Errorf("got %+v", v)
		}
	})
	t.Run("work in the window", func(t *testing.T) {
		r := setUp(t)
		r.memo.Wake()
		r.soon("Memo answers", func() bool { return r.desk.view().Ready })
		for _, c := range [][5]string{
			{"thinking", "", "", Working, "Düşünüyor"}, {"generating", "", "", Working, "Yanıt hazırlıyor"}, {"tool", "web_search", "", Working, "Web’de arıyor"},
			{"tool", "sys_systemd_manage", "restart", Working, "Hizmeti yeniden başlatıyor"}, {"writing", "write_file", "", Working, "Dosya yazıyor"},
			{"speaking", "", "", Working, "Konuşuyor"}, {"waiting", "run_command", "", Waiting, "Memo bir şey soruyor"}, {"tool", "brand_new", "", Working, "Bir iş yapıyor"},
			{"done", "", "", Idle, "yazmaya başla"}, {"some new state", "", "", Idle, "yazmaya başla"},
		} {
			r.memo.Does(c[0], c[1], c[2])
			r.ring(c[3], c[4])
		}
		r.memo.Does("thinking", "", "")
		r.ring(Working, "Düşünüyor")
		r.memo.Sleep(true) // it fell over in the middle
		r.ring(Idle, "yazmaya başla")
		r.soon("Memo is gone", func() bool { return !r.desk.view().Ready })
		r.memo.Does("idle", "", "")
		r.memo.Wake() // at another port
		r.soon("Memo is back", func() bool { return r.desk.view().Ready })
	})
}

// Each way it can go wrong has its sentence, the ring shows it for a while, and
// another try is one word away.
func TestFailures(t *testing.T) {
	for name, c := range map[string]struct {
		play func(*memotest.Turn)
		want string
	}{
		"a message of a program": {func(turn *memotest.Turn) { turn.End("⚠️ openai: status 500: {\"error\":\"x\"}") }, saidError.TR},
		"a sentence of Memo": {func(turn *memotest.Turn) {
			turn.End("⚠️ Sağlayıcı kimliğini doğrulayamadı: API anahtarı geçersiz, silinmiş ya da süresi dolmuş olabilir. Ayarlar › API Sağlayıcıları'ndan anahtarı kontrol et. (HTTP 401)")
		}, "Sağlayıcı kimliğini doğrulayamadı: API anahtarı geçersiz, silinmiş ya da süresi dolmuş olabilir. Ayarlar › API Sağlayıcıları'ndan anahtarı kontrol et."},
		"it falls over": {func(turn *memotest.Turn) { turn.Say("Bir ") }, saidBroken.TR},
	} {
		r := setUp(t)
		r.memo.Play = func(turn *memotest.Turn) {
			if name == "it falls over" {
				turn.Say("Bir ")
				r.memo.Fall()
				return
			}
			c.play(turn)
		}
		id := r.ask("neden")
		if now := r.end(id); now.State != Failed || now.Answer != c.want {
			t.Errorf("%s: %+v", name, now)
		}
		r.ring(Failed, c.want)
		if got := r.desk.heard(); got[len(got)-1] != "error "+c.want {
			t.Errorf("%s: heard %q", name, got)
		}
		r.ring(Idle, "yazmaya başla") // after a while
		r.memo.Play = func(turn *memotest.Turn) { turn.Final("Çünkü.") }
		if err := r.Retry(id); err != nil {
			t.Fatal(name, err)
		}
		r.soon("another try works", func() bool {
			now := r.Current()
			return now.ID != id && now.Ask == "neden" && now.Answer == "Çünkü."
		})
	}
	t.Run("it does not start", func(t *testing.T) {
		r := setUp(t, func(r *rig) { r.wake = errors.New("systemd: StartUnit for memo.service ended with \"failed\"") })
		if now := r.end(r.ask("merhaba")); now.State != Failed || now.Answer != saidAsleep.TR {
			t.Errorf("got %+v", now)
		}
		if got := r.desk.showed(); !slices.Contains(got, "working Uyanıyor") {
			t.Errorf("the ring showed %q", got)
		}
	})
}

func TestStop(t *testing.T) {
	r := setUp(t)
	gone := make(chan struct{})
	r.memo.Play = func(turn *memotest.Turn) {
		turn.Step("tool_executing", "s1", "working", "run_command", `{"command":"sleep 100"}`)
		<-turn.Gone()
		close(gone)
	}
	id := r.ask("uyu")
	r.ring(Working, "Komut çalıştırıyor")
	r.haled.asks("P1", "Memo", "uyu", deniz)
	r.haled.asks("P2", "Memo", "başka bir şey", deniz)
	r.haled.asks("P3", "~/Memo", "uyu", deniz)
	r.haled.asks("P4", "Memo", "uyu", deniz)
	r.soon("all of them wait", func() bool { return r.desk.view().Pending == 4 })
	if err := r.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if now := r.end(id); now.State != "cancelled" || now.Answer != "Durduruldu" {
		t.Errorf("got %+v", now)
	}
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Error("Memo goes on")
	}
	r.soon("what it asked for is withdrawn", func() bool { return r.haled.called() == "cancel P4, cancel P1" })
	r.haled.settle("P2")
	r.haled.settle("P3")
	r.ring(Idle, "yazmaya başla")
	if err := r.Cancel(id); err != nil {
		t.Errorf("stopping it again: %v", err)
	}
	if events, _ := r.Flow(1, 0); events[0].State != api.StateDone || events[0].Detail.TR != "Durduruldu" {
		t.Errorf("in the flow: %+v", events[0])
	}
	if err := r.Cancel("nothing"); !errors.Is(err, ErrUnknown) {
		t.Errorf("stopping what does not exist: %v", err)
	}
	if err := r.Cancel("E7"); err != nil || !strings.HasSuffix(r.haled.called(), "cancel E7") {
		t.Errorf("stopping an event of haled: %v, %s", err, r.haled.called())
	}
}

func TestAskChecks(t *testing.T) {
	r := setUp(t)
	r.memo.Play = func(turn *memotest.Turn) { time.Sleep(50 * time.Millisecond); turn.Final("") }
	for ask, want := range map[string]error{"": ErrInvalid, " \n ": ErrInvalid, strings.Repeat("a", MaxAsk+1): ErrTooLong} {
		if _, err := r.Ask(ask); !errors.Is(err, want) {
			t.Errorf("%.10q: %v", ask, err)
		}
	}
	// Many callers at once: one gets through.
	var all sync.WaitGroup
	results := make(chan error, 30)
	for i := range 30 {
		all.Go(func() { _, err := r.Ask(fmt.Sprint(i)); results <- err })
	}
	all.Wait()
	close(results)
	through := 0
	for err := range results {
		if err == nil {
			through++
		} else if !errors.Is(err, ErrBusy) {
			t.Error(err)
		}
	}
	if through != 1 {
		t.Errorf("%d requests got through at once", through)
	}
	r.soon("an empty answer still ends", func() bool { return r.Current().Answer == "Bitti." })
	if len(r.memo.Sent) != 1 {
		t.Errorf("Memo heard %q", r.memo.Sent)
	}
}
