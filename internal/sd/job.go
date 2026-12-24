package sd

import (
	"context"
	"errors"
	"fmt"

	"github.com/godbus/dbus/v5"
)

// How to reach the service manager, on the system bus for the computer and on the
// session bus for one person.
const (
	Name    = "org.freedesktop.systemd1"
	Path    = dbus.ObjectPath("/org/freedesktop/systemd1")
	Manager = Name + ".Manager"
)

// Job does something with a unit ("StartUnit", "StopUnit", "RestartUnit") and
// waits until systemd is done with it.
func Job(ctx context.Context, conn *dbus.Conn, method, unit string) error {
	// Listen first: the job may be over before the answer to the call is read.
	removed := []dbus.MatchOption{dbus.WithMatchObjectPath(Path), dbus.WithMatchInterface(Manager), dbus.WithMatchMember("JobRemoved")}
	signals := make(chan *dbus.Signal, 64)
	conn.Signal(signals)
	defer conn.RemoveSignal(signals)
	if err := conn.AddMatchSignalContext(ctx, removed...); err != nil {
		return err
	}
	defer func() { _ = conn.RemoveMatchSignal(removed...) }()
	manager := conn.Object(Name, Path)
	_ = manager.CallWithContext(ctx, Manager+".Subscribe", 0).Err // an error means that we did this before

	var job dbus.ObjectPath
	if err := manager.CallWithContext(ctx, Manager+"."+method, 0, unit, "replace").Store(&job); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case s, ok := <-signals:
			if !ok {
				return errors.New("the connection to the bus was lost")
			}
			if s.Name != Manager+".JobRemoved" || len(s.Body) < 4 || s.Body[1] != job {
				continue
			}
			if result, _ := s.Body[3].(string); result != "done" && result != "skipped" {
				return fmt.Errorf("systemd: %s for %s ended with %q", method, unit, result)
			}
			return nil
		}
	}
}
