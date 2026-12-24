package server

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/bustest"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/mood"
	"github.com/Hale-Linux/core/internal/worldtest"
)

// Everybody speaks for themselves, and the assistant not at all.
func TestMoodOnTheBus(t *testing.T) {
	r := newRig(t)
	var set []string
	r.Mood = func(uid uint32, word string) error {
		set = append(set, fmt.Sprint(uid, " ", word))
		return map[string]error{"dusk": mood.ErrWord, "nobody": mood.ErrNobody}[word]
	}
	bus := bustest.New(t)
	if err := r.ServeBus(bus.Connect()); err != nil {
		t.Fatal(err)
	}
	object := bus.Connect().Object(api.SystemName, api.SystemPath)
	call := func(by engine.Caller, word string) string {
		r.as(by)
		var no dbus.Error
		if errors.As(object.Call(api.SystemName+".SetMood", 0, word).Err, &no) {
			return no.Name[len(errorPrefix):]
		}
		return ""
	}
	deniz := engine.Caller{UID: worldtest.Deniz, Actor: api.ActorUser}
	other := engine.Caller{UID: 1234, Actor: api.ActorUser}
	memo := engine.Caller{UID: worldtest.Deniz, Actor: api.ActorMemo, Asker: api.Asker{Who: "Memo", Known: true}}
	around := engine.Caller{UID: worldtest.Deniz, Actor: api.ActorMemo, Around: true}
	got := []string{call(deniz, "day"), call(other, "auto"), call(deniz, "dusk"), call(deniz, "nobody"), call(memo, "day"), call(around, "day"), call(engine.Caller{Actor: api.ActorSystem}, "day")}
	if want := []string{"", "", "Invalid", "NotAllowed", "NotAllowed", "NotAllowed", "NotAllowed"}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if want := []string{fmt.Sprint(worldtest.Deniz, " day"), "1234 auto", fmt.Sprint(worldtest.Deniz, " dusk"), fmt.Sprint(worldtest.Deniz, " nobody")}; !slices.Equal(set, want) {
		t.Errorf("set %q", set)
	}
	if e := r.Engine.Events(deniz, 10, 0); len(e) != 0 || len(r.Engine.Pending(deniz)) != 0 {
		t.Errorf("it is only a colour: %+v", e)
	}
}
