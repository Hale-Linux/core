package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/text"
)

// desk pretends to be both services.
type desk struct {
	events  []api.Event
	pending []api.Pending
	mode    string
	answer  api.Answer
	first   []api.Answer // to be given before answer
	life    []api.Event  // what Follow tells
	calls   []string
	err     error
	state   State
	pieces  [][2]string
}

func (d *desk) call(format string, args ...any) {
	d.calls = append(d.calls, fmt.Sprintf(format, args...))
}

func (d *desk) Events(_ context.Context, limit int, _ int64) ([]api.Event, error) {
	return d.events[:min(limit, len(d.events))], d.err
}
func (d *desk) Pending(context.Context) ([]api.Pending, error) { return d.pending, d.err }
func (d *desk) Execute(_ context.Context, r api.Request) (api.Answer, error) {
	d.call("%s.%s", r.Tool, r.Action)
	if len(d.first) > 0 {
		a := d.first[0]
		d.first = d.first[1:]
		return a, d.err
	}
	return d.answer, d.err
}
func (d *desk) Undo(_ context.Context, id string) (api.Answer, error) {
	d.call("undo %s", id)
	return d.answer, d.err
}
func (d *desk) Mode(context.Context) (string, error) { return d.mode, d.err }
func (d *desk) SetMode(_ context.Context, mode string) (api.Answer, error) {
	d.call("mode %s", mode)
	return d.answer, d.err
}
func (d *desk) Cancel(_ context.Context, id string) error { d.call("cancel %s", id); return nil }
func (d *desk) Lockdown(context.Context) error            { d.call("lockdown"); return d.err }
func (d *desk) Follow(ctx context.Context, id string, tell func(api.Event)) (api.Event, error) {
	var last api.Event
	for _, e := range d.life {
		last = e
		tell(e)
	}
	if last.State == api.StateWaiting || last.State == api.StateRunning {
		<-ctx.Done()
		return last, ctx.Err()
	}
	return last, nil
}

type window struct{ *desk }

func (w window) State(context.Context) (State, error) { return w.state, w.err }
func (w window) Flow(ctx context.Context, limit int) ([]api.Event, error) {
	return w.Events(ctx, limit, 0)
}
func (w window) Undo(ctx context.Context, id string) (api.Answer, error) { return w.desk.Undo(ctx, id) }
func (w window) Ask(_ context.Context, q string, hear func(kind, text string)) error {
	w.call("ask %s", q)
	for _, p := range w.pieces {
		hear(p[0], p[1])
	}
	return w.err
}

func event(id, state, undo, tr, en string) api.Event {
	return api.Event{ID: id, State: state, Undo: undo, Title: text.New(tr, en), Tool: "sys_systemd_manage", Action: "restart", Actor: "memo",
		Time: time.Now().Add(-time.Second).UnixMilli(), Detail: text.New("Çalışıyor.", "It is running."), Reason: "bak", Asked: &api.Asker{Who: "Memo", Path: "/home/deniz/Memo"}}
}

// run returns what the command printed and its exit code.
func run(t *testing.T, d *desk, lang string, args ...string) (out, errs string, code int) {
	t.Helper()
	var o, e bytes.Buffer
	a := App{Out: &o, Err: &e, In: strings.NewReader(""), Lang: lang, Release: "NAME=x\nPRETTY_NAME=\"Hale 0.1\"\n",
		System: func() (System, error) { return d, nil }, Session: func() (Session, error) { return window{d}, nil }}
	code = a.Run(t.Context(), args)
	return o.String(), e.String(), code
}

func wants(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("%q is missing in\n%s", p, got)
		}
	}
}

func TestShows(t *testing.T) {
	d := &desk{mode: "hybrid", state: State{State: "waiting", Word: "Onayını bekliyor", Detail: "Bluetooth"},
		pending: []api.Pending{{Title: text.New("Bluetooth yeniden başlatılacak", "Bluetooth will be restarted")}},
		events: []api.Event{event("B", api.StateDone, api.UndoYes, "Krita kuruldu", "Krita installed"),
			event("A", api.StateFailed, api.UndoNo, "Yazıcı başlatılamadı", "The printer could not be started")}}
	out, _, code := run(t, d, "tr")
	if code != 0 {
		t.Errorf("exit code %d", code)
	}
	wants(t, out, "◌ Onayını bekliyor, Bluetooth", "Memo       onayınla çalışıyor", "Bekleyen   Bluetooth yeniden başlatılacak. Onay ekranı: Ctrl+Alt+Shift+Esc", "Sistem     Hale 0.1", "Son iş     Krita kuruldu, ")
	out, _, _ = run(t, d, "tr", "flow")
	wants(t, out, "Bugün", "1  ", "○ Krita kuruldu", "Geri almak için: hale undo 1", "× Yazıcı başlatılamadı")
	out, _, _ = run(t, d, "en", "flow", "1")
	wants(t, out, "Today", "Krita installed", "To take it back: hale undo 1")
	if strings.Contains(out, "printer") || strings.Contains(out, "\x1b") {
		t.Errorf("got\n%s", out)
	}
	out, _, _ = run(t, d, "en", "log", "--json", "1")
	wants(t, out, `"id":"B"`, `"undo":"yes"`)
	out, _, _ = run(t, d, "tr", "log")
	wants(t, out, "sys_systemd_manage.restart", "A\n", "Kim istedi: Memo /home/deniz/Memo\n", `Gerekçe: "bak"`)
	out, _, _ = run(t, d, "tr", "_undoable")
	wants(t, out, "1\tKrita kuruldu, ")
	out, _, _ = run(t, d, "tr", "mode")
	wants(t, out, "hybrid: onayınla çalışıyor")

	d.err = system.ErrMissing
	out, errs, code := run(t, d, "tr", "status")
	if code != 1 {
		t.Errorf("exit code %d", code)
	}
	wants(t, out+errs, "· Kapalı, oturum hizmeti çalışmıyor", "Hale’nin sistem hizmeti çalışmıyor.")
	d = &desk{}
	out, _, _ = run(t, d, "tr", "flow")
	wants(t, out, "Henüz bir şey yapılmadı.")
}

func TestActs(t *testing.T) {
	waiting, running := event("U", api.StateWaiting, "no", "Krita kaldırılacak", ""), event("U", api.StateRunning, "no", "Krita kaldırılıyor", "")
	done := event("U", api.StateDone, "no", "Krita kaldırıldı", "")
	d := &desk{answer: api.Answer{Status: api.StatusPending, SnapshotID: "U"}, life: []api.Event{waiting, running, done},
		events: []api.Event{event("C", api.StateDone, api.UndoNo, "Yeniden başladı", ""), event("B", api.StateDone, api.UndoYes, "Krita kuruldu", ""), event("A", api.StateDone, api.UndoYes, "Gimp kuruldu", "")}}
	out, _, code := run(t, d, "tr", "undo")
	if code != 0 || d.calls[0] != "undo B" {
		t.Errorf("exit code %d, %q", code, d.calls)
	}
	wants(t, out, "◌ Krita kaldırılacak", "Ctrl+Alt+Shift+Esc", "◔ Krita kaldırılıyor", "○ Krita kaldırıldı")
	for arg, id := range map[string]string{"3": "undo A", "a": "undo A", "2": "undo B"} {
		d.calls = nil
		if _, _, code := run(t, d, "tr", "undo", arg); code != 0 || d.calls[0] != id {
			t.Errorf("%s: exit code %d, %q", arg, code, d.calls)
		}
	}
	for _, args := range [][]string{{"undo", "1"}, {"undo", "9"}, {"undo", "2", "3"}, {"mode", "root"}, {"mode", "hybrid", "x"}, {"flow", "0"}, {"flow", "x"}, {"lock", "now"}, {"update", "now"}, {"ask"}, {"ask", " "}, {"dance"}} {
		d.calls = nil
		if _, errs, code := run(t, d, "tr", args...); code == 0 || errs == "" || len(d.calls) != 0 {
			t.Errorf("%q: exit code %d, %q, %q", args, code, errs, d.calls)
		}
	}

	for _, c := range [][]string{{"mode", "KILITLI", "mode locked"}, {"mode", "autonomous", "mode autonomous"}, {"lock", "", "lockdown"}, {"update", "", "sys_package_env.bootc_upgrade"}, {"rollback", "", "sys_package_env.bootc_rollback"}} {
		d.calls = nil
		args := []string{c[0]}
		if c[1] != "" {
			args = append(args, c[1])
		}
		if _, errs, code := run(t, d, "tr", args...); code != 0 || len(d.calls) != 1 || d.calls[0] != c[2] {
			t.Errorf("%q: exit code %d, %q, %q", c, code, errs, d.calls)
		}
	}

	d.answer = api.Answer{Status: api.StatusDenied, Reason: "no", Text: text.New("Bunu yalnızca bilgisayarın yöneticisi yapabilir.", "")}
	if _, errs, code := run(t, d, "tr", "update"); code != 1 || !strings.Contains(errs, "yöneticisi") {
		t.Errorf("exit code %d, %q", code, errs)
	}
	d.answer = api.Answer{Status: api.StatusOK, Text: text.New("Sistem güncel, sürüm 45.", "")}
	if out, _, code := run(t, d, "tr", "update"); code != 0 || !strings.Contains(out, "Sistem güncel") {
		t.Errorf("exit code %d, %q", code, out)
	}
	d.answer, d.life = api.Answer{Status: api.StatusPending, SnapshotID: "U"}, []api.Event{waiting, event("U", api.StateRefused, "no", "Sistem güncellenmedi", "")}
	if out, _, code := run(t, d, "tr", "update"); code != 1 || !strings.Contains(out, "· Sistem güncellenmedi") {
		t.Errorf("exit code %d, %q", code, out)
	}
	if out, _, _ := run(t, &desk{}, "tr", "undo"); out != "" {
		t.Errorf("got %q", out)
	}
}

// In a terminal one line says how far a download is, and goes when it is over.
func TestShowsProgress(t *testing.T) {
	at := func(state string, p *api.Progress) api.Event {
		e := event("U", state, "no", "Sistem güncellemesi indiriliyor", "Downloading the system update")
		e.Detail, e.Progress = text.New("Sürüm 45.2 indiriliyor.", "Downloading version 45.2."), p
		return e
	}
	done := event("U", api.StateDone, "yes", "Sistem güncellemesi hazır", "The system update is ready")
	d := &desk{answer: api.Answer{Status: api.StatusRunning, SnapshotID: "U"}, life: []api.Event{at(api.StateRunning, nil), at(api.StateRunning, &api.Progress{Part: 0.05}),
		at(api.StateRunning, &api.Progress{Part: 0.42, ETA: 130}), at(api.StateRunning, &api.Progress{Part: 0.999, ETA: 3}), done}}
	for terminal, want := range map[bool]string{
		false: "◔ Downloading the system update. Downloading version 45.2.\n○ The system update is ready. It is running.\n",
		true: "◔ Downloading the system update. Downloading version 45.2.\n" + wipe + "  5%" + wipe + "  42%, about 3 minutes left" + wipe + "  99%, less than a minute left" +
			wipe + "○ The system update is ready. It is running.\n",
	} {
		var o, e bytes.Buffer
		a := App{Out: &o, Err: &e, Lang: "en", Terminal: terminal, System: func() (System, error) { return d, nil }}
		if code := a.Run(t.Context(), []string{"update"}); code != 0 || o.String() != want {
			t.Errorf("terminal %v: exit code %d, got\n%q\nwant\n%q", terminal, code, o.String(), want)
		}
	}
	a := App{Lang: "tr"}
	if got := a.progress(api.Progress{Part: 0.42, ETA: 130}); got != "%42, yaklaşık 3 dakika kaldı" {
		t.Errorf("got %q", got)
	}
}

// Ctrl+C while something waits withdraws it.
func TestInterrupt(t *testing.T) {
	d := &desk{answer: api.Answer{Status: api.StatusPending, SnapshotID: "U"}, life: []api.Event{event("U", api.StateWaiting, "no", "Bekliyor", "")}}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	var o, e bytes.Buffer
	a := App{Out: &o, Err: &e, Lang: "tr", System: func() (System, error) { return d, nil }}
	if code := a.Run(ctx, []string{"update"}); code != stopped || d.calls[len(d.calls)-1] != "cancel U" || !strings.Contains(e.String(), "Vazgeçildi.") {
		t.Errorf("exit code %d, %q, %q", code, d.calls, e.String())
	}
}

func TestAsks(t *testing.T) {
	d := &desk{pieces: [][2]string{{"step", "Kayıtları okuyor"}, {"text", "Önce "}, {"text", "bakayım."}, {"text", ""}, {"thinking", "hm"}, {"text", "Kart "}, {"text", "uyuyor."}, {"done", "Kart uyuyor."}}}
	out, errs, code := run(t, d, "tr", "ask", "wifi", "kopuyor")
	if code != 0 || out != "Kart uyuyor.\n" || errs != "· Kayıtları okuyor\n" || d.calls[0] != "ask wifi kopuyor" {
		t.Errorf("exit code %d, %q, %q, %q", code, out, errs, d.calls)
	}
	// In a terminal the answer grows as it comes and is not repeated at the end.
	var o, e bytes.Buffer
	a := App{Out: &o, Err: &e, Lang: "tr", Terminal: true, Session: func() (Session, error) { return window{d}, nil }}
	if code := a.Run(t.Context(), []string{"ask", "x"}); code != 0 || o.String() != "Önce bakayım.\n\nKart uyuyor.\n" {
		t.Errorf("exit code %d, %q", code, o.String())
	}
	d.err = errors.New("boom")
	if _, errs, code := run(t, d, "en", "ask", "x"); code != 1 || !strings.Contains(errs, "boom") {
		t.Errorf("exit code %d, %q", code, errs)
	}
}

func TestQuestionBeforeUndo(t *testing.T) {
	d := &desk{events: []api.Event{event("B", api.StateDone, api.UndoYes, "Krita kuruldu", "Krita installed")}, answer: api.Answer{Status: api.StatusOK, SnapshotID: "U"},
		life: []api.Event{event("U", api.StateDone, "no", "Krita kaldırıldı", "")}}
	for answer, calls := range map[string]int{"e\n": 1, "\n": 1, "h\n": 0, "": 0, "ne\n": 0} {
		d.calls = nil
		var o, e bytes.Buffer
		a := App{Out: &o, Err: &e, In: strings.NewReader(answer), Lang: "tr", Talks: true, System: func() (System, error) { return d, nil }, Session: func() (Session, error) { return window{d}, nil }}
		if a.Run(t.Context(), []string{"undo"}); len(d.calls) != calls || !strings.Contains(o.String(), "Krita kuruldu, ") {
			t.Errorf("%q: %q, %q", answer, d.calls, o.String())
		}
	}
}

func TestPrepare(t *testing.T) {
	const looks, loads = "sys_package_env.bootc_check", "sys_package_env.bootc_upgrade"
	why, look := "", true
	d := &desk{answer: api.Answer{Status: api.StatusOK, Output: `{"running":{}}`, Text: text.New("Sistem güncel, sürüm 45.", "")}}
	var o, e bytes.Buffer
	a := App{Out: &o, Err: &e, Lang: "en", System: func() (System, error) { return d, nil }, NotNow: func(context.Context) (string, bool) { return why, look }}
	prepare := func() int { d.calls = nil; return a.Run(t.Context(), []string{"_prepare"}) }
	if code := prepare(); code != 0 || !slices.Equal(d.calls, []string{looks}) { // nothing new, and no event about that
		t.Errorf("exit code %d, %q", code, d.calls)
	}
	// It asks again until there is an answer, and only then for the download.
	found := api.Answer{Status: api.StatusOK, Output: `{"running":{"version":"45.1"},"available":{"version":"45.2"}}`}
	d.first = []api.Answer{{Status: api.StatusRunning, SnapshotID: "X"}, found}
	if code := prepare(); code != 0 || !slices.Equal(d.calls, []string{looks, looks, loads}) {
		t.Errorf("exit code %d, %q", code, d.calls)
	}
	// Without a network the unit has done its work. When this computer is at fault it
	// fails. What the program said is in the journal both times.
	for _, c := range []struct {
		what   api.Answer
		code   int
		reader []string
	}{
		{api.Answer{Text: text.New("İnternete ulaşılamadı.", "The internet cannot be reached."), Output: "dial tcp: lookup ghcr.io:\nno such host", Remote: true}, 0, []string{"The internet cannot be reached.", "lookup ghcr.io: no such host"}},
		{api.Answer{Text: text.New("Yeni sürüm aranamadı.", "It was not possible to look for a new version."), Output: "Connection reset by peer"}, 1, []string{"not possible to look", "Connection reset by peer"}},
	} {
		c.what.Status = api.StatusFailed
		d.first = []api.Answer{c.what}
		e.Reset()
		if code := prepare(); code != c.code || !slices.Equal(d.calls, []string{looks}) {
			t.Errorf("exit code %d, %q, %s", code, d.calls, e.String())
		}
		wants(t, e.String(), c.reader...)
	}
	// The same when the network leaves in the middle of the download.
	for remote, want := range map[bool]int{true: 0, false: 1} {
		lost := event("X", api.StateFailed, api.UndoNo, "Sistem güncellenemedi", "The system could not be updated")
		lost.Remote = remote
		d.first, d.answer, d.life = []api.Answer{found}, api.Answer{Status: api.StatusFailed, SnapshotID: "X"}, []api.Event{lost}
		if code := prepare(); code != want || !slices.Equal(d.calls, []string{looks, loads}) {
			t.Errorf("remote %t: exit code %d, %q", remote, code, d.calls)
		}
	}
	// With the connection of a phone it looks, so that people hear of a new version, and downloads nothing.
	why, d.first = "the internet connection costs by the byte", []api.Answer{found}
	if code := prepare(); code != 0 || !slices.Equal(d.calls, []string{looks}) || !strings.Contains(o.String(), "there is a new version, but not now: "+why) {
		t.Errorf("exit code %d, %q, %s", code, d.calls, o.String())
	}
	why, look = "no internet", false
	if code := prepare(); code != 0 || len(d.calls) != 0 || !strings.Contains(o.String(), why) {
		t.Errorf("exit code %d, %q, %s", code, d.calls, o.String())
	}
}

func TestHelpHasEverything(t *testing.T) {
	out, _, code := run(t, &desk{}, "tr", "help")
	for _, c := range commands {
		wants(t, out, "  "+c.name, c.what.TR)
		if c.what.EN == "" || c.what.TR == c.what.EN {
			t.Errorf("%s has no words", c.name)
		}
	}
	if code != 0 {
		t.Errorf("exit code %d", code)
	}
}
