package notify

import (
	"context"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/bustest"
)

// board stands in for the desktop.
type board struct {
	shown  chan []any
	closed chan uint32
	next   uint32
}

func (b *board) Notify(app string, replaces uint32, icon, title, body string, actions []string, hints map[string]dbus.Variant, limit int32) (uint32, *dbus.Error) {
	b.shown <- []any{app, replaces, title, body, actions, hints["desktop-entry"].Value(), limit}
	if replaces != 0 {
		return replaces, nil
	}
	b.next++
	return b.next, nil
}

func (b *board) CloseNotification(id uint32) *dbus.Error { b.closed <- id; return nil }

func TestMessages(t *testing.T) {
	bus := bustest.New(t)
	b := &board{shown: make(chan []any, 9), closed: make(chan uint32, 9)}
	desktop := bus.Own(name)
	if err := desktop.Export(b, path, name); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c := New(bus.Connect(), "Memo", "com.memo.memo_flutter")
	keys := make(chan string, 9)
	id, err := c.Show(ctx, Message{Title: "Bitti\n", Text: "<b>7</b> & 8", Actions: []Action{{Default, "Göster"}, {"no", "Kapat"}}, Stay: true}, func(key, token string) { keys <- key + token })
	if err != nil || id != 1 {
		t.Fatal(id, err)
	}
	got := <-b.shown
	if got[0] != "Memo" || got[2] != "Bitti" || got[3] != "&lt;b&gt;7&lt;/b&gt; &amp; 8" || got[5] != "com.memo.memo_flutter" || got[6] != int32(0) || len(got[4].([]string)) != 4 {
		t.Errorf("the desktop got %v", got)
	}
	say := func(signal string, args ...any) {
		t.Helper()
		if err := desktop.Emit(path, name+"."+signal, args...); err != nil {
			t.Fatal(err)
		}
	}
	hears := func(want string) {
		t.Helper()
		select {
		case key := <-keys:
			if key != want {
				t.Errorf("chosen %q, want %q", key, want)
			}
		case <-time.After(time.Second):
			if want != "" {
				t.Errorf("%q was not heard", want)
			}
		}
	}
	say("ActionInvoked", uint32(77), Default) // of another program
	say("ActivationToken", uint32(77), "-of-another")
	say("ActivationToken", id, "-token")
	say("ActionInvoked", id, "no")
	hears("no-token")
	say("ActionInvoked", id, Default) // only the first choice counts
	hears("")

	id, err = c.Show(ctx, Message{Title: "A", Actions: []Action{{Default, "Göster"}}}, func(key, token string) { keys <- key + token })
	if err != nil {
		t.Fatal(err)
	}
	if got := <-b.shown; got[6] != int32(-1) {
		t.Errorf("the desktop got %v", got)
	}
	if err := c.Close(ctx, id); err != nil || <-b.closed != id {
		t.Error("it was not taken away", err)
	}
	say("ActionInvoked", id, Default)
	hears("")
	if id2, err := c.Show(ctx, Message{Title: "B", Replaces: id}, nil); err != nil || id2 != id {
		t.Error(id2, err)
	}
}
