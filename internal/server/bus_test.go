package server

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/bustest"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/memotest"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/worldtest"
)

// Every request the assistant can send, through the socket, once in each mode.
// None may be turned away as something that is not understood, and none that
// changes the system may happen without somebody's consent.
func TestReplayEverythingMemoSends(t *testing.T) {
	statuses := []string{api.StatusOK, api.StatusFailed, api.StatusDenied, api.StatusPending}
	for _, mode := range []policy.Mode{policy.Locked, policy.Hybrid, policy.Autonomous} {
		r := newRig(t, func(r *rig) { r.Engine.Times.Hold = 100 * time.Millisecond })
		if err := r.Engine.Lockdown(t.Context(), engine.Caller{UID: worldtest.Deniz}); err != nil {
			t.Fatal(err)
		}
		if mode != policy.Locked {
			screen := r.approver()
			screen.say(`{"op":"subscribe"}`)
			go r.post("/v1/mode", `{"mode":"`+string(mode)+`"}`)
			p := screen.until(withItems(1)).Items[0]
			screen.say(`{"op":"approve","id":%q,"hash":%q,"with":"password"}`, p.ID, p.Hash)
			screen.until(result)
			for r.Engine.Mode() != mode {
				time.Sleep(time.Millisecond)
			}
		}
		for _, m := range memotest.Requests {
			// As the assistant writes it: all values as text, approved or not.
			args := maps.Clone(m.Args)
			if args == nil {
				args = map[string]string{}
			}
			raw, _ := json.Marshal(map[string]any{"tool": m.Tool, "action": m.Action, "args": args, "target_subvol": "", "approved": true, "reason": "şunu bir düzelt"})
			var a api.Answer
			for a.Status == "" || a.Status == api.StatusRunning {
				code, body := r.post("/v1/execute", string(raw))
				if err := json.Unmarshal([]byte(body), &a); err != nil || code != 200 {
					t.Fatalf("%s: %d %s", raw, code, body)
				}
			}
			if !slices.Contains(statuses, a.Status) || (a.Status == api.StatusDenied && a.Reason == "") || (a.Status == api.StatusFailed && a.Reason+a.Output == "") {
				t.Errorf("%s: %+v", raw, a)
			}
			if a.Status == api.StatusPending {
				for _, p := range r.Engine.Pending(engine.Caller{}) {
					if err := r.Engine.Cancel(engine.Caller{}, p.ID); err != nil {
						t.Error(err)
					}
				}
			}
			changes := []string{"start", "stop", "restart", "enable", "disable", "firewall_add_port"}
			if mode != policy.Autonomous && slices.Contains(changes, m.Action) && a.Status == api.StatusOK && !strings.Contains(a.Output, "already") && !strings.Contains(a.Output, "anyway") {
				t.Errorf("%s: %s happened without consent: %+v", mode, raw, a)
			}
		}
		for _, change := range r.Done() {
			// Widgets are of the person's own session, as the power profile is: locked asks.
			widget := strings.HasPrefix(change, "put saat: ") || strings.HasPrefix(change, "remove saat: ")
			if mode != policy.Autonomous && !strings.HasPrefix(change, "power ") && !(widget && mode == policy.Hybrid) {
				t.Errorf("%s: %q happened without consent", mode, change)
			}
		}
	}
}

func TestSystemBus(t *testing.T) {
	bus := bustest.New(t)
	started := make(chan struct{}, 9)
	r := newRig(t, func(r *rig) {
		r.Engine.Times.Hold = 50 * time.Millisecond
		r.Start = func() error { started <- struct{}{}; return nil }
	})
	r.as(engine.Caller{UID: worldtest.Deniz, Actor: api.ActorUser, Asker: api.Asker{Who: "Hale", Known: true}, Direct: true})
	if err := r.ServeBus(bus.Connect()); err != nil {
		t.Fatal(err)
	}
	bustest.Conforms(t, interfaceXML, api.SystemName, methods{})
	if err := New(r.Log, "").ServeBus(bus.Connect()); err == nil {
		t.Error("there can only be one")
	}

	conn := bus.Connect()
	signals := make(chan *dbus.Signal, 100)
	conn.Signal(signals)
	if err := conn.AddMatchSignal(dbus.WithMatchInterface(api.SystemName)); err != nil {
		t.Fatal(err)
	}
	object := conn.Object(api.SystemName, api.SystemPath)
	bustest.Describes(t, object, api.SystemName, false)
	call := func(out any, method string, args ...any) string {
		t.Helper()
		c := object.Call(api.SystemName+"."+method, 0, args...)
		if e := (dbus.Error{}); errors.As(c.Err, &e) {
			return strings.TrimPrefix(e.Name, errorPrefix)
		}
		if out == nil {
			return ""
		}
		var raw string
		if err := c.Store(&raw); err != nil {
			t.Fatal(err)
		}
		if s, ok := out.(*string); ok {
			*s = raw
		} else if err := json.Unmarshal([]byte(raw), out); err != nil {
			t.Fatalf("%s: %q", method, raw)
		}
		return ""
	}

	a := r.execute(restart)
	for a.Status == api.StatusRunning {
		a = r.execute(restart)
	}
	var pending []api.Pending
	if e := call(&pending, "ListPending"); e != "" || len(pending) != 1 || pending[0].ID != a.SnapshotID {
		t.Errorf("got %+v, %s", pending, e)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Error("a person who asks is asked back")
	}
	if e := call(nil, "Cancel", a.SnapshotID); e != "" {
		t.Error(e)
	}
	if e := call(nil, "Cancel", a.SnapshotID); e != "Unknown" {
		t.Errorf("got %q", e)
	}
	if e := call(nil, "ShowApproval"); e != "Unknown" {
		t.Errorf("there is nothing to show: %q", e)
	}
	var events []api.Event
	if e := call(&events, "ListEvents", uint32(10), int64(0)); e != "" || len(events) != 1 || events[0].State != api.StateRefused {
		t.Errorf("got %+v, %s", events, e)
	}
	var answer api.Answer
	if e := call(&answer, "Undo", events[0].ID); e != "" || answer.Status != api.StatusDenied {
		t.Errorf("got %+v, %s", answer, e)
	}
	if e := call(&answer, "Undo", "nothing"); e != "Unknown" {
		t.Errorf("got %q", e)
	}
	if e := call(&answer, "Retry", events[0].ID); e != "" || answer.Status != api.StatusPending {
		t.Errorf("got %+v, %s", answer, e)
	}
	if e := call(&answer, "Execute", `{"tool":"sys_systemd_manage","action":"status","args":{"unit":"cups"}}`); e != "" || answer.Status != api.StatusOK {
		t.Errorf("got %+v, %s", answer, e)
	}
	for _, request := range []string{"", "[]", `{"tool":"hale","action":"mode","args":{"mode":"autonomous"}}`, `{"tool":"sys_systemd_manage","action":"status"}`} {
		if e := call(&answer, "Execute", request); e != "Invalid" {
			t.Errorf("%s: %q", request, e)
		}
	}
	var mode string
	if e := call(&answer, "SetMode", "everything"); e != "Invalid" {
		t.Errorf("got %q", e)
	}
	if e := call(nil, "Lockdown"); e != "" {
		t.Error(e)
	}
	if e := call(&mode, "GetMode"); e != "" || mode != "locked" {
		t.Errorf("got %q, %s", mode, e)
	}
	var rules api.Rules
	if e := call(&rules, "GetRules"); e != "" || rules.Updates != "auto" || len(rules.Kinds) < 5 || rules.Kinds[0].Locked != "run" || rules.Kinds[len(rules.Kinds)-1].Hybrid != "password" {
		t.Errorf("got %+v, %s", rules, e)
	}
	r.With(func() { r.Away[worldtest.Deniz] = true })
	for method, args := range map[string][]any{"Execute": {"{}"}, "Undo": {"x"}, "Retry": {"x"}, "Cancel": {"x"}, "SetMode": {"locked"}, "Lockdown": nil, "ShowApproval": nil} {
		if e := call(nil, method, args...); e != "NotAllowed" {
			t.Errorf("%s from outside: %q", method, e)
		}
	}
	want := map[string]bool{"EventsChanged": false, "PendingChanged": false, "ModeChanged": false}
	deadline := time.After(5 * time.Second)
	for slices.Contains(slices.Collect(maps.Values(want)), false) {
		select {
		case s := <-signals:
			name := strings.TrimPrefix(s.Name, api.SystemName+".")
			if name == "ModeChanged" && s.Body[0] != "locked" || name == "PendingChanged" && s.Body[0].(uint32) > 1 {
				t.Errorf("got %s %v", name, s.Body)
			}
			want[name] = true
		case <-deadline:
			t.Fatalf("heard %v", want)
		}
	}
}

func TestBusTellsWhoCalls(t *testing.T) {
	bus := bustest.New(t)
	seen := make(chan uint32, 1)
	r := newRig(t, func(r *rig) {
		r.Who = func(uid uint32, pid int32) engine.Caller {
			if pid != int32(os.Getpid()) {
				t.Errorf("got pid %d", pid)
			}
			seen <- uid
			return callerOf(uid, pid)
		}
	})
	if err := r.ServeBus(bus.Connect()); err != nil {
		t.Fatal(err)
	}
	if err := bus.Connect().Object(api.SystemName, api.SystemPath).Call(api.SystemName+".ListPending", 0).Err; err != nil {
		t.Fatal(err)
	}
	if uid := <-seen; uid != uint32(os.Getuid()) {
		t.Errorf("got %d", uid)
	}
}
