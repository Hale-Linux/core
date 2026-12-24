package session

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/memotest"
	"github.com/Hale-Linux/core/internal/notify"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/text"
)

const command = `{"command":"rm -r ~/İndirilenler/eski"}`

// Memo wants to run a command: only a person may let it.
func TestQuestion(t *testing.T) {
	r := setUp(t)
	r.memo.Play = func(turn *memotest.Turn) {
		turn.Step("tool_executing", "s1", "working", "read_file", `{}`)
		turn.Step("tool_result", "s1", "done", "read_file", `{}`)
		if turn.Ask("q1", "s2", "run_command", command) {
			turn.Step("tool_executing", "s2", "working", "run_command", command)
			turn.Step("tool_result", "s2", "done", "run_command", command)
			turn.Final("Sildim.")
			return
		}
		turn.Step("permission_denied", "s2", "refused", "run_command", command)
		turn.Final("Silmedim.")
	}
	id := r.ask("eski kurulumları sil")
	r.ring(Waiting, "Memo bir komut çalıştırmak istiyor")
	now := r.Current()
	if want := (api.Waiting{ID: "q1", Title: "Memo bir komut çalıştırmak istiyor", Text: "rm -r ~/İndirilenler/eski", Where: "here"}); now.State != Waiting || now.Pending == nil || *now.Pending != want {
		t.Errorf("the question: %+v, %+v", now, now.Pending)
	}
	if v := r.desk.view(); v.Pending != 0 { // the approval screen knows nothing about it
		t.Errorf("the ring: %+v", v)
	}
	for _, wrong := range []string{"", "q2", id} {
		if err := r.Decide(wrong, true); !errors.Is(err, ErrUnknown) {
			t.Errorf("%q can be decided: %v", wrong, err)
		}
	}
	if err := r.Decide("q1", true); err != nil {
		t.Fatal(err)
	}
	if now := r.end(id); now.Answer != "Sildim." || now.Pending != nil || now.Steps[1] != (api.Step{Name: "Komut çalıştırdı", State: "done"}) {
		t.Errorf("allowed: %+v", now)
	}
	if err := r.Decide("q1", true); !errors.Is(err, ErrUnknown) {
		t.Errorf("it can be allowed twice: %v", err)
	}
	r.end(id)

	id = r.ask("eski kurulumları sil")
	r.ring(Waiting, "Memo bir komut çalıştırmak istiyor")
	if err := r.Decide("q1", false); err != nil {
		t.Fatal(err)
	}
	if now := r.end(id); now.Answer != "Silmedim." || now.Steps[1] != (api.Step{Name: "Komut çalıştırıyor", Found: "İzin verilmedi", State: "failed"}) {
		t.Errorf("refused: %+v", now)
	}
}

// Messages appear only when nobody looks, and go when the matter is settled.
func TestMessages(t *testing.T) {
	r := setUp(t)
	args := command
	r.memo.Play = func(turn *memotest.Turn) {
		if turn.Ask("q1", "s1", "run_command", args) {
			turn.Step("tool_result", "s1", "done", "run_command", args)
			turn.Final("**Sildim.** Klasör boş.")
			return
		}
		turn.End("x")
	}
	has := func(what string, want ...string) {
		t.Helper()
		r.soon(what, func() bool { return slices.Equal(r.board.all(), want) || len(want) == 0 && len(r.board.all()) == 0 })
	}
	id := r.ask("eski kurulumları sil")
	has("the question", "Memo bir komut çalıştırmak istiyor | rm -r ~/İndirilenler/eski | İzin ver, İzin verme")
	r.board.choose("yes")
	r.soon("the end", func() bool { return r.desk.ended(id) })
	has("the end", "eski kurulumları sil | Sildim. Klasör boş. | Memo’da aç")
	r.board.choose(notify.Default)
	if !slices.Equal(r.windows, []string{"chat1 token"}) {
		t.Errorf("the window opened with %q", r.windows)
	}
	r.board.messages = map[uint32]notify.Message{}

	// A long command cannot be allowed on a message that may not show all of it.
	args = `{"command":"echo ` + strings.Repeat("a ", 200) + `; rm -r ~"}`
	id = r.ask("eski kurulumları sil")
	has("a long question", "Memo bir komut çalıştırmak istiyor | Buraya sığmıyor, tamamı Memo’nun penceresinde. | Memo’da aç, İzin verme")
	r.board.choose("no")
	r.soon("the end", func() bool { return r.desk.ended(id) })
	has("the failure", "Olmadı: eski kurulumları sil | "+saidError.TR+" | Yeniden dene")
	r.board.messages = map[uint32]notify.Message{}

	// Somebody looks: the desktop reads what goes on whenever something changes.
	args = command
	r.memo.Play = func(turn *memotest.Turn) { turn.Final("Evet.") }
	id = r.ask("tamam mı")
	r.end(id)
	time.Sleep(3 * r.Pace.NotSeen)
	if got := r.board.all(); len(got) > 0 {
		t.Errorf("there is a message although somebody looked: %q", got)
	}
}

// What haled wants to have approved is shown, and leads to the approval screen.
func TestApproval(t *testing.T) {
	r := setUp(t)
	next := make(chan struct{})
	r.memo.Play = func(turn *memotest.Turn) {
		turn.Step("tool_executing", "s1", "working", "sys_systemd_manage", `{"action":"restart","unit":"bluetooth"}`)
		<-next
		turn.Step("tool_result", "s1", "waiting", "sys_systemd_manage", `{"action":"restart","unit":"bluetooth"}`)
		<-next
		turn.Step("tool_result", "s1", "done", "sys_systemd_manage", `{"action":"restart","unit":"bluetooth"}`)
		turn.Final("Yeniden başladı.")
	}
	id := r.ask("kulaklık bağlanmıyor")
	r.ring(Working, "Bluetooth’u yeniden başlatıyor")
	r.haled.asks("P9", "Memo", "kulaklık bağlanmıyor", deniz+1) // of somebody else
	r.haled.asks("P0", "Memo", "başka bir iş", deniz)
	r.haled.asks("P1", "Memo", "kulaklık bağlanmıyor", deniz)
	r.haled.asks("P2", "Terminal (hale)", "", deniz)
	r.haled.asks("P6", "~/Memo", "kulaklık bağlanmıyor", deniz) // only its name is Memo
	next <- struct{}{}
	r.ring(Waiting, "Bluetooth yeniden başlatılacak")
	r.soon("four of them wait", func() bool { return r.desk.view().Pending == 4 })
	now := r.Current()
	if want := (api.Waiting{ID: "P1", Title: "Bluetooth yeniden başlatılacak", Text: "Hizmet kapanıp yeniden açılır. Kulaklık kopar.", Where: "approval"}); now.State != Waiting || now.Pending == nil || *now.Pending != want {
		t.Errorf("got %+v, %+v", now, now.Pending)
	}
	if now.Steps[0] != (api.Step{Name: "Bluetooth’u yeniden başlatıyor", State: "working"}) {
		t.Errorf("the step: %+v", now.Steps[0])
	}
	if err := r.Decide("P1", true); err != nil || r.haled.called() != "show" {
		t.Errorf("yes: %v, haled was called: %s", err, r.haled.called())
	}
	if !r.waits("P1") {
		t.Error("it was approved from inside the session")
	}
	if err := r.Decide("P9", false); !errors.Is(err, ErrUnknown) {
		t.Errorf("a request of somebody else: %v", err)
	}
	if err := r.Decide("P0", false); err != nil || r.haled.called() != "show, cancel P0" {
		t.Errorf("no: %v, haled was called: %s", err, r.haled.called())
	}
	r.haled.settle("P1")
	r.haled.settle("P2")
	r.haled.settle("P6")
	next <- struct{}{}
	if now := r.end(id); now.Pending != nil || now.State != "done" {
		t.Errorf("at the end: %+v", now)
	}

	// Nobody looks at the desktop.
	time.Sleep(2 * r.Pace.NotSeen)
	r.board.messages = map[uint32]notify.Message{}
	r.haled.asks("P3", "Memo", "", deniz)
	r.haled.asks("P4", "Terminal (hale)", "", deniz) // the terminal says it
	r.haled.asks("P5", "~/Memo", "", deniz)
	r.haled.asks("P7", "~/Hale", "", deniz) // must not keep quiet about itself
	r.haled.asks("P8", "Hale Merkezi", "", deniz)
	r.haled.asks("P9", "Memo/Claude", "", deniz) // Memo, for Claude
	const about = " onayını bekliyor | Bluetooth yeniden başlatılacak | Onay ekranını aç, Vazgeç"
	want := []string{"Bir program" + about, "Bir program" + about, "Claude" + about, "Hale Merkezi" + about, "Memo" + about}
	r.soon("messages", func() bool { return slices.Equal(r.board.all(), want) })
	r.board.choose("open")
	r.soon("the screen opens", func() bool { return strings.HasSuffix(r.haled.called(), "show") })
	r.board.choose("no")
	for _, id := range []string{"P3", "P4", "P5", "P7", "P8", "P9"} {
		r.haled.settle(id)
	}
	r.soon("the messages go", func() bool { return len(r.board.all()) == 0 })
	r.ring(Idle, "yazmaya başla")
}

// A new version that got ready by itself is told, once, and not after every login.
func TestUpdateIsTold(t *testing.T) {
	r := setUp(t)
	r.soon("haled is heard", func() bool { r.haled.mu.Lock(); defer r.haled.mu.Unlock(); return r.haled.hear != nil })
	upgrade := func(id, state, undo, actor string, began time.Time) {
		r.haled.does(api.Event{ID: id, Time: began.UnixMilli(), Actor: actor, Tool: "sys_package_env", Action: "bootc_upgrade", State: state, Undo: undo,
			Title: text.New("Sistem güncellemesi hazır", "The system update is ready"), Detail: text.New("Bilgisayarı yeniden başlatınca sürüm 45.2 geçer.", "…")})
		time.Sleep(20 * time.Millisecond)
	}
	before := time.Now().Add(-time.Hour)
	upgrade("OLD", api.StateDone, api.UndoYes, api.ActorSystem, before)        // was ready before this login
	upgrade("NOTHING", api.StateDone, api.UndoNo, api.ActorSystem, time.Now()) // there was no new version
	upgrade("ASKED", api.StateDone, api.UndoYes, api.ActorUser, time.Now())    // who asked for it knows
	upgrade("FAILED", api.StateFailed, api.UndoNo, api.ActorSystem, time.Now())
	if got := r.board.all(); len(got) > 0 {
		t.Errorf("nobody needs to know: %q", got)
	}
	want := []string{"Sistem güncellemesi hazır | Bilgisayarı yeniden başlatınca sürüm 45.2 geçer. | "}
	upgrade("NEW", api.StateRunning, api.UndoNo, api.ActorSystem, before) // it began before the login
	upgrade("NEW", api.StateDone, api.UndoYes, api.ActorSystem, before)
	r.soon("the message", func() bool { return slices.Equal(r.board.all(), want) })
	r.haled.does(api.Event{ID: "X", Action: "restart"})
	time.Sleep(20 * time.Millisecond)
	if got := r.board.all(); !slices.Equal(got, want) {
		t.Errorf("told again: %q", got)
	}
}

func TestFlowIsMerged(t *testing.T) {
	r := setUp(t)
	r.memo.Play = func(turn *memotest.Turn) { turn.Final("Bitti.") }
	long := strings.Repeat("çok uzun bir istek ", 40) + "son"
	id := r.ask(long)
	r.end(id)
	at := func(id string, ago time.Duration, reason string) api.Event {
		return api.Event{ID: id, Time: time.Now().Add(-ago).UnixMilli(), Title: text.Same(id), Reason: reason, State: api.StateDone, Undo: api.UndoYes}
	}
	r.haled.events = []api.Event{at("NEW", -time.Second, quote(long)), at("OLD", time.Hour, "x"), at("OLDER", 2*time.Hour, "y")}
	order := func(limit int, before int64) string {
		t.Helper()
		events, err := r.Flow(limit, before)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, e := range events {
			ids = append(ids, strings.ReplaceAll(e.ID, id, "ASK"))
		}
		return strings.Join(ids, " ")
	}
	if got := order(10, 0); got != "NEW ASK OLD OLDER" {
		t.Errorf("got %s", got)
	}
	if got := order(2, 0); got != "NEW ASK" {
		t.Errorf("two of them: %s", got)
	}
	if got := order(2, r.haled.events[1].Time+1); got != "OLD OLDER" {
		t.Errorf("the next page: %s", got)
	}
	// The desktop looks for what a request changed by its words.
	if events, _ := r.Flow(10, 0); events[0].Reason != strings.TrimSpace(long) || events[1].Reason != strings.TrimSpace(long) || events[2].Reason != "x" {
		t.Errorf("reasons: %.30q, %.30q, %q", events[0].Reason, events[1].Reason, events[2].Reason)
	}
	r.haled.broken = errors.New("the bus is slow")
	if events, err := r.Flow(10, 0); err == nil {
		t.Errorf("half of the flow looks like all of it: %v", events)
	}
	r.haled.broken = nil
	if a, err := r.Undo("OLD"); err != nil || a.Status != api.StatusOK || r.haled.called() != "undo OLD" {
		t.Errorf("undo: %+v, %v", a, err)
	}
	if _, err := r.Undo("nothing"); !errors.Is(err, ErrUnknown) {
		t.Errorf("undo of nothing: %v", err)
	}
	if _, err := r.Undo(id); !errors.Is(err, ErrInvalid) {
		t.Errorf("undo of an answer: %v", err)
	}
	if err := r.Retry("OLD"); err != nil || !strings.HasSuffix(r.haled.called(), "retry OLD") {
		t.Errorf("retry: %v", err)
	}
	flows := r.desk.flowChanges()
	r.haled.hear("EventsChanged", 0)
	r.soon("the desktop hears about it", func() bool { return r.desk.flowChanges() > flows })
}

func TestMoodIsFollowed(t *testing.T) {
	r := setUp(t)
	if v := r.View(); v.Mood != Night || v.MoodChoice != Auto {
		t.Errorf("got %+v", v)
	}
	r.soon("the login screen knows", func() bool { return r.haled.told() == "auto" })
	if err := r.SetMood(Day); err != nil {
		t.Fatal(err)
	}
	r.soon("day", func() bool { v := r.desk.view(); return v.Mood == Day && v.MoodChoice == Day })
	r.write(r.home+"/kdeglobals", "[General]\nColorScheme=HaleGece\n[KDE]\nAutomaticLookAndFeel=true\n") // in the settings of Plasma
	r.soon("night again", func() bool { v := r.desk.view(); return v.Mood == Night && v.MoodChoice == Auto })
	r.soon("the login screen knows it all", func() bool { return r.haled.told() == "auto day auto" })
	for range 3 { // the clock changes the look, or something else in the file: nothing new
		r.write(r.home+"/kdeglobals", "[General]\nColorScheme=HaleGunduz\n[KDE]\nAutomaticLookAndFeel=true\n")
		time.Sleep(3 * r.Pace.Settled)
	}
	if r.haled.told() != "auto day auto" {
		t.Errorf("told %q", r.haled.told())
	}
	if err := r.SetMood("dusk"); !errors.Is(err, ErrInvalid) {
		t.Errorf("got %v", err)
	}
}

// When haled cannot take it, it is told again a few times, and never without end.
func TestMoodIsToldAgain(t *testing.T) {
	r := setUp(t, func(r *rig) { r.haled.away = errors.New("busy") })
	r.soon("three times", func() bool { return len(strings.Fields(r.haled.told())) >= 3 })
	r.haled.mu.Lock()
	r.haled.away, r.haled.moods = nil, nil
	r.haled.mu.Unlock()
	r.soon("once more", func() bool { return r.haled.told() == "auto" })

	refused := setUp(t, func(r *rig) { r.haled.away = system.ErrAway })
	refused.soon("told", func() bool { return refused.haled.told() != "" })
	time.Sleep(20 * time.Millisecond)
	if refused.haled.told() != "auto" {
		t.Errorf("told %q", refused.haled.told())
	}
}
