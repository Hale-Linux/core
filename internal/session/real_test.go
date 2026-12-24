package session

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/bustest"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/memotest"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/server"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/worldtest"
)

// realRig is a session with the real Memo and the real haled. Only the computer
// they change, the model and the people are made up.
type realRig struct {
	*rig
	memo     *memotest.Real
	engine   *engine.Engine
	computer *worldtest.Computer
}

func setUpReal(t *testing.T, think func(memotest.Question) memotest.Reply) *realRig {
	t.Helper()
	dir, err := os.MkdirTemp("", "real") // the path of a socket may not be long
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	r := &realRig{computer: worldtest.New(), memo: memotest.NewReal(t, memotest.Model(t, think), filepath.Join(dir, "sysd.sock"))}

	p, problem, err := policy.Load("../../data/share/policy.json", filepath.Join(dir, "policy.json"))
	if err != nil || problem != nil {
		t.Fatal(err, problem)
	}
	j, err := journal.Open(filepath.Join(dir, "state"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	s := server.New(slog.New(slog.DiscardHandler), "test")
	s.Who = func(_ uint32, pid int32) engine.Caller {
		if int(pid) == os.Getpid() {
			return engine.Caller{UID: worldtest.Deniz, Actor: api.ActorUser, Asker: api.Asker{Who: "Hale", Known: true}, Direct: true}
		}
		return engine.Caller{UID: worldtest.Deniz, Actor: api.ActorMemo, Asker: api.Asker{Who: "Memo", Known: true}}
	}
	r.engine = engine.New(r.computer.World(t, p), j, r.computer, s, slog.New(slog.DiscardHandler))
	s.Engine = r.engine
	s.Engine.Times.Hold = 500 * time.Millisecond
	l, err := net.Listen("unix", filepath.Join(dir, "sysd.sock"))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.ServeRequests(l) }()
	bus := bustest.New(t)
	if err := s.ServeBus(bus.Connect()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close(); s.Engine.Close(); j.Close() })

	r.rig = setUp(t, func(rig *rig) {
		rig.system = system.New(bus.Connect())
		rig.place = &Place{Address: r.memo.Address(), Setup: r.memo.Setup(), Settings: []string{filepath.Join(r.memo.Home, ".memo", "config", "config.yaml"), filepath.Join(r.memo.Home, ".memo", "data", "providers.json")}, Verdict: filepath.Join(rig.home, "memo-status.json"),
			Status: func(context.Context) (Model, error) {
				out, err := r.memo.Run("", r.memo.Setup(), "status")
				if err != nil {
					return Model{}, err
				}
				return readStatus(out, r.memo.Setup()+".json")
			},
			Wake: func(context.Context) error { return r.memo.Start() }}
	})
	return r
}

// ready waits until Memo has been started, has a model, and the session knows it.
func (r *realRig) ready() {
	r.t.Helper()
	if err := r.memo.Start(); err != nil {
		r.t.Fatal(err)
	}
	r.memo.Connect()
	r.soon("Memo is ready", func() bool { v := r.desk.view(); return v.Ready && v.Model.Configured && v.State == Idle })
}

const headphones = "Bluetooth kulaklığım bağlanmıyor, yeniden başlatır mısın?"

// model does what a good model does.
func model(q memotest.Question) memotest.Reply {
	last := ""
	if len(q.Results) > 0 {
		last = q.Results[len(q.Results)-1]
	}
	switch {
	case len(q.Tools) == 0: // a title for the chat, facts worth keeping
		return memotest.Reply{Text: "Bluetooth"}
	case strings.Contains(q.Asked, "say"):
		return memotest.Reply{Text: strings.Repeat("bir iki üç ", 300), Pause: 20 * time.Millisecond}
	case strings.Contains(q.Asked, "boz"):
		return memotest.Reply{Status: 401}
	case strings.Contains(q.Asked, "dosya"):
		if !slices.Contains(q.Tools, "run_command") {
			return memotest.Reply{Tool: "load_tools", Args: `{"groups":["shell"]}`}
		}
		if len(q.Results) < 2 {
			return memotest.Reply{Text: "Klasöre bakıyorum. ", Tool: "run_command", Args: `{"command":"touch deneme.txt"}`}
		}
		return memotest.Reply{Text: "Tamam, dosya konusu bitti."}
	case !strings.Contains(q.Asked, "Bluetooth"):
		return memotest.Reply{Text: "Merhaba."}
	case !slices.Contains(q.Tools, "sys_systemd_manage"):
		return memotest.Reply{Tool: "load_tools", Args: `{"groups":["os"]}`}
	case strings.Contains(last, `"status":"ok"`):
		return memotest.Reply{Text: "Bluetooth yeniden başlatıldı, kulaklığını şimdi bağlayabilirsin."}
	case strings.Contains(last, `"status":"pending_approval"`):
		return memotest.Reply{Text: "Bunun için onayın gerekiyor. ", Tool: "sys_systemd_manage", Args: `{"action":"restart","unit":"bluetooth.service"}`}
	case strings.Contains(last, `"status"`):
		return memotest.Reply{Text: "Yapamadım."}
	}
	return memotest.Reply{Text: "Bluetooth hizmetini yeniden başlatacağım. ", Tool: "sys_systemd_manage", Args: `{"action":"restart","unit":"bluetooth.service"}`}
}

// The whole way with the real programs: a person asks, Memo wants to change the
// computer, haled asks the person, and the desktop can follow all of it.
func TestRealApproval(t *testing.T) {
	r := setUpReal(t, model)
	r.ring(Off, "Memo’nun ayarı yapılmadı")
	r.ready()
	id := r.ask(headphones)
	r.ring(Waiting, "Bluetooth yeniden başlatılacak")
	now := r.Current()
	if now.State != Waiting || now.Pending == nil || now.Pending.Where != api.WhereApproval || r.desk.view().Pending != 1 {
		t.Fatalf("got %+v, %+v", now, now.Pending)
	}
	waiting := r.engine.Pending(engine.Caller{UID: worldtest.Deniz})
	if len(waiting) != 1 || waiting[0].ID != now.Pending.ID || waiting[0].Asked != (api.Asked{Asker: api.Asker{Who: "Memo", Known: true}, Quote: headphones}) {
		t.Fatalf("haled has %+v", waiting)
	}
	if err := r.engine.Approve(t.Context(), waiting[0].ID, waiting[0].Hash, waiting[0].Needs); err != nil {
		t.Fatal(err)
	}
	now = r.end(id)
	if now.State != done || now.Answer != "Bluetooth yeniden başlatıldı, kulaklığını şimdi bağlayabilirsin." || now.Pending != nil {
		t.Errorf("the end: %+v", now)
	}
	if len(now.Steps) != 1 || now.Steps[0].Name != "Bluetooth’u yeniden başlattı" || now.Steps[0].State != done {
		t.Errorf("the steps: %+v", now.Steps)
	}
	if !slices.Equal(r.computer.Done(), []string{"restart bluetooth.service"}) {
		t.Errorf("done: %q", r.computer.Done())
	}
	events, err := r.Flow(10, 0)
	if err != nil || len(events) != 2 || events[1].ID != id || events[0].Actor != api.ActorMemo || events[0].Reason != headphones || events[0].State != api.StateDone {
		t.Errorf("the flow: %+v, %v", events, err)
	}
	r.ring(Idle, "yazmaya başla")
}

// Memo itself asks before it runs a command.
func TestRealQuestion(t *testing.T) {
	r := setUpReal(t, model)
	r.ready()
	for _, allow := range []bool{true, false} {
		id := r.ask("bir dosya oluştur")
		r.ring(Waiting, "Memo bir komut çalıştırmak istiyor")
		now := r.Current()
		if now.Pending == nil || !strings.HasPrefix(now.Pending.Text, "touch deneme.txt") || now.Pending.Where != api.WhereHere {
			t.Fatalf("got %+v, %+v", now, now.Pending)
		}
		if err := r.Decide(now.Pending.ID, allow); err != nil {
			t.Fatal(err)
		}
		if now = r.end(id); now.State != done || now.Answer != "Tamam, dosya konusu bitti." || len(now.Steps) != 1 || (now.Steps[0].State == done) != allow {
			t.Errorf("%v: %+v", allow, now)
		}
	}
}

func TestRealStop(t *testing.T) {
	r := setUpReal(t, model)
	r.ready()
	id := r.ask("yüze kadar say")
	r.soon("it speaks", func() bool { return len(r.Current().Answer) > 100 })
	if err := r.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if now := r.end(id); now.State != cancelled || now.Answer != "Durduruldu" {
		t.Errorf("got %+v", now)
	}
	r.soon("Memo rests", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.activity.State == "idle" })
	if now := r.end(r.ask("merhaba")); now.Answer != "Merhaba." { // and can go on
		t.Errorf("afterwards: %+v", now)
	}
}

func TestRealFailures(t *testing.T) {
	r := setUpReal(t, model)
	r.ready()
	now := r.end(r.ask("boz"))
	if now.State != Failed || !strings.Contains(now.Answer, "API anahtarı geçersiz") || strings.ContainsAny(now.Answer, "()⚠") {
		t.Errorf("the model refuses the key: %+v", now)
	}
	// Memo has ended, as it does with the session, and is woken by the next request.
	r.memo.Stop()
	r.soon("it is gone", func() bool { return !r.desk.view().Ready })
	if now := r.end(r.ask("merhaba")); now.Answer != "Merhaba." {
		t.Errorf("woken up: %+v", now)
	}
}

// Chats, pictures and deletion as the real Memo has them.
func TestRealChats(t *testing.T) {
	r := setUpReal(t, model)
	r.ready()
	r.end(r.ask("merhaba"))
	first := r.desk.view().Chat
	if h, err := r.History(first); err != nil || len(h.Messages) != 2 || h.Messages[0].Text != "merhaba" || h.Messages[1].Text != "Merhaba." || h.Messages[0].Time == 0 {
		t.Fatalf("%+v, %v", h, err)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 64, 64))); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(r.home, "masa üstü.png")
	r.write(file, b.String())
	id, err := r.AskIn("", "şuna bak", []string{file, file})
	if err != nil {
		t.Fatal(err)
	}
	now := r.end(id)
	if now.State != done || now.Chat == first {
		t.Fatalf("%+v", now)
	}
	h, err := r.History(now.Chat)
	if err != nil || len(h.Messages) != 2 || h.Messages[0].Text != "şuna bak" || len(h.Messages[0].Pictures) != 2 {
		t.Fatalf("%+v, %v", h, err)
	}
	if got, err := os.ReadFile(h.Messages[0].Pictures[0]); err != nil || len(got) == 0 {
		t.Errorf("%d bytes, %v", len(got), err)
	}
	chats, err := r.Chats(10)
	if err != nil || len(chats) != 2 {
		t.Fatalf("%+v, %v", chats, err)
	}
	if err := r.DeleteChat(now.Chat); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteChat(now.Chat); !errors.Is(err, ErrUnknown) {
		t.Errorf("deleted twice: %v", err)
	}
	if _, err := r.History(now.Chat); !errors.Is(err, ErrUnknown) {
		t.Errorf("it still has a history: %v", err)
	}
	for _, pictures := range [][]string{nil, {file}} {
		if id, err = r.AskIn(now.Chat, "orada mısın", pictures); err != nil {
			t.Fatal(err)
		}
		if gone := r.end(id); gone.State != Failed || !strings.Contains(gone.Answer, "Bu sohbet artık yok") {
			t.Errorf("%+v", gone)
		}
	}
	if chats, err := r.Chats(10); err != nil || len(chats) != 1 || chats[0].ID != first {
		t.Errorf("%+v, %v", chats, err)
	}

	// Deleted while it works.
	id = r.ask("yüze kadar say")
	r.soon("it speaks", func() bool { return len(r.Current().Answer) > 100 })
	chat := r.Current().Chat
	if err := r.DeleteChat(chat); err != nil {
		t.Fatal(err)
	}
	if now := r.end(id); now.State != cancelled {
		t.Errorf("%+v", now)
	}
	time.Sleep(300 * time.Millisecond) // it must not come back with what was said
	if _, err := r.History(chat); !errors.Is(err, ErrUnknown) {
		t.Errorf("the chat is back: %v", err)
	}
}

// Nobody is signed in to the other assistants of this Memo, so none of them answers.
func TestRealAssistants(t *testing.T) {
	r := setUpReal(t, model)
	r.ready()
	r.end(r.ask("merhaba"))
	r.soon("the others are known", func() bool { return len(r.View().Assistants) > 1 })
	for _, a := range r.View().Assistants[1:] {
		if a.State == api.AssistantReady {
			t.Fatalf("%+v in a new home", a)
		}
		if err := r.SetAssistant(a.ID); !errors.Is(err, ErrNotReady) {
			t.Errorf("%s was chosen: %v", a.ID, err)
		}
		id, err := r.AskWith(a.ID, "gizli bir şey", nil)
		if err != nil {
			t.Fatal(err)
		}
		if now := r.end(id); now.State != Failed || !strings.HasPrefix(now.Answer, a.Name) || now.Chat != "" {
			t.Errorf("%s: %+v", a.ID, now)
		}
	}
	if chats, err := r.Chats(10); err != nil || len(chats) != 1 || chats[0].Assistant != "memo" {
		t.Errorf("%+v, %v", chats, err)
	}
}
