package computer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/action"
)

const (
	systemdName = "org.freedesktop.systemd1"
	systemdPath = dbus.ObjectPath("/org/freedesktop/systemd1")
	manager     = systemdName + ".Manager"
	unitIface   = systemdName + ".Unit"
	getProperty = "org.freedesktop.DBus.Properties.Get"
	getAll      = "org.freedesktop.DBus.Properties.GetAll"
)

// Units is the service manager of the computer, asked over the system bus.
type Units struct{ Conn *dbus.Conn }

func (u *Units) manager() dbus.BusObject { return u.Conn.Object(systemdName, systemdPath) }

// Unit implements action.Units.
func (u *Units) Unit(ctx context.Context, name string) (action.Unit, error) {
	missing := action.Unit{ID: name, Load: "not-found"}
	var path dbus.ObjectPath
	if err := u.manager().CallWithContext(ctx, manager+".LoadUnit", 0, name).Store(&path); err != nil {
		if e := (dbus.Error{}); errors.As(err, &e) && (strings.HasPrefix(e.Name, systemdName) || e.Name == "org.freedesktop.DBus.Error.InvalidArgs") {
			return missing, nil // a name systemd does not even want to look up
		}
		return missing, err
	}
	object := u.Conn.Object(systemdName, path)
	var p map[string]dbus.Variant
	if err := object.CallWithContext(ctx, getAll, 0, unitIface).Store(&p); err != nil {
		return missing, err
	}
	unit := action.Unit{ID: str(p["Id"]), Names: strs(p["Names"]), Description: str(p["Description"]), Load: str(p["LoadState"]),
		Active: str(p["ActiveState"]), Sub: str(p["SubState"]), File: str(p["UnitFileState"]), Since: micros(p["ActiveEnterTimestamp"]),
		Template: strings.Contains(str(p["Id"]), "@")}
	if unit.Active == "failed" || unit.Active == "inactive" {
		unit.Since = micros(p["InactiveEnterTimestamp"])
	}
	kind := unit.ID[strings.LastIndexByte(unit.ID, '.')+1:]
	if kind != "" {
		special := systemdName + "." + strings.ToUpper(kind[:1]) + kind[1:]
		get := func(name string) dbus.Variant {
			var v dbus.Variant
			_ = object.CallWithContext(ctx, getProperty, 0, special, name).Store(&v) // not every kind has every one
			return v
		}
		unit.Result = str(get("Result"))
		if n, ok := get("MemoryCurrent").Value().(uint64); ok && n != math.MaxUint64 {
			unit.Memory = n
		}
		if n, ok := get("NRestarts").Value().(uint32); ok {
			unit.Restarts = n
		}
	}
	var err error
	if unit.Followers, err = u.active(ctx, unit.ID, p, "RequiredBy", "BoundBy", "ConsistsOf"); err != nil {
		return missing, err
	}
	if unit.Rivals, err = u.active(ctx, unit.ID, p, "Conflicts", "ConflictedBy"); err != nil {
		return missing, err
	}
	unit.Triggers, err = u.active(ctx, unit.ID, p, "TriggeredBy")
	return unit, err
}

// active names the units in some properties of a unit that run at the moment.
// Targets are only milestones: nothing visible happens to them.
func (u *Units) active(ctx context.Context, self string, p map[string]dbus.Variant, properties ...string) ([]string, error) {
	var names []string
	for _, property := range properties {
		for _, name := range strs(p[property]) {
			if name != self && !strings.HasSuffix(name, ".target") && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	list, err := u.list(ctx, names)
	if err != nil {
		return nil, err
	}
	var running []string
	for _, l := range list {
		if (l.Active == "active" || l.Active == "activating" || l.Active == "reloading") && !slices.Contains(running, l.Name) {
			running = append(running, l.Name)
		}
	}
	slices.Sort(running)
	return running, nil
}

// listed is one row of ListUnitsByNames.
type listed struct {
	Name, Description, Load, Active, Sub, Following string
	Path                                            dbus.ObjectPath
	JobID                                           uint32
	JobType                                         string
	JobPath                                         dbus.ObjectPath
}

func (u *Units) list(ctx context.Context, names []string) ([]listed, error) {
	var rows []listed
	err := u.manager().CallWithContext(ctx, manager+".ListUnitsByNames", 0, names).Store(&rows)
	return rows, err
}

// Similar implements action.Units.
func (u *Units) Similar(ctx context.Context, name string) []string {
	stem, kind := name, "service"
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		stem, kind = name[:i], name[i+1:]
	}
	var files []struct{ Path, State string }
	if err := u.manager().CallWithContext(ctx, manager+".ListUnitFilesByPatterns", 0, []string{}, []string{"*." + kind}).Store(&files); err != nil {
		return nil
	}
	type match struct {
		name  string
		score int
	}
	var found []match
	for _, f := range files {
		other := f.Path[strings.LastIndexByte(f.Path, '/')+1:]
		if n := alike(letters(stem), letters(strings.TrimSuffix(other, "."+kind))); n > 0 {
			found = append(found, match{other, n})
		}
	}
	slices.SortFunc(found, func(a, b match) int {
		return cmp.Or(b.score-a.score, len(a.name)-len(b.name), cmp.Compare(a.name, b.name))
	})
	var names []string
	for _, m := range found {
		if len(names) < 5 && !slices.Contains(names, m.name) {
			names = append(names, m.name)
		}
	}
	return names
}

// letters leaves out what people write in different ways.
func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune("-_.@", r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}

// alike is the length of the longest piece two names share, 0 when it is too
// short to mean anything.
func alike(a, b string) int {
	best := 0
	for i := range a {
		for j := i + best + 1; j <= len(a) && strings.Contains(b, a[i:j]); j++ {
			best = j - i
		}
	}
	if best < 3 || best*2 < len(a) {
		return 0
	}
	return best
}

// Change implements action.Units.
func (u *Units) Change(ctx context.Context, verb, name string) error {
	switch verb {
	case "enable", "disable":
		method, args := ".DisableUnitFiles", []any{[]string{name}, false}
		if verb == "enable" {
			method, args = ".EnableUnitFiles", []any{[]string{name}, false, false}
		}
		if err := u.manager().CallWithContext(ctx, manager+method, 0, args...).Err; err != nil {
			return err
		}
		return u.manager().CallWithContext(ctx, manager+".Reload", 0).Err
	case "start", "stop", "restart":
		return u.job(ctx, manager+"."+strings.ToUpper(verb[:1])+verb[1:]+"Unit", name)
	}
	return fmt.Errorf("%q is not something to do with a unit", verb)
}

// job starts, stops or restarts a unit and waits until systemd is done with it.
func (u *Units) job(ctx context.Context, method, name string) error {
	// Listen first: the job may be over before the answer to the call is read.
	removed := []dbus.MatchOption{dbus.WithMatchObjectPath(systemdPath), dbus.WithMatchInterface(manager), dbus.WithMatchMember("JobRemoved")}
	signals := make(chan *dbus.Signal, 64)
	u.Conn.Signal(signals)
	defer u.Conn.RemoveSignal(signals)
	if err := u.Conn.AddMatchSignalContext(ctx, removed...); err != nil {
		return err
	}
	defer func() { _ = u.Conn.RemoveMatchSignal(removed...) }()
	_ = u.manager().CallWithContext(ctx, manager+".Subscribe", 0).Err // an error means that we did this before

	var job dbus.ObjectPath
	if err := u.manager().CallWithContext(ctx, method, 0, name, "replace").Store(&job); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case s, ok := <-signals:
			if !ok {
				return errors.New("the connection to the system bus was lost")
			}
			if s.Name != manager+".JobRemoved" || len(s.Body) < 4 || s.Body[1] != job {
				continue
			}
			if result, _ := s.Body[3].(string); result != "done" && result != "skipped" {
				return fmt.Errorf("systemd: %s for %s ended with %q", strings.TrimPrefix(method, manager+"."), name, result)
			}
			return nil
		}
	}
}

func str(v dbus.Variant) string {
	s, _ := v.Value().(string)
	return s
}

func strs(v dbus.Variant) []string {
	s, _ := v.Value().([]string)
	return s
}

func micros(v dbus.Variant) time.Time {
	if n, ok := v.Value().(uint64); ok && n > 0 && n < math.MaxInt64 {
		return time.UnixMicro(int64(n))
	}
	return time.Time{}
}
