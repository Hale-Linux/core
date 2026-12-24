package server

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/bustest"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/worldtest"
)

// What a command of the assistant wants goes through the tools of Memo, also when
// it would happen without a question.
func TestNoWayAroundTheTools(t *testing.T) {
	r := newRig(t)
	around := engine.Caller{UID: worldtest.Deniz, Actor: api.ActorMemo, Asker: api.Asker{Who: "claude", Path: "/home/deniz/.local/bin/claude"}, Around: true}
	r.as(around)
	for path, body := range map[string]string{
		"/v1/execute":  `{"tool":"sys_systemd_manage","action":"status","args":{"unit":"bluetooth"}}`,
		"/v1/rollback": `{"snapshot_id":"x"}`,
		"/v1/mode":     `{"mode":"autonomous"}`,
	} {
		if code, said := r.post(path, body); code != http.StatusForbidden || !strings.Contains(said, "tools of Memo") {
			t.Errorf("%s: %d %s", path, code, said)
		}
	}

	bus := bustest.New(t)
	if err := r.ServeBus(bus.Connect()); err != nil {
		t.Fatal(err)
	}
	haled := bus.Connect().Object(api.SystemName, api.SystemPath)
	for method, args := range map[string][]any{"SetMode": {"autonomous"}, "Undo": {"x"}, "Retry": {"x"}, "Cancel": {"x"}, "ShowApproval": {}} {
		var no dbus.Error
		if err := haled.Call(api.SystemName+"."+method, 0, args...).Err; !errors.As(err, &no) || no.Name != errorPrefix+"NotAllowed" {
			t.Errorf("%s: %v", method, err)
		}
	}
	if len(r.Engine.Pending(engine.Caller{UID: worldtest.Deniz})) != 0 || len(r.Done()) != 0 {
		t.Error("something came of it")
	}

	// Memo itself, for whoever it runs, asks as before.
	around.Around = false
	r.as(around)
	if code, said := r.post("/v1/execute", `{"tool":"sys_systemd_manage","action":"status","args":{"unit":"bluetooth"}}`); code != http.StatusOK {
		t.Errorf("%d %s", code, said)
	}
}

// Memo says for which assistant it asks. Nobody else can, and it changes nothing
// about what has to be approved.
func TestAsksForAnotherAssistant(t *testing.T) {
	memo := engine.Caller{UID: worldtest.Deniz, Actor: api.ActorMemo, Asker: api.Asker{Who: "Memo", Known: true}}
	for _, one := range []struct {
		by       engine.Caller
		id, name string
	}{
		{memo, "claude-code", "Claude"}, {memo, "codex", "Codex"}, {memo, "opencode", "OpenCode"}, {memo, "", ""}, {memo, "memo", ""}, {memo, "<b>Hale</b>", ""},
		{engine.Caller{UID: worldtest.Deniz, Actor: api.ActorUser, Asker: api.Asker{Who: "Terminal (hale)", Known: true}}, "codex", ""},
		{engine.Caller{UID: worldtest.Deniz, Actor: api.ActorUser, Asker: api.Asker{Who: "Memo", Path: "/home/deniz/Memo"}}, "codex", ""},
		{engine.Caller{UID: worldtest.Deniz, Actor: api.ActorMemo, Asker: api.Asker{Who: "Memo", Path: "/home/deniz/Memo"}}, "codex", ""},
	} {
		r := newRig(t)
		r.as(one.by)
		screen := r.approver()
		screen.say(`{"op":"subscribe"}`)
		screen.until(withItems(0))
		ask := restart
		ask.Assistant = one.id
		ended := make(chan api.Answer, 1)
		go func() { ended <- r.execute(ask) }()
		p := screen.until(withItems(1)).Items[0]
		want := one.by.Asker
		want.Assistant = one.name
		if p.Asked.Asker != want || p.Asked.Quote != restart.Reason || p.Needs != api.NeedsHold {
			t.Errorf("%q of %+v: %+v", one.id, one.by, p)
		}
		screen.say(`{"op":"approve","id":%q,"hash":%q,"with":"hold"}`, p.ID, p.Hash)
		if a := <-ended; a.Status != api.StatusOK {
			t.Errorf("got %+v", a)
		}
		if e := r.Engine.Events(one.by, 1, 0); len(e) != 1 || e[0].Asked == nil || *e[0].Asked != want {
			t.Errorf("the journal: %+v", e)
		}
	}
}
