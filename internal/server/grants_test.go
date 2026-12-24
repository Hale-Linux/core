package server

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/bustest"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/grants"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/worldtest"
)

// Everybody sees and ends only their own grants, and nobody can add one here.
func TestGrantsOnTheBus(t *testing.T) {
	r := newRig(t)
	r.Grants = &grants.Keeper{Dir: t.TempDir(), Changed: r.GrantsChanged}
	bus := bustest.New(t)
	if err := r.ServeBus(bus.Connect()); err != nil {
		t.Fatal(err)
	}
	conn := bus.Connect()
	signals := make(chan *dbus.Signal, 20)
	conn.Signal(signals)
	if err := conn.AddMatchSignal(dbus.WithMatchInterface(api.SystemName), dbus.WithMatchMember("WidgetGrantsChanged")); err != nil {
		t.Fatal(err)
	}
	told := func(uid uint32) {
		t.Helper()
		late := time.After(5 * time.Second)
		for {
			select {
			case s := <-signals:
				if s.Name != api.SystemName+".WidgetGrantsChanged" {
					continue // the bus has something to say as well
				}
				if len(s.Body) != 1 || s.Body[0] != uid {
					t.Errorf("%+v", s)
				}
				return
			case <-late:
				t.Fatal("nobody is told")
			}
		}
	}
	object := conn.Object(api.SystemName, api.SystemPath)
	read := func(uid uint32) map[string]widgetGrant {
		t.Helper()
		r.as(engine.Caller{UID: uid, Actor: api.ActorUser})
		var raw string
		if err := object.Call(api.SystemName+".GetWidgetGrants", 0).Store(&raw); err != nil {
			t.Fatal(err)
		}
		var all map[string]widgetGrant
		if err := json.Unmarshal([]byte(raw), &all); err != nil || all == nil {
			t.Fatalf("%q: %v", raw, err)
		}
		return all
	}
	if len(read(worldtest.Deniz)) != 0 {
		t.Error("something is allowed from the start")
	}
	for _, name := range []string{"saat", "hava"} {
		if err := r.Grants.Set(worldtest.Deniz, name, grants.Grant{Allows: []string{"calendar", "tasks"}, Title: text.New("Saat", "Clock"), Time: 7}); err != nil {
			t.Fatal(err)
		}
		told(worldtest.Deniz)
	}
	if g := read(worldtest.Deniz)["saat"]; len(g.Text) != 2 || g.Text[0].TR == "" || g.Text[1].EN == "" || g.Title.EN != "Clock" || g.Time != 7 {
		t.Errorf("%+v", g)
	}
	if len(read(1234)) != 0 {
		t.Error("somebody sees what another person allowed")
	}
	if err := object.Call(api.SystemName+".KeepWidgetGrants", 0, []string{}).Err; err != nil || len(read(worldtest.Deniz)) != 2 {
		t.Error("somebody ends the grants of another person", err)
	}
	if err := object.Call(api.SystemName+".KeepWidgetGrants", 0, []string{"saat", "new"}).Err; err != nil {
		t.Fatal(err)
	}
	told(worldtest.Deniz)
	if all := read(worldtest.Deniz); len(all) != 1 || len(all["saat"].Allows) != 2 || len(all["new"].Allows) != 0 {
		t.Errorf("%+v", all)
	}
}
