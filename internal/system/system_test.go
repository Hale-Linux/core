package system_test

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/bustest"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/server"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/worldtest"
)

var restart = api.Request{Tool: "sys_systemd_manage", Action: "restart", Args: map[string]string{"unit": "bluetooth"}}

// haled is the real thing on a private bus, with a computer that does not exist.
func haled(t *testing.T, conn *dbus.Conn) (*engine.Engine, *worldtest.Computer) {
	t.Helper()
	computer, dir := worldtest.New(), t.TempDir()
	p, problem, err := policy.Load("../../data/share/policy.json", filepath.Join(dir, "policy.json"))
	if err != nil || problem != nil {
		t.Fatal(err, problem)
	}
	j, err := journal.Open(filepath.Join(dir, "state"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	s := server.New(slog.New(slog.DiscardHandler), "test")
	s.Who = func(uint32, int32) engine.Caller {
		return engine.Caller{UID: worldtest.Deniz, Actor: api.ActorUser, Asker: api.Asker{Who: "Hale", Known: true}, Direct: true}
	}
	s.Engine = engine.New(computer.World(t, p), j, computer, s, slog.New(slog.DiscardHandler))
	s.Engine.Times.Hold = 50 * time.Millisecond
	if err := s.ServeBus(conn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Engine.Close(); j.Close() })
	return s.Engine, computer
}

func TestWithoutHaled(t *testing.T) {
	c := system.New(bustest.New(t).Connect())
	if items, err := c.Pending(t.Context()); err != nil || len(items) != 0 {
		t.Errorf("waiting: %v, %v", items, err) // nothing can wait
	}
	if _, err := c.Events(t.Context(), 5, 0); !errors.Is(err, system.ErrMissing) {
		t.Errorf("events: %v", err)
	}
	if _, err := c.Execute(t.Context(), restart); !errors.Is(err, system.ErrMissing) {
		t.Errorf("execute: %v", err)
	}
}

func TestClient(t *testing.T) {
	bus := bustest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	c := system.New(bus.Connect())
	heard := make(chan string, 200)
	watching, stop := context.WithCancel(ctx)
	if err := c.Watch(watching, func(name string, count uint32) {
		if name == "PendingChanged" {
			name += map[uint32]string{0: " 0", 1: " 1"}[count]
		}
		heard <- name
	}); err != nil {
		t.Fatal(err)
	}
	wait := func(want string) {
		t.Helper()
		for {
			select {
			case got := <-heard:
				if got == want {
					return
				}
			case <-ctx.Done():
				t.Fatalf("nobody says %s", want)
			}
		}
	}
	service := bus.Connect()
	e, computer := haled(t, service)
	wait("Owner")

	// The person says yes on the approval screen.
	go func() {
		wait("PendingChanged 1")
		items, err := c.Pending(ctx)
		if err != nil || len(items) != 1 || items[0].UID != worldtest.Deniz || items[0].Asked.Who != "Hale" {
			t.Errorf("waiting: %+v, %v", items, err)
			return
		}
		if err := e.Approve(ctx, items[0].ID, items[0].Hash, items[0].Needs); err != nil {
			t.Error(err)
		}
	}()
	event, err := c.Finish(ctx, restart)
	if err != nil || event.State != api.StateDone || !slices.Equal(computer.Done(), []string{"restart bluetooth.service"}) {
		t.Fatalf("got %+v, %v; done: %q", event, err, computer.Done())
	}
	wait("PendingChanged 0")
	if events, err := c.Events(ctx, 5, 0); err != nil || !reflect.DeepEqual(events, []api.Event{event}) {
		t.Errorf("events: %+v, %v", events, err)
	}
	if events, err := c.Events(ctx, 5, event.Time); err != nil || len(events) != 0 {
		t.Errorf("before it: %+v, %v", events, err)
	}

	// The person changes their mind.
	a, err := c.Execute(ctx, restart)
	if err != nil || a.SnapshotID == "" {
		t.Fatalf("got %+v, %v", a, err)
	}
	wait("PendingChanged 1")
	if err := c.ShowApproval(ctx); err != nil {
		t.Error(err)
	}
	if err := c.Cancel(ctx, a.SnapshotID); err != nil {
		t.Error(err)
	}
	if event, err := c.Follow(ctx, a.SnapshotID, func(api.Event) {}); err != nil || event.State != api.StateRefused {
		t.Errorf("after Cancel: %+v, %v", event, err)
	}
	if a, err := c.Retry(ctx, a.SnapshotID); err != nil || a.SnapshotID == "" {
		t.Errorf("once more: %+v, %v", a, err)
	} else if err := c.Cancel(ctx, a.SnapshotID); err != nil {
		t.Error(err)
	}

	// Refused at once: there is no event to follow.
	event, err = c.Finish(ctx, api.Request{Tool: "sys_systemd_manage", Action: "stop", Args: map[string]string{"unit": "polkit"}})
	if err != nil || event.State != api.StateRefused || event.Detail.Empty() {
		t.Errorf("stopping a part of the system: %+v, %v", event, err)
	}

	for what, err := range map[string]error{
		"undo":   second(c.Undo(ctx, "nothing")),
		"retry":  second(c.Retry(ctx, "nothing")),
		"cancel": c.Cancel(ctx, "nothing"),
		"follow": second(c.Follow(ctx, "nothing", func(api.Event) {})),
	} {
		if !errors.Is(err, system.ErrUnknown) {
			t.Errorf("%s of nothing: %v", what, err)
		}
	}
	if _, err := c.SetMode(ctx, "chaos"); !errors.Is(err, system.ErrInvalid) {
		t.Errorf("a mode that does not exist: %v", err)
	}
	if mode, err := c.Mode(ctx); err != nil || mode != "hybrid" {
		t.Errorf("mode: %q, %v", mode, err)
	}
	if err := c.ShowApproval(ctx); !errors.Is(err, system.ErrUnknown) {
		t.Errorf("an approval screen with nothing on it: %v", err)
	}
	if err := c.Lockdown(ctx); err != nil {
		t.Error(err)
	}
	wait("ModeChanged")
	if mode, err := c.Mode(ctx); err != nil || mode != "locked" {
		t.Errorf("after the emergency brake: %q, %v", mode, err)
	}
	computer.With(func() { computer.Away[worldtest.Deniz] = true })
	if _, err := c.Execute(ctx, restart); !errors.Is(err, system.ErrAway) {
		t.Errorf("from far away: %v", err)
	}

	service.Close()
	wait("Owner")
	stop()
	if items, err := c.Pending(ctx); err != nil || len(items) != 0 {
		t.Errorf("after it left: %v, %v", items, err)
	}
	if _, err := c.Follow(ctx, a.SnapshotID, func(api.Event) {}); !errors.Is(err, system.ErrMissing) {
		t.Errorf("following without haled: %v", err)
	}
}

func second[T any](_ T, err error) error { return err }

func TestAnswersThatMakeNoSense(t *testing.T) {
	bus := bustest.New(t)
	conn := bus.Own(api.SystemName)
	if err := conn.ExportMethodTable(map[string]any{
		"ListEvents": func(uint32, int64) (string, *dbus.Error) { return "not JSON", nil },
		"GetMode":    func() (string, *dbus.Error) { return "", dbus.NewError("org.example.Odd", []any{"odd"}) },
	}, api.SystemPath, api.SystemName); err != nil {
		t.Fatal(err)
	}
	c := system.New(bus.Connect())
	if _, err := c.Events(t.Context(), 5, 0); err == nil {
		t.Error("nonsense was accepted")
	}
	if _, err := c.Mode(t.Context()); err == nil || !strings.Contains(err.Error(), "odd") {
		t.Errorf("got %v", err)
	}
}

// Looking for a new version often takes longer than anybody gets to wait on the bus.
// There is something to follow all the same, and it tells that nothing was to be done.
func TestSlowServer(t *testing.T) {
	bus := bustest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	c := system.New(bus.Connect())
	_, computer := haled(t, bus.Connect())
	computer.With(func() { computer.Newer, computer.Server = "45.1", make(chan struct{}) })
	time.AfterFunc(3500*time.Millisecond, func() { close(computer.Server) })
	event, err := c.Finish(ctx, api.Request{Tool: "sys_package_env", Action: "bootc_upgrade"})
	if err != nil || event.ID == "" || event.State != api.StateDone || event.Title.TR != "Yeni sürüm arandı" || event.Detail.TR != "Sistem güncel, sürüm 45.1." {
		t.Errorf("got %+v, %v", event, err)
	}
}
