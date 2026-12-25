package notify

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/bustest"
)

// board stands in for the desktop.
type board struct {
	shown  chan []any
	closed chan uint32

	mu    sync.Mutex
	next  uint32
	first func(id uint32) // happens before the answer
}

func (b *board) Notify(app string, replaces uint32, icon, title, body string, actions []string, hints map[string]dbus.Variant, limit int32) (uint32, *dbus.Error) {
	b.shown <- []any{app, replaces, title, body, actions, hints["desktop-entry"].Value(), limit}
	if replaces != 0 {
		return replaces, nil
	}
	b.mu.Lock()
	b.next++
	id, first := b.next, b.first
	b.mu.Unlock()
	if first != nil {
		first(id)
	}
	return id, nil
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
	c := New(bus.Connect(), Sender{"Memo", "com.memo.memo_flutter"})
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
	// Another program sends the same signals, straight to this connection.
	other, me := bus.Connect(), c.conn.Names()[0]
	for signal, said := range map[string]string{"ActivationToken": "-forged", "ActionInvoked": Default} {
		m := &dbus.Message{Type: dbus.TypeSignal, Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldDestination: dbus.MakeVariant(me), dbus.FieldPath: dbus.MakeVariant(path), dbus.FieldInterface: dbus.MakeVariant(name),
			dbus.FieldMember: dbus.MakeVariant(signal), dbus.FieldSignature: dbus.MakeVariant(dbus.SignatureOf(id, said))}, Body: []any{id, said}}
		if call := other.Send(m, nil); call != nil && call.Err != nil {
			t.Fatal(call.Err)
		}
	}
	hears("")
	say("ActivationToken", id, "-token")
	say("ActionInvoked", id, "no")
	hears("no-token")
	say("ActionInvoked", id, Default) // only the first choice counts
	hears("")

	id, err = c.Show(ctx, Message{From: Sender{"Hale", "hale"}, Title: "A", Actions: []Action{{Default, "Göster"}}}, func(key, token string) { keys <- key + token })
	if err != nil {
		t.Fatal(err)
	}
	if got := <-b.shown; got[0] != "Hale" || got[5] != "hale" || got[6] != int32(-1) {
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

func TestSlowDesktop(t *testing.T) {
	bus := bustest.New(t)
	b := &board{shown: make(chan []any, 9), closed: make(chan uint32, 9)}
	desktop := bus.Own(name)
	if err := desktop.Export(b, path, name); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c := New(bus.Connect(), Sender{"Memo", "com.memo.memo_flutter"})
	keys := make(chan string, 9)
	choose := func(key, _ string) { keys <- key }
	old, err := c.Show(ctx, Message{Title: "A", Actions: []Action{{"a", "A"}}}, choose)
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	b.mu.Lock()
	b.first = func(id uint32) {
		if err := desktop.Emit(path, name+".ActionInvoked", id, "early"); err != nil {
			t.Error(err)
		}
		<-ready
	}
	b.mu.Unlock()
	shown := make(chan error, 1)
	go func() {
		_, err := c.Show(ctx, Message{Title: "B", Actions: []Action{{"early", "B"}}}, choose)
		shown <- err
	}()
	<-b.shown
	<-b.shown
	// The desktop still thinks about the second message: the first one can go.
	if err := c.Close(ctx, old); err != nil || <-b.closed != old {
		t.Error("it was not taken away", err)
	}
	close(ready)
	if err := <-shown; err != nil {
		t.Fatal(err)
	}
	select {
	case key := <-keys:
		if key != "early" {
			t.Errorf("chosen %q", key)
		}
	case <-ctx.Done():
		t.Error("a choice that came before the number of the message was lost")
	}
}

// A desktop that starts again counts from the beginning: the number of a message
// belongs to another program then.
func TestDesktopStartsAgain(t *testing.T) {
	bus := bustest.New(t)
	b := &board{shown: make(chan []any, 9), closed: make(chan uint32, 9)}
	start := func() *dbus.Conn {
		t.Helper()
		desktop := bus.Own(name)
		if err := desktop.Export(b, path, name); err != nil {
			t.Fatal(err)
		}
		return desktop
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c := New(bus.Connect(), Sender{"Memo", "com.memo.memo_flutter"})
	keys := make(chan string, 9)
	before := start()
	id, err := c.Show(ctx, Message{Title: "A", Actions: []Action{{Default, "A"}}, Stay: true}, func(key, _ string) { keys <- key })
	if err != nil {
		t.Fatal(err)
	}
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}
	if err := start().Emit(path, name+".ActionInvoked", id, Default); err != nil {
		t.Fatal(err)
	}
	select {
	case key := <-keys:
		t.Errorf("chosen %q", key)
	case <-time.After(300 * time.Millisecond):
	}
	if err := c.Close(ctx, id); err != nil || len(b.closed) > 0 {
		t.Error("the message of another program was taken away", err)
	}
}
