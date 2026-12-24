package action

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/grants"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/policy"
)

// fake is a small computer that only exists in memory and in a temporary folder.
type fake struct {
	*World
	t        *testing.T
	units    map[string]*Unit // of the system
	own      map[string]*Unit // of the person
	programs map[string]func(args []string) (string, error)
	ran      []Program
	power    string
	ports    []string
	services []string
	boxes    []string
	image    string   // state of the system image, see bootc
	surprise string   // what the server hands out instead of what it showed
	carried  []string // versions that got the people and settings of now
	sink     string
	mood     string
	scheme   string
	screen   string   // JSON of the display
	designs  []string // of the person, the last one is in use
	enforces string   // what hale-widgets announces
	mu       sync.Mutex
}

type fakeUnits struct{ f *fake }

func (u fakeUnits) Unit(ctx context.Context, name string) (Unit, error) {
	if err := ctx.Err(); err != nil {
		return Unit{}, err
	}
	if unit := u.f.lookup(u.f.units, name); unit != nil {
		return *unit, nil
	}
	return Unit{ID: name, Load: "not-found"}, nil
}

func (f *fake) lookup(all map[string]*Unit, name string) *Unit {
	for _, unit := range all {
		if unit.ID == name || slices.Contains(unit.Names, name) {
			return unit
		}
	}
	return nil
}

func (u fakeUnits) Similar(context.Context, string) []string { return []string{"bluetooth.service"} }

func (u fakeUnits) Change(ctx context.Context, verb, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return change(u.f.lookup(u.f.units, name), verb)
}

func change(u *Unit, verb string) error {
	if u == nil {
		return fmt.Errorf("no such unit")
	}
	if u.Result == "broken" && (verb == "start" || verb == "restart") {
		u.Active = "failed"
		return nil
	}
	if len(u.Unmet) > 0 && (verb == "start" || verb == "restart") { // the job is done all the same
		u.Active, u.Sub, u.Result = "inactive", "dead", "success"
		return nil
	}
	switch verb {
	case "start", "restart":
		u.Active, u.Sub = "active", "running"
	case "stop":
		u.Active, u.Sub = "inactive", "dead"
	case "enable":
		u.File = "enabled"
	case "disable":
		u.File = "disabled"
	}
	return nil
}

// planned makes a plan the way the engine does: the time for planning ends with it,
// so whatever is done later has to use the time it is given then.
func planned(t *testing.T, d *Def, w *World, c Call) (*Plan, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	return d.Plan(ctx, w, c)
}

func (f *fake) Run(ctx context.Context, p Program) (string, error) {
	f.mu.Lock()
	f.ran = append(f.ran, p)
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(p.Args) == 0 || !strings.HasPrefix(p.Args[0], "/usr/bin/") && !strings.HasPrefix(p.Args[0], "/usr/libexec/hale/") {
		f.t.Errorf("a program must be named by its full path: %q", p.Args)
	}
	name := filepath.Base(p.Args[0])
	run, ok := f.programs[name]
	if !ok {
		f.t.Errorf("unexpected program: %q", p.Args)
		return "", &ExitError{Code: 127, Text: "not found"}
	}
	out, err := run(p.Args[1:])
	if p.Line != nil {
		for line := range strings.Lines(out) {
			p.Line(strings.TrimRight(line, "\n"))
		}
	}
	return out, err
}

func (f *fake) Zone(ctx context.Context) (Zone, error) {
	if err := ctx.Err(); err != nil {
		return Zone{}, err
	}
	return Zone{Name: "public", Ports: slices.Clone(f.ports), Services: f.services}, nil
}

func (f *fake) Port(ctx context.Context, zone, port, proto string, open bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p := port + "/" + proto
	f.ports = slices.DeleteFunc(f.ports, func(s string) bool { return s == p })
	if open {
		f.ports = append(f.ports, p)
	}
	return nil
}

func (f *fake) Profile(ctx context.Context) (string, []string, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	return f.power, []string{"power-saver", "balanced"}, nil
}

func (f *fake) SetProfile(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.power = name
	return nil
}

func (f *fake) Person(uid uint32) (Person, error) {
	return Person{UID: uid, GID: uid, Name: "deniz", Home: "/var/home/deniz"}, nil
}

func (f *fake) file(name, content string) {
	f.t.Helper()
	name = filepath.Join(f.Root, name)
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func bootcJSON(state string) string {
	entry := func(v string) string {
		if v == "" {
			return "null"
		}
		v, loaded := strings.CutSuffix(v, "-")
		return fmt.Sprintf(`{"cachedUpdate":%%s,"downloadOnly":%t,"image":{"architecture":"amd64","image":{"image":"ghcr.io/hale-linux/hale:45","transport":"registry"},"imageDigest":"sha256:%s","timestamp":"2026-12-0%sT10:00:00Z","version":"45.%s"},"incompatible":false,"ostree":{"checksum":"%s","deploySerial":0,"stateroot":"default"},"pinned":false}`,
			loaded, strings.Repeat(v, 64), v, v, strings.Repeat(v, 8))
	}
	// booted/staged/rollback/cached, with ! when the rollback is queued, and with -
	// after a staged one that nothing starts yet
	v := strings.Split(strings.TrimSuffix(state, "!"), "/")
	cached := "null"
	if v[3] != "" {
		cached = strings.TrimSuffix(strings.TrimPrefix(fmt.Sprintf(entry(v[3]), "null"), `{"cachedUpdate":null,"downloadOnly":false,"image":`), `,"incompatible":false,"ostree":{"checksum":"`+strings.Repeat(v[3], 8)+`","deploySerial":0,"stateroot":"default"},"pinned":false}`)
	}
	fill := func(s, with string) string {
		if s == "null" {
			return s
		}
		return fmt.Sprintf(s, with)
	}
	return fmt.Sprintf(`{"apiVersion":"org.containers.bootc/v1","kind":"BootcHost","spec":{},"status":{"booted":%s,"staged":%s,"rollback":%s,"rollbackQueued":%t,"type":"bootcHost"}}`,
		fill(entry(v[0]), cached), fill(entry(v[1]), "null"), fill(entry(v[2]), "null"), strings.HasSuffix(state, "!"))
}

func newFake(t *testing.T) *fake {
	t.Helper()
	p, problem, err := policy.Load("../../data/share/policy.json", filepath.Join(t.TempDir(), "policy.json"))
	if err != nil || problem != nil {
		t.Fatal(err, problem)
	}
	f := &fake{t: t, power: "balanced", ports: []string{"22000/tcp"}, services: []string{"ssh"}, image: "1//0/2", sink: "alsa_output.speaker", mood: "auto", scheme: "BreezeLight",
		screen: `{"name":"DP-1","enabled":true,"connected":true,"priority":1,"currentModeId":"1","scale":%s,"hdr":false,"vrrPolicy":0,"modes":[` +
			`{"id":"1","refreshRate":59.951,"size":{"width":2560,"height":1440}},{"id":"2","refreshRate":143.912,"size":{"width":2560,"height":1440}},{"id":"3","refreshRate":60,"size":{"width":1920,"height":1080}}]}`,
		units: map[string]*Unit{
			"bluetooth": {ID: "bluetooth.service", Names: []string{"bluetooth.service", "dbus-org.bluez.service"}, Description: "Bluetooth service", Load: "loaded", Active: "active", Sub: "running", File: "enabled"},
			"cups":      {ID: "cups.service", Description: "CUPS Scheduler", Load: "loaded", Active: "inactive", Sub: "dead", File: "disabled"},
			"broken":    {ID: "broken.service", Description: "Broken", Load: "loaded", Active: "inactive", File: "disabled", Result: "broken"},
			"static":    {ID: "man-db.service", Load: "loaded", Active: "inactive", File: "static"},
			"logind": {ID: "systemd-logind.service", Names: []string{"systemd-logind.service", "dbus-org.freedesktop.login1.service"}, Load: "loaded", Active: "active",
				File: "static"},
			"nm":       {ID: "NetworkManager.service", Load: "loaded", Active: "active", File: "enabled", Followers: []string{"NetworkManager.socket", "openvpn.service"}},
			"base":     {ID: "base.service", Load: "loaded", Active: "active", File: "enabled", Followers: []string{"haled.service", "cups.service"}},
			"template": {ID: "modprobe@evil.service", Load: "loaded", Active: "inactive", File: "static", Template: true},
			"masked":   {ID: "masked.service", Load: "masked", Active: "inactive", File: "masked"},
		},
		own: map[string]*Unit{"shell": {ID: "plasma-plasmashell.service", Description: "KDE Plasma Workspace", Load: "loaded", Active: "active", Sub: "running", File: "static"}},
	}
	root := t.TempDir()
	f.World = &World{Policy: p, Units: fakeUnits{f}, Programs: f, Firewall: f, Power: f, People: f, Root: root, NewID: id.New,
		Now:       func() time.Time { return time.Date(2026, 12, 24, 1, 30, 0, 0, time.FixedZone("TRT", 3*3600)) },
		Subvolume: func(path string) bool { return strings.HasPrefix(path, root) }}
	f.World.SetMode = p.SetMode
	f.World.Grants = &grants.Keeper{Dir: filepath.Join(root, grants.Dir)}
	if err := os.MkdirAll(filepath.Join(root, "var/home/deniz/Belgeler"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.programs = map[string]func([]string) (string, error){
		"journalctl": func(a []string) (string, error) { return "log line " + a[len(a)-1] + "\n", nil },
		"systemctl":  f.systemctl, "flatpak": f.flatpak, "podman": func([]string) (string, error) { return strings.Join(f.boxes, "\n"), nil },
		"distrobox": f.distrobox, "bootc": f.bootc, "rpm-ostree": func([]string) (string, error) { f.image = replaceAt(f.image, 1, ""); return "", nil },
		"hale-widgets": func([]string) (string, error) { return f.enforces, nil },
		"hale-design":  f.design, "kscreen-doctor": f.kscreen, "pactl": f.pactl, "busctl": f.busctl, "plasma-apply-colorscheme": f.colors,
		"haled": func(a []string) (string, error) { f.carried = append(f.carried, a[1]); return "", nil },
		"bwrap": func(a []string) (string, error) { return "sandboxed: " + a[len(a)-1], nil }, "btrfs": f.btrfs,
		"ss": func([]string) (string, error) {
			return "tcp   LISTEN 0      4096     127.0.0.53%lo:53       0.0.0.0:*    users:((\"systemd-resolve\",pid=871,fd=22))\n" +
				"tcp   LISTEN 0      511            0.0.0.0:8080     0.0.0.0:*    users:((\"node\",pid=99,fd=3))\n" +
				"tcp   LISTEN 0      128               [::]:22000       [::]:*    users:((\"syncthing\",pid=12,fd=3))\n", nil
		},
	}
	return f
}

func replaceAt(state string, i int, v string) string {
	parts := strings.Split(state, "/")
	parts[i] = v
	return strings.Join(parts, "/")
}

func (f *fake) systemctl(a []string) (string, error) {
	if a[1] != "show" {
		return "", change(f.lookup(f.own, a[len(a)-1]), a[2])
	}
	var all []string
	for _, name := range a[slices.Index(a, "--")+1:] {
		u := f.lookup(f.own, name)
		if u == nil {
			all = append(all, "Id="+name+"\nLoadState=not-found\n")
			continue
		}
		all = append(all, fmt.Sprintf("Id=%s\nNames=%s\nDescription=%s\nLoadState=%s\nActiveState=%s\nSubState=%s\nResult=success\nUnitFileState=%s\nActiveEnterTimestamp=@1766534400\nMemoryCurrent=[not set]\nRequiredBy=plasma-core.target\nBoundBy=%s\nConflicts=shutdown.target %s\n",
			u.ID, u.ID, u.Description, u.Load, u.Active, u.Sub, u.File, strings.Join(u.Followers, " "), strings.Join(u.Rivals, " ")))
	}
	return strings.Join(all, "\n"), nil
}

func (f *fake) flatpak(a []string) (string, error) {
	app := a[len(a)-1]
	dir := filepath.Join(f.Root, "var/lib/flatpak/app", app)
	switch {
	case strings.Contains(app, "missing"):
		return "", &ExitError{Code: 1, Text: "error: No remote refs found for ‘flathub’"}
	case a[0] == "install":
		f.file("/var/lib/flatpak/exports/share/applications/"+app+".desktop", "[Desktop Entry]\nName=Signal Desktop\nName[tr]=Signal\n[Desktop Action new]\nName=New\n")
		return "", os.MkdirAll(filepath.Join(dir, "current"), 0o755)
	}
	return "", os.RemoveAll(dir)
}

func (f *fake) distrobox(a []string) (string, error) {
	switch a[0] {
	case "create":
		f.boxes = append(f.boxes, a[slices.Index(a, "--name")+1])
	case "rm":
		f.boxes = slices.DeleteFunc(f.boxes, func(b string) bool { return b == a[len(a)-1] })
	case "enter":
		if a[len(a)-1] == "exit 3" {
			return "half of it\n", &ExitError{Code: 3}
		}
		return "ran " + a[len(a)-1], nil
	}
	return "", nil
}

func (f *fake) bootc(a []string) (string, error) {
	switch {
	case a[0] == "status":
		return bootcJSON(f.image), nil
	case a[0] == "upgrade" && slices.Contains(a, "--check"):
	case a[0] == "upgrade" && slices.Contains(a, "--from-downloaded"):
		f.image = replaceAt(f.image, 1, strings.TrimSuffix(strings.Split(f.image, "/")[1], "-"))
	case a[0] == "upgrade" && slices.Contains(a, "--download-only"):
		if f.surprise != "" { // the server has something else by now
			f.image = replaceAt(f.image, 3, f.surprise)
		}
		f.image = replaceAt(f.image, 1, strings.Split(f.image, "/")[3]+"-")
	case a[0] == "rollback" && strings.HasSuffix(f.image, "!"):
		f.image = strings.TrimSuffix(f.image, "!")
	default:
		f.image = replaceAt(f.image, 1, "") + "!"
	}
	return "", nil
}

func (f *fake) kscreen(a []string) (string, error) {
	if a[0] == "--json" {
		if !strings.Contains(f.screen, "%s") {
			return `{"outputs":[` + f.screen + `]}`, nil
		}
		return `{"outputs":[` + fmt.Sprintf(f.screen, "1") + `]}`, nil
	}
	screen := f.screen
	if strings.Contains(screen, "%s") {
		screen = fmt.Sprintf(screen, "1")
	}
	for _, arg := range a {
		what := strings.TrimPrefix(arg, "output.DP-1.")
		switch {
		case strings.HasPrefix(what, "mode."):
			screen = strings.Replace(screen, `"currentModeId":"`+screen[strings.Index(screen, `ModeId":"`)+9:][:1], `"currentModeId":"`+what[5:], 1)
		case strings.HasPrefix(what, "scale."):
			old := screen[strings.Index(screen, `"scale":`):strings.Index(screen, `,"hdr"`)]
			screen = strings.Replace(screen, old, `"scale":`+what[6:], 1)
		case what == "hdrAndWcg.enable":
			screen = strings.Replace(screen, `"hdr":false`, `"hdr":true`, 1)
		case what == "hdrAndWcg.disable":
			screen = strings.Replace(screen, `"hdr":true`, `"hdr":false`, 1)
		case what == "vrrpolicy.never":
			screen = strings.Replace(screen, `"vrrPolicy":2`, `"vrrPolicy":0`, 1)
		case what == "vrrpolicy.automatic":
			screen = strings.Replace(screen, `"vrrPolicy":0`, `"vrrPolicy":2`, 1)
		default:
			f.t.Errorf("unexpected display option %q", arg)
		}
	}
	f.screen = screen
	return "", nil
}

func (f *fake) pactl(a []string) (string, error) {
	switch {
	case a[len(a)-1] == "sinks":
		return `[{"index":60,"name":"alsa_output.speaker","description":"Hoparlör","properties":{"object.id":"51"}},
			{"index":61,"name":"bluez_output.WH","description":"WH-1000XM4","properties":{"object.id":"72"}}]`, nil
	case a[len(a)-1] == "sources":
		return `[{"index":70,"name":"alsa_output.speaker.monitor","description":"Monitor of Hoparlör","properties":{"object.id":"51"}},
			{"index":71,"name":"bluez_input.WH","description":"WH-1000XM4","properties":{"object.id":"73"}}]`, nil
	case a[0] == "get-default-sink":
		return f.sink + "\n", nil
	case a[0] == "set-default-sink":
		f.sink = a[1]
	}
	return "", nil
}

func (f *fake) busctl(a []string) (string, error) {
	switch {
	case slices.Contains(a, "MoodChoice"):
		return `s "` + f.mood + `"`, nil
	case slices.Contains(a, "SetMood"):
		f.mood = a[len(a)-1]
	case slices.Contains(a, "loadScript"):
		return "i 0", nil
	}
	return "", nil
}

func (f *fake) colors(a []string) (string, error) {
	if a[0] != "--list-schemes" {
		f.scheme = a[0]
		return "", nil
	}
	out := "You have the following color schemes on your system:\n"
	for _, s := range []string{"BreezeLight", "BreezeClassic", "BreezeDark"} {
		out += " * " + s
		if s == f.scheme {
			out += " (current color scheme)"
		}
		out += "\n"
	}
	return out, nil
}

func (f *fake) btrfs(a []string) (string, error) {
	switch a[1] {
	case "snapshot":
		return "", os.MkdirAll(a[len(a)-1], 0o755)
	case "delete":
		return "", os.RemoveAll(a[2])
	case "--dump":
		return "snapshot        ./01K/                           uuid=1 transid=9 parent_uuid=2 parent_transid=8\n" +
			"mkfile          ./01K/o300-12-0\n" +
			"rename          ./01K/o300-12-0                  dest=./01K/Belgeler/yeni\\ dosya.txt\n" +
			"update_extent   ./01K/Belgeler/yeni\\ dosya.txt  offset=0 len=12\n" +
			"update_extent   ./01K/notlar.txt                offset=0 len=12\n" +
			"unlink          ./01K/eski.txt\n" +
			"rename          ./01K/a.txt                     dest=./01K/b.txt\n" +
			"utimes          ./01K/                          atime=1\n", nil
	}
	return "", nil
}

// state is everything an action can change, to compare before and after.
func (f *fake) state() string {
	var b strings.Builder
	for _, all := range []map[string]*Unit{f.units, f.own} {
		for _, name := range slices.Sorted(maps.Keys(all)) {
			fmt.Fprintf(&b, "%s %s %s\n", name, all[name].Active, all[name].File)
		}
	}
	ports := slices.Sorted(slices.Values(f.ports))
	fmt.Fprintln(&b, f.power, ports, f.boxes, f.image, f.sink, f.mood, f.scheme, f.inUse(), f.Policy.Mode())
	if strings.Contains(f.screen, "%s") {
		f.screen = fmt.Sprintf(f.screen, "1")
	}
	fmt.Fprintln(&b, f.screen)
	for _, dir := range []string{"var/lib/flatpak/app", "var/lib/hale"} {
		_ = filepath.WalkDir(filepath.Join(f.Root, dir), func(path string, d os.DirEntry, err error) error {
			if err == nil && !strings.HasSuffix(path, "/"+filepath.Base(dir)) && !strings.HasSuffix(path, "snapshots") && !strings.HasSuffix(path, "/widgets") && !strings.HasSuffix(path, "/1000") {
				fmt.Fprintln(&b, strings.TrimPrefix(path, f.Root))
			}
			return nil
		})
	}
	return b.String()
}
