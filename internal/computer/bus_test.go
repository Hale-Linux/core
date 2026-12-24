package computer

import (
	"context"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/bustest"
	"github.com/Hale-Linux/core/internal/dbusx"
)

// systemd pretends to be the service manager.
type systemd struct {
	conn *dbus.Conn

	mu     sync.Mutex
	calls  []string
	result string
	n      int
}

// properties answers for every interface of an object.
type properties map[string]any

func (p properties) GetAll(string) (map[string]dbus.Variant, *dbus.Error) {
	all := map[string]dbus.Variant{}
	for name, v := range p {
		all[name] = dbus.MakeVariant(v)
	}
	return all, nil
}

func (p properties) Get(_, name string) (dbus.Variant, *dbus.Error) {
	if v, ok := p[name]; ok {
		return dbus.MakeVariant(v), nil
	}
	return dbus.Variant{}, dbusx.Error("org.freedesktop.DBus.Error.UnknownProperty", "no such property")
}

func (s *systemd) done() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func (s *systemd) ending(result string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.result = result
}

func (s *systemd) note(call string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, call)
}

func (s *systemd) LoadUnit(name string) (dbus.ObjectPath, *dbus.Error) {
	switch name {
	case "bluetooth.service", "dbus-org.bluez.service":
		return "/org/freedesktop/systemd1/unit/bluetooth", nil
	case "noradio.service", "secret.service", "untried.service":
		return dbus.ObjectPath("/org/freedesktop/systemd1/unit/" + strings.TrimSuffix(name, ".service")), nil
	case "bad.service":
		return "", dbusx.Error(systemdName+".LoadFailed", "cannot read it")
	}
	return "/org/freedesktop/systemd1/unit/none", nil
}

func (s *systemd) ListUnitsByNames(names []string) ([]listed, *dbus.Error) {
	var rows []listed
	for _, n := range names {
		state := "active"
		if strings.HasPrefix(n, "off") {
			state = "inactive"
		}
		rows = append(rows, listed{Name: n, Active: state, Path: "/", JobPath: "/"})
	}
	return rows, nil
}

func (s *systemd) ListUnitFilesByPatterns(_, patterns []string) ([]struct{ Path, State string }, *dbus.Error) {
	s.note("files " + strings.Join(patterns, " "))
	var rows []struct{ Path, State string }
	for _, n := range []string{"bluetooth", "cups", "blueman-mechanism", "NetworkManager", "systemd-networkd", "usbmuxd"} {
		rows = append(rows, struct{ Path, State string }{"/usr/lib/systemd/system/" + n + ".service", "enabled"})
	}
	return rows, nil
}

func (s *systemd) Subscribe() *dbus.Error { return nil }

func (s *systemd) Reload() *dbus.Error { s.note("reload"); return nil }

func (s *systemd) StartUnit(name, how string) (dbus.ObjectPath, *dbus.Error) {
	s.note("start " + name + " " + how)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	job := dbus.ObjectPath("/org/freedesktop/systemd1/job/" + string(rune('0'+s.n)))
	if s.result != "" {
		// Somebody else's job ends first, and ours before the call returns.
		_ = s.conn.Emit(systemdPath, manager+".JobRemoved", uint32(9), dbus.ObjectPath("/org/freedesktop/systemd1/job/999"), "x.service", "failed")
		_ = s.conn.Emit(systemdPath, manager+".JobRemoved", uint32(s.n), job, name, s.result)
	}
	return job, nil
}

func (s *systemd) EnableUnitFiles(names []string, runtime, force bool) (bool, []struct{ A, B, C string }, *dbus.Error) {
	s.note("enable " + strings.Join(names, " "))
	if runtime || force {
		s.note("wrong")
	}
	return true, nil, nil
}

func (s *systemd) DisableUnitFiles(names []string, runtime bool) ([]struct{ A, B, C string }, *dbus.Error) {
	s.note("disable " + strings.Join(names, " "))
	return nil, nil
}

func newSystemd(t *testing.T) (*systemd, *Units) {
	bus := bustest.New(t)
	conn := bus.Own(systemdName)
	s := &systemd{conn: conn, result: "done"}
	if err := conn.Export(s, systemdPath, manager); err != nil {
		t.Fatal(err)
	}
	const props = "org.freedesktop.DBus.Properties"
	none := properties{"Id": "none.service", "LoadState": "not-found", "ActiveState": "inactive"}
	if err := conn.Export(none, "/org/freedesktop/systemd1/unit/none", props); err != nil {
		t.Fatal(err)
	}
	bluetooth := properties{"Id": "bluetooth.service", "Names": []string{"bluetooth.service", "dbus-org.bluez.service"},
		"Description": "Bluetooth service", "LoadState": "loaded", "ActiveState": "active", "SubState": "running", "UnitFileState": "enabled",
		"ActiveEnterTimestamp": uint64(1766534400000000), "InactiveEnterTimestamp": uint64(math.MaxUint64), "RequiredBy": []string{"a.service", "off.service"},
		"BoundBy": []string{"a.service", "bluetooth.target"}, "ConsistsOf": []string{"b.socket"}, "Conflicts": []string{"shutdown.target", "other.service"},
		"ConflictedBy": []string{}, "TriggeredBy": []string{"bluetooth.path"}, "Result": "success", "MemoryCurrent": uint64(3 << 20), "NRestarts": uint32(2)}
	if err := conn.Export(bluetooth, "/org/freedesktop/systemd1/unit/bluetooth", props); err != nil {
		t.Fatal(err)
	}
	type condition struct {
		Kind            string
		Trigger, Negate bool
		Param           string
		State           int32
	}
	for name, more := range map[string]properties{
		"noradio": {"ConditionTimestamp": uint64(1766534400000000), "Conditions": []condition{{"ConditionPathIsDirectory", false, false, "/sys/class/bluetooth", -1},
			{"ConditionPathExists", false, true, "/run/x", -1}, {"ConditionVirtualization", false, false, "no", 1}}},
		"secret":  {"ConditionTimestamp": uint64(1766534400000000)},
		"untried": {"ConditionTimestamp": uint64(0), "Conditions": []condition{{"ConditionPathExists", false, false, "/x", 0}}},
	} {
		more["Id"], more["LoadState"], more["ActiveState"], more["ConditionResult"] = name+".service", "loaded", "inactive", false
		if err := conn.Export(more, dbus.ObjectPath("/org/freedesktop/systemd1/unit/"+name), props); err != nil {
			t.Fatal(err)
		}
	}
	return s, &Units{Conn: bus.Connect()}
}

func TestReadsWhyAUnitIsOff(t *testing.T) {
	_, u := newSystemd(t)
	for name, want := range map[string][]string{"noradio": {"ConditionPathIsDirectory=/sys/class/bluetooth", "ConditionPathExists=!/run/x"}, "secret": {action.SomeCondition}, "untried": nil, "bluetooth": nil} {
		if got, err := u.Unit(t.Context(), name+".service"); err != nil || !got.Exists() || !slices.Equal(got.Unmet, want) {
			t.Errorf("%s: %q, %v", name, got.Unmet, err)
		}
	}
}

func TestReadsUnits(t *testing.T) {
	_, u := newSystemd(t)
	got, err := u.Unit(t.Context(), "dbus-org.bluez.service")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "bluetooth.service" || !got.Exists() || !got.Running() || !got.Starts() || got.Memory != 3<<20 || got.Restarts != 2 || got.Result != "success" || got.Template ||
		!got.Since.Equal(time.UnixMicro(1766534400000000)) || !slices.Equal(got.Followers, []string{"a.service", "b.socket"}) ||
		!slices.Equal(got.Rivals, []string{"other.service"}) || !slices.Equal(got.Triggers, []string{"bluetooth.path"}) {
		t.Errorf("got %+v", got)
	}
	for _, name := range []string{"none.service", "bad.service"} {
		if got, err := u.Unit(t.Context(), name); err != nil || got.Exists() {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if got := u.Similar(t.Context(), "bluetoothd.service"); !slices.Equal(got, []string{"bluetooth.service"}) {
		t.Errorf("got %q", got)
	}
	if got := u.Similar(t.Context(), "network-manager.service"); len(got) == 0 || got[0] != "NetworkManager.service" {
		t.Errorf("got %q", got)
	}

}

func TestAlike(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"bluetoothd", "bluetooth", 9}, {"cupsd", "cups", 4}, {"cups", "cups", 4}, {"ab", "ab", 0}, {"networkmanager", "networkmanager", 14}, {"x", "bluetooth", 0}, {"docker", "podman", 0}} {
		if got := alike(c.a, c.b); got != c.want {
			t.Errorf("%s and %s: %d", c.a, c.b, got)
		}
	}
}

func TestChangesUnits(t *testing.T) {
	s, u := newSystemd(t)
	for _, verb := range []string{"start", "enable", "disable"} {
		if err := u.Change(t.Context(), verb, "cups.service"); err != nil {
			t.Errorf("%s: %v", verb, err)
		}
	}
	if want := []string{"start cups.service replace", "enable cups.service", "reload", "disable cups.service", "reload"}; !slices.Equal(s.done(), want) {
		t.Errorf("got %q", s.done())
	}
	s.ending("dependency")
	if err := u.Change(t.Context(), "start", "cups.service"); err == nil || !strings.Contains(err.Error(), "dependency") {
		t.Errorf("got %v", err)
	}
	s.ending("")
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := u.Change(ctx, "start", "cups.service"); err == nil {
		t.Error("a job that never ends must not be reported as done")
	}
	if err := u.Change(t.Context(), "mask", "cups.service"); err == nil {
		t.Error("that is not one of the verbs")
	}
}

// firewalld pretends to be the firewall.
type firewalld struct {
	mu    sync.Mutex
	now   []string
	later []string
	fail  bool
}

func refuse(reason string) *dbus.Error { return dbusx.Error(firewallName+".Exception", reason) }

type firewalldMain struct{ *firewalld }

func (f firewalldMain) GetDefaultZone() (string, *dbus.Error) { return "FedoraWorkstation", nil }

type firewalldZone struct{ *firewalld }

func (f firewalldZone) GetPorts(string) ([][]string, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	all := [][]string{}
	for _, p := range f.now {
		all = append(all, strings.Split(p, "/"))
	}
	return all, nil
}
func (f firewalldZone) GetServices(string) ([]string, *dbus.Error) {
	return []string{"dhcpv6-client", "ssh"}, nil
}
func (f firewalldZone) AddPort(zone, port, proto string, timeout int32) (string, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if slices.Contains(f.now, port+"/"+proto) {
		return "", refuse("ALREADY_ENABLED: '" + port + "' already in '" + zone + "'")
	}
	f.now = append(f.now, port+"/"+proto)
	return zone, nil
}
func (f firewalldZone) RemovePort(zone, port, proto string) (string, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(f.now, port+"/"+proto) {
		return "", refuse("NOT_ENABLED")
	}
	f.now = slices.DeleteFunc(f.now, func(p string) bool { return p == port+"/"+proto })
	return zone, nil
}

type firewalldConfig struct{ *firewalld }

func (f firewalldConfig) GetZoneByName(name string) (dbus.ObjectPath, *dbus.Error) {
	return firewallPath + "/config/zone/3", nil
}

type firewalldConfigZone struct{ *firewalld }

func (f firewalldConfigZone) AddPort(port, proto string) *dbus.Error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return refuse("the disk is full")
	}
	f.later = append(f.later, port+"/"+proto)
	return nil
}
func (f *firewalld) open() (now, later []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.now), slices.Clone(f.later)
}

func (f firewalldConfigZone) RemovePort(port, proto string) *dbus.Error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.later = slices.DeleteFunc(f.later, func(p string) bool { return p == port+"/"+proto })
	return nil
}

func TestFirewall(t *testing.T) {
	bus := bustest.New(t)
	conn := bus.Own(firewallName)
	f := &firewalld{now: []string{"1025-65535/udp"}}
	lower := func(names ...string) map[string]string {
		m := map[string]string{}
		for _, n := range names {
			m[n] = strings.ToLower(n[:1]) + n[1:]
		}
		return m
	}
	for _, e := range []struct {
		v     any
		path  dbus.ObjectPath
		iface string
		names map[string]string
	}{
		{firewalldMain{f}, firewallPath, "", lower("GetDefaultZone")},
		{firewalldZone{f}, firewallPath, ".zone", lower("GetPorts", "GetServices", "AddPort", "RemovePort")},
		{firewalldConfig{f}, firewallPath + "/config", ".config", lower("GetZoneByName")},
		{firewalldConfigZone{f}, firewallPath + "/config/zone/3", ".config.zone", lower("AddPort", "RemovePort")},
	} {
		if err := conn.ExportWithMap(e.v, e.names, e.path, firewallName+e.iface); err != nil {
			t.Fatal(err)
		}
	}
	w := &Firewall{Conn: bus.Connect()}
	z, err := w.Zone(t.Context())
	if err != nil || z.Name != "FedoraWorkstation" || !slices.Equal(z.Ports, []string{"1025-65535/udp"}) || !slices.Equal(z.Services, []string{"dhcpv6-client", "ssh"}) {
		t.Errorf("got %+v, %v", z, err)
	}
	for range 2 { // twice: it is fine when it is so already
		if err := w.Port(t.Context(), z.Name, "8080", "tcp", true); err != nil {
			t.Error(err)
		}
	}
	if now, later := f.open(); !slices.Contains(now, "8080/tcp") || !slices.Contains(later, "8080/tcp") {
		t.Errorf("open now: %q, later: %q", now, later)
	}
	for range 2 {
		if err := w.Port(t.Context(), z.Name, "8080", "tcp", false); err != nil {
			t.Error(err)
		}
	}
	if now, later := f.open(); slices.Contains(now, "8080/tcp") || slices.Contains(later, "8080/tcp") {
		t.Errorf("open now: %q, later: %q", now, later)
	}
	f.mu.Lock()
	f.fail = true
	f.mu.Unlock()
	err = w.Port(t.Context(), z.Name, "9090", "tcp", true)
	if now, _ := f.open(); err == nil || slices.Contains(now, "9090/tcp") {
		t.Errorf("open only half: %v, %q", err, now)
	}
	away := &Firewall{Conn: bustest.New(t).Connect()}
	if _, err := away.Zone(t.Context()); err == nil {
		t.Error("there is no firewall")
	}
}

func TestPower(t *testing.T) {
	bus := bustest.New(t)
	conn := bus.Own(powerName)
	profile := func(name string) map[string]dbus.Variant {
		return map[string]dbus.Variant{"Profile": dbus.MakeVariant(name), "Driver": dbus.MakeVariant("x")}
	}
	if _, err := dbusx.ExportProperties(conn, powerPath, powerName, map[string]any{"ActiveProfile": "balanced",
		"Profiles": []map[string]dbus.Variant{profile("power-saver"), profile("balanced")}}); err != nil {
		t.Fatal(err)
	}
	p := &Power{Conn: bus.Connect()}
	now, choices, err := p.Profile(t.Context())
	if err != nil || now != "balanced" || !slices.Equal(choices, []string{"power-saver", "balanced"}) {
		t.Errorf("got %q, %q, %v", now, choices, err)
	}
	if err := p.SetProfile(t.Context(), "power-saver"); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("the pretend service refuses, and that must be heard: %v", err)
	}
}
