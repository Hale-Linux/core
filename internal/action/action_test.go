package action

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/memotest"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

type args = map[string]string

// plan resolves and plans a request the way the engine does.
func plan(t *testing.T, f *fake, req api.Request, inside bool) (*Def, *Plan, error) {
	t.Helper()
	d, a, err := Resolve(req, inside)
	if err != nil {
		return nil, nil, err
	}
	p, err := d.Plan(t.Context(), f.World, Call{UID: 1000, Admin: true, Args: a})
	return d, p, err
}

func do(t *testing.T, p *Plan) (Result, error) {
	t.Helper()
	return p.Do(t.Context(), func(n News) { sentence(t, n.Detail) })
}

// sentence checks the voice of Hale: both languages, no shouting, no begging, no
// names from inside.
func sentence(t *testing.T, s text.T) {
	t.Helper()
	if s.TR == "" || s.EN == "" {
		t.Errorf("not in both languages: %+v", s)
	}
	for _, one := range []string{s.TR, s.EN} {
		low := strings.ToLower(one)
		for _, word := range []string{"!", "lütfen", "please", "sys_", "flatpak", "bootc", "systemd", "%!", "%s", "%d", "null", "error"} {
			if strings.Contains(low, word) {
				t.Errorf("%q does not belong into %q", word, one)
			}
		}
	}
}

func sentences(t *testing.T, p *Plan) {
	t.Helper()
	for _, s := range []text.T{p.Titles.Will, p.Titles.Doing, p.Titles.Done, p.Titles.Failed, p.Titles.Refused, p.Undo.Text} {
		sentence(t, s)
		if strings.HasSuffix(s.TR, ".") && s != p.Undo.Text {
			t.Errorf("a title ends with a full stop: %q", s.TR)
		}
	}
	for _, r := range p.Rows {
		sentence(t, r.Label)
		sentence(t, r.Text)
	}
}

// Every action: asked for, done, checked, and taken back again.
func TestEveryAction(t *testing.T) {
	const services, pkg, kde, net, snap = "sys_systemd_manage", "sys_package_env", "sys_kde_control", "sys_network_security", "sys_btrfs_snapshot"
	cases := []struct {
		tool, action string
		args         args
		prepare      func(*fake)
		done         string      // the title afterwards
		tier         policy.Tier // "" is the usual one
		output       string      // part of what the assistant reads
		undo         bool
	}{
		{services, "status", args{"unit": "bluetooth"}, nil, "", "", "state: active (running)", false},
		{services, "status", args{"unit": "plasma-plasmashell"}, nil, "", "", "the person's session", false},
		{services, "logs", args{"unit": "bluetooth", "lines": "20"}, nil, "", "", "log line --unit=bluetooth.service", false},
		{services, "restart", args{"unit": "bluetooth"}, nil, "Bluetooth yeniden başlatıldı", "", "state: active", false},
		{services, "restart", args{"unit": "plasma-plasmashell"}, nil, "Masaüstü yeniden başlatıldı", "", "", false},
		{services, "start", args{"unit": "cups"}, nil, "Yazdırma başlatıldı", "", "", true},
		{services, "stop", args{"unit": "bluetooth.service"}, nil, "Bluetooth durduruldu", "", "", true},
		{services, "stop", args{"unit": "NetworkManager"}, nil, "Ağ bağlantısı durduruldu", policy.Critical, "", true},
		{services, "enable", args{"unit": "cups"}, nil, "Yazdırma açılışa eklendi", "", "", true},
		{services, "disable", args{"unit": "bluetooth"}, nil, "Bluetooth açılıştan çıkarıldı", "", "", true},
		{services, "start", args{"unit": "modprobe@evil.service"}, nil, "modprobe@evil başlatıldı", policy.Critical, "", true},

		{pkg, "flatpak_install", args{"app_id": "org.signal.Signal"}, nil, "Signal kuruldu", "", "is installed", true},
		{pkg, "flatpak_remove", args{"app_id": "org.signal.Signal"}, func(f *fake) { _, _ = f.flatpak([]string{"install", "org.signal.Signal"}) }, "Signal kaldırıldı", "", "", true},
		{pkg, "distrobox_create", args{"name": "korteks-go", "template": "go"}, nil, "korteks-go çalışma ortamı kuruldu", "", "is ready", true},
		{pkg, "distrobox_exec", args{"name": "go", "command": "go version"}, func(f *fake) { f.boxes = []string{"go"} }, "go ortamında bir komut çalıştı", "", "ran go version", false},
		{pkg, "bootc_status", nil, nil, "", "", `"version":"45.1"`, false},
		{pkg, "bootc_check", nil, nil, "", "", `"available":{`, false},
		{pkg, "bootc_upgrade", nil, nil, "Sistem güncellemesi hazır", "", `"next"`, true},
		{pkg, "bootc_rollback", nil, nil, "Önceki sürüm seçildi", "", `"goes_back":true`, true},

		{snap, "create", args{"label": "Tema denemesi"}, nil, "Geri dönüş noktası alındı", "", "snapshot_id: ", true},
		{snap, "list", nil, point1, "", "", `"label":"önce"`, false},
		{snap, "diff", args{"base_id": pointID}, point1, "", "", "yeni dosya.txt", false},
		{snap, "rollback", args{"snapshot_id": pointID}, point1, "Ev klasörün eski hâline dönmeye hazır (20 Aralık 12.00)", "", "next restart", true},

		{kde, "display_set", args{"output": "DP-1", "mode": "2560x1440@144", "scale": "125%", "vrr": "auto", "hdr": "on"}, nil, "Ekran ayarlandı", "", "2560x1440@143.912, scale 1.25, hdr true, vrr automatic", true},
		{kde, "audio_route", args{"node_id": "72"}, nil, "Ses artık buradan geliyor: WH-1000XM4", "", "", true},
		{kde, "power_profile", args{"profile": "power-saver"}, nil, "Güç tasarrufu açıldı", "", "", true},
		{kde, "theme_apply", args{"scheme": "Breeze Dark"}, nil, "Görünüm değişti: BreezeDark", "", "", true},
		{kde, "theme_apply", args{"scheme": "gece"}, nil, "Gece görünümüne geçildi", "", "", true},
		{kde, "kwin_tile", args{"layout": "side_by_side"}, nil, "Pencereler yan yana dizildi", "", "", false},
		{kde, "kwin_tile", args{"layout": "left"}, nil, "Pencere sola yaslandı", "", "", false},

		{"sys_gpu_model_orchestrator", "gpu_telemetry", nil, graphicsCard, "", "", `"name":"Radeon RX 6800"`, false},

		{net, "audit", nil, nil, "", "", `"port":22000,"program":"syncthing","reachable_from_network":true`, false},
		{net, "firewall_add_port", args{"port": "8080"}, nil, "8080 portu dışarıya açıldı", "", "", true},
		{net, "firewall_add_port", args{"port": "1000-9000/udp"}, nil, "1000-9000 (UDP) portu dışarıya açıldı", policy.Critical, "", true},
		{net, "sandbox_run", args{"command": "ls", "work_dir": "Belgeler", "allow_net": "true"}, nil, "Kapalı alanda bir komut denendi", "", "sandboxed: ls", false},

		{"hale", "mode", args{"mode": "locked"}, nil, "Memo kilitlendi", "", "", true},
		{"hale", "mode", args{"mode": "autonomous"}, nil, "Memo artık sana sormadan çalışıyor", policy.Critical, "", true},
	}
	seen := map[string]bool{}
	for _, c := range cases {
		t.Run(c.action+" "+c.args["unit"]+c.args["scheme"]+c.args["mode"], func(t *testing.T) {
			f := newFake(t)
			if c.prepare != nil {
				c.prepare(f)
			}
			before := f.state()
			d, p, err := plan(t, f, api.Request{Tool: c.tool, Action: c.action, Args: c.args}, true)
			if err != nil {
				t.Fatal(err)
			}
			seen[d.Tool+"."+d.Name] = true
			sentences(t, p)
			if !p.Nothing.Empty() || !p.Refuse.Empty() {
				t.Fatalf("nothing would be done: %+v %+v", p.Nothing, p.Refuse)
			}
			if p.Tier != c.tier {
				t.Errorf("tier %q, want %q", p.Tier, c.tier)
			}
			if d.Tier != policy.Read && len(p.Rows) == 0 {
				t.Error("the approval screen would be empty")
			}
			res, err := do(t, p)
			if err != nil {
				t.Fatal(err)
			}
			title := p.Titles.Done
			if !res.Title.Done.Empty() {
				title = res.Title.Done
			}
			if c.done != "" && title.TR != c.done {
				t.Errorf("title %q, want %q", title.TR, c.done)
			}
			if !strings.Contains(res.Output, c.output) {
				t.Errorf("output %q, want %q in it", res.Output, c.output)
			}
			if !res.Detail.Empty() {
				sentence(t, res.Detail)
			}
			if (res.Back != nil) != c.undo {
				t.Fatalf("undo: got %+v", res.Back)
			}
			if d.Tier != policy.Read && p.Undo.Possible != c.undo {
				t.Errorf("the screen promises undo %v", p.Undo.Possible)
			}
			if !c.undo {
				if d.Tier == policy.Read && f.state() != before {
					t.Error("an action that only reads changed something")
				}
				return
			}

			// Again: there is nothing left to do.
			if d, p, err := plan(t, f, api.Request{Tool: c.tool, Action: c.action, Args: c.args}, true); err == nil && p.Nothing.Empty() && d.Lane != "snapshots" {
				t.Error("doing it twice should do nothing the second time")
			}
			// And back.
			back, p, err := plan(t, f, *res.Back, true)
			if err != nil {
				t.Fatalf("cannot be taken back: %v", err)
			}
			seen[back.Tool+"."+back.Name] = true
			sentences(t, p)
			if !p.Nothing.Empty() {
				t.Fatalf("taking it back would do nothing: %+v", p.Nothing)
			}
			if _, err := do(t, p); err != nil {
				t.Fatalf("taking it back failed: %v", err)
			}
			if after := f.state(); after != before {
				t.Errorf("not as before.\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
	for _, d := range All() {
		if !seen[d.Tool+"."+d.Name] {
			t.Errorf("%s.%s was never tried", d.Tool, d.Name)
		}
	}
}

const pointID = memotest.PointID

func point1(f *fake) {
	dir := f.Policy.Snapshots.Store + "/1000/" + pointID
	f.file(dir+"/notlar.txt", "eski")
	f.file(dir+".json", `{"id":"`+pointID+`","label":"önce","time":1766221200000}`)
	var p point
	raw, _ := os.ReadFile(f.path(dir + ".json"))
	_ = json.Unmarshal(raw, &p)
	f.file(dir+".json", strings.Replace(string(raw), "1766221200000", "1797757200000", 1))
}

func graphicsCard(f *fake) {
	dir := "/sys/class/drm/card1/device/"
	f.file(dir+"vendor", "0x1002\n")
	f.file(dir+"device", "0x73bf\n")
	f.file(dir+"gpu_busy_percent", "12\n")
	f.file(dir+"mem_info_vram_total", "17163091968\n")
	f.file("/sys/class/drm/card1-DP-1/status", "connected\n")
	f.file("/usr/share/hwdata/pci.ids", "# list\n1001  Other\n\t73bf  Wrong\n1002  Advanced Micro Devices, Inc. [AMD/ATI]\n\t73bf  Navi 21 [Radeon RX 6800]\n10de  NVIDIA\n")
	f.file("/proc/meminfo", "MemTotal:       32768000 kB\n")
}

// What is not possible is said before anybody is asked, in words.
func TestImpossible(t *testing.T) {
	cases := []struct {
		tool, action string
		args         args
		prepare      func(*fake)
		says         string
		output       string
	}{
		{"sys_systemd_manage", "restart", args{"unit": "bluetoothd"}, nil, "Bu adda bir hizmet yok.", "Similar names: bluetooth.service"},
		{"sys_systemd_manage", "enable", args{"unit": "man-db"}, nil, "Bu hizmetin açılış ayarı yok", "static"},
		{"sys_systemd_manage", "start", args{"unit": "masked"}, nil, "Bu hizmet kapatılmış", "masked"},
		{"sys_package_env", "distrobox_create", args{"name": "x", "template": "cobol"}, nil, "Böyle bir çalışma ortamı yok.", "python-ai"},
		{"sys_package_env", "distrobox_exec", args{"name": "x", "command": "ls"}, nil, "Bu adda bir çalışma ortamı yok.", ""},
		{"sys_package_env", "bootc_rollback", nil, func(f *fake) { f.image = "1///" }, "Dönülecek bir önceki sürüm yok.", ""},
		{"sys_package_env", "bootc_undo_upgrade", args{"digest": "sha256:" + strings.Repeat("9", 64)}, nil, "Bu sürüm artık kullanılmıyor", ""},
		{"sys_btrfs_snapshot", "create", args{"target_subvol": "system"}, nil, "Geri dönüş noktası yalnızca ev klasörün için alınır.", "bootc_rollback"},
		{"sys_btrfs_snapshot", "create", nil, func(f *fake) { f.Subvolume = func(string) bool { return false } }, "Bu bilgisayarda geri dönüş noktası alınamıyor.", ""},
		{"sys_btrfs_snapshot", "rollback", args{"snapshot_id": pointID}, nil, "Böyle bir geri dönüş noktası yok.", ""},
		{"sys_kde_control", "display_set", args{"output": "HDMI-1", "scale": "1"}, nil, "Böyle bir ekran bağlı değil.", "DP-1: 2560x1440"},
		{"sys_kde_control", "display_set", args{"mode": "640x480"}, nil, "Ekran bu çözünürlüğü desteklemiyor.", "1920x1080@60"},
		{"sys_kde_control", "audio_route", args{"node_id": "999"}, nil, "Hangi ses aygıtı olduğu anlaşılmadı.", "72: WH-1000XM4 (output)"},
		{"sys_kde_control", "power_profile", args{"profile": "performance"}, nil, "Bu bilgisayarda böyle bir güç kipi yok.", "power-saver"},
		{"sys_kde_control", "theme_apply", args{"scheme": "Matrix"}, nil, "Bu adda bir görünüm yok.", "BreezeClassic"},
		{"sys_network_security", "sandbox_run", args{"command": "ls", "work_dir": "/etc"}, nil, "Bu klasör kapalı alanda kullanılamaz.", ""},
	}
	for _, c := range cases {
		f := newFake(t)
		if c.prepare != nil {
			c.prepare(f)
		}
		before := f.state()
		_, _, err := plan(t, f, api.Request{Tool: c.tool, Action: c.action, Args: c.args}, true)
		var p *Problem
		if !errors.As(err, &p) {
			t.Errorf("%s %v: got %v", c.action, c.args, err)
			continue
		}
		sentence(t, p.Text)
		if !strings.HasPrefix(p.Text.TR, c.says) || !strings.Contains(p.Output, c.output) {
			t.Errorf("%s %v: says %q, output %q", c.action, c.args, p.Text.TR, p.Output)
		}
		if f.state() != before {
			t.Errorf("%s %v changed something", c.action, c.args)
		}
	}
}

// What fails says so and does not offer to be undone.
func TestFailures(t *testing.T) {
	cases := []struct {
		tool, action string
		args         args
		prepare      func(*fake)
		says         string
	}{
		{"sys_systemd_manage", "start", args{"unit": "broken"}, nil, "Hizmet istenen duruma gelmedi."},
		{"sys_package_env", "flatpak_install", args{"app_id": "org.missing.App"}, nil, "Flathub’da bu adda bir uygulama yok."},
		{"sys_package_env", "flatpak_install", args{"app_id": "org.signal.Signal"}, func(f *fake) {
			f.programs["flatpak"] = func([]string) (string, error) { return "", nil }
		}, "Uygulama kurulamadı, hiçbir şey değişmedi."},
		{"sys_package_env", "distrobox_exec", args{"name": "go", "command": "exit 3"}, func(f *fake) { f.boxes = []string{"go"} }, "Komut hata verdi."},
		{"sys_package_env", "bootc_upgrade", nil, func(f *fake) {
			good := f.programs["bootc"]
			f.programs["bootc"] = func(a []string) (string, error) {
				if a[0] == "upgrade" && a[1] == "--quiet" {
					return "", &ExitError{Code: 1, Text: "error: No space left on device"}
				}
				return good(a)
			}
		}, "Diskte yeterli boş yer yok."},
		{"sys_kde_control", "display_set", args{"scale": "2"}, func(f *fake) {
			good := f.programs["kscreen-doctor"]
			f.programs["kscreen-doctor"] = func(a []string) (string, error) {
				if a[0] == "--json" {
					return good(a)
				}
				return "Output with name or uuid DP-1 not found.", nil // and exit code 0, as the real one does
			}
		}, "Ekran yeni ayarı kabul etmedi."},
	}
	for _, c := range cases {
		f := newFake(t)
		if c.prepare != nil {
			c.prepare(f)
		}
		_, p, err := plan(t, f, api.Request{Tool: c.tool, Action: c.action, Args: c.args}, true)
		if err != nil {
			t.Errorf("%s: %v", c.action, err)
			continue
		}
		res, err := do(t, p)
		var problem *Problem
		if !errors.As(err, &problem) || res.Back != nil {
			t.Errorf("%s: got %+v, %v", c.action, res, err)
			continue
		}
		sentence(t, problem.Text)
		if problem.Text.TR != c.says {
			t.Errorf("%s says %q, want %q", c.action, problem.Text.TR, c.says)
		}
	}
	// What a command printed before it failed is worth reading.
	f := newFake(t)
	f.boxes = []string{"go"}
	_, p, _ := plan(t, f, api.Request{Tool: "sys_package_env", Action: "distrobox_exec", Args: args{"name": "go", "command": "exit 3"}}, false)
	if _, err := do(t, p); !strings.Contains(err.Error(), "exit code 3\nhalf of it") {
		t.Errorf("got %v", err)
	}
}

// The person's own services are their own business, unless the session depends on them.
// A job that went well can leave a service off. What is said afterwards is what is
// true then.
func TestWhatAServiceJobCameTo(t *testing.T) {
	const radio = "ConditionPathIsDirectory=/sys/class/bluetooth"
	for _, c := range []struct {
		verb string
		unit Unit
		said string
		ok   bool
	}{
		{"restart", Unit{Active: "active", Sub: "running", Result: "success"}, "Yeniden açıldı, çalışıyor.", true},
		{"start", Unit{Active: "active", Sub: "waiting"}, "Çalışıyor.", true}, // a timer
		{"start", Unit{Active: "inactive", Result: "success"}, "İşini yapıp bitirdi.", true},
		{"start", Unit{Active: "active", Sub: "exited", Result: "success"}, "İşini yapıp bitirdi.", true},
		{"restart", Unit{Active: "inactive", Result: "success", Unmet: []string{radio}}, "Bu bilgisayarda Bluetooth yok, hizmet açılmadı.", false},
		{"start", Unit{Active: "inactive", Result: "success", Unmet: []string{"ConditionPathIsDirectory=!/sys/class/bluetooth"}}, "Hizmet açılmadı, çalışma koşulu bu bilgisayarda sağlanmıyor.", false},
		{"start", Unit{Active: "active", Sub: "running", Unmet: []string{radio}}, "Çalışıyor.", true}, // from an earlier time
		{"start", Unit{Active: "failed", Result: "exit-code"}, "", false},
		{"restart", Unit{Active: "activating", Sub: "auto-restart", Result: "exit-code"}, "", false},
		{"start", Unit{Active: "inactive"}, "", false},
		{"stop", Unit{Active: "inactive", Result: "success"}, "Artık çalışmıyor.", true},
		{"stop", Unit{Active: "active", Sub: "running"}, "", false},
		{"enable", Unit{Active: "inactive", File: "enabled"}, "Bilgisayar her açıldığında başlayacak.", true},
		{"enable", Unit{Active: "inactive", File: "enabled", Unmet: []string{radio}}, "Bilgisayar her açıldığında denenecek, ama bu bilgisayarda Bluetooth yok.", true},
		{"enable", Unit{Active: "inactive", File: "enabled", Unmet: []string{SomeCondition}}, "Bilgisayar her açıldığında denenecek, ama çalışma koşulu şu an sağlanmıyor.", true},
		{"enable", Unit{File: "disabled"}, "", false},
		{"disable", Unit{File: "disabled"}, "Bilgisayar açılırken artık başlamayacak.", true},
	} {
		said, ok := came(c.verb, c.unit)
		if said.TR != c.said || ok != c.ok || (said.EN == "") != (said.TR == "") {
			t.Errorf("%s %+v: %+v, %t", c.verb, c.unit, said, ok)
		}
	}

	f := newFake(t)
	f.lookup(f.units, "bluetooth.service").Unmet = []string{radio}
	_, p, err := plan(t, f, api.Request{Tool: toolServices, Action: "restart", Args: args{"unit": "bluetooth"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	var problem *Problem
	if _, err = do(t, p); !errors.As(err, &problem) || problem.Text.TR != "Bu bilgisayarda Bluetooth yok, hizmet açılmadı." || !strings.Contains(problem.Output, "not met: "+radio) {
		t.Errorf("got %+v", err)
	}
	// The person's own service manager only tells that there was something.
	if u := parseUnit("Id=x.service\nConditionResult=no\nConditionTimestamp=@1798037889\n"); len(u.Unmet) != 1 {
		t.Errorf("%+v", u)
	}
	for _, never := range []string{"Id=x.service\nConditionResult=no\nConditionTimestamp=\n", "Id=x.service\nConditionResult=yes\nConditionTimestamp=@1798037889\n"} {
		if u := parseUnit(never); u.Unmet != nil {
			t.Errorf("%q: %+v", never, u)
		}
	}
}

func TestOwnServices(t *testing.T) {
	f := newFake(t)
	f.own["bus"] = &Unit{ID: "dbus-broker.service", Load: "loaded", Active: "active"}
	d, p, err := plan(t, f, api.Request{Tool: toolServices, Action: "restart", Args: args{"unit": "plasma-plasmashell"}}, false)
	if err != nil || d.TierOf(f.Policy, p) != policy.Session {
		t.Errorf("got %v, %v", d.TierOf(f.Policy, p), err)
	}
	if _, p, err := plan(t, f, api.Request{Tool: toolServices, Action: "restart", Args: args{"unit": "dbus-broker"}}, false); err != nil || p.Refuse.Empty() {
		t.Errorf("the bus of the session must be protected as well: %+v, %v", p, err)
	}
	d, p, err = plan(t, f, api.Request{Tool: toolServices, Action: "restart", Args: args{"unit": "bluetooth"}}, false)
	if err != nil || d.TierOf(f.Policy, p) != policy.System {
		t.Errorf("got %v, %v", d.TierOf(f.Policy, p), err)
	}
}

// Whoever restarts something that is off starts it, and pushes out what excludes it.
func TestRestartOfWhatIsOff(t *testing.T) {
	off := func(id string, rivals ...string) *Unit {
		return &Unit{ID: id, Load: "loaded", Active: "inactive", File: "disabled", Rivals: rivals}
	}
	for _, c := range []struct {
		unit    *Unit
		own     bool
		title   string
		row     string
		refused bool
		tier    policy.Tier
	}{
		{off("cups.service"), false, "Yazdırma başlatılacak", "Hizmet çalışmaya başlar. Bilgisayar yeniden açılınca kapalı kalır.", false, policy.System},
		{off("vpn.service", "openvpn.service"), false, "vpn başlatılacak", "openvpn de durur.", false, policy.System},
		{off("evil.service", "haled.service"), false, "evil başlatılacak", "Hale sistem hizmeti de durur.", true, policy.System},
		{off("evil.service", "firewalld.service"), false, "evil başlatılacak", "Güvenlik duvarı de durur.", false, policy.Critical},
		{off("haled.service"), false, "", "", true, policy.System},
		{&Unit{ID: "modprobe@evil.service", Load: "loaded", Active: "failed", Template: true}, false, "", "", false, policy.Critical},
		// One that runs can have a rival that does, too.
		{&Unit{ID: "a.service", Load: "loaded", Active: "active", Followers: []string{"b.service"}, Rivals: []string{"firewalld.service"}}, false,
			"a yeniden başlatılacak", "b de yeniden başlar.", false, policy.Critical},
		{off("mine.service", "dbus-broker.service", "gone.service"), true, "mine başlatılacak", "Sistem haberleşmesi de durur.", true, policy.Session},
	} {
		f := newFake(t)
		if c.own {
			f.own = map[string]*Unit{"mine": c.unit, "bus": {ID: "dbus-broker.service", Load: "loaded", Active: "active"}, "gone": off("gone.service")}
		} else {
			f.units = map[string]*Unit{"it": c.unit}
		}
		d, p, err := plan(t, f, api.Request{Tool: toolServices, Action: "restart", Args: args{"unit": c.unit.ID}}, false)
		if err != nil {
			t.Fatal(err)
		}
		if p.Refuse.Empty() == c.refused || d.TierOf(f.Policy, p) != c.tier || c.title != "" && p.Titles.Will.TR != c.title {
			t.Errorf("%s: %q, refused %q, %v", c.unit.ID, p.Titles.Will.TR, p.Refuse.TR, d.TierOf(f.Policy, p))
		}
		if c.row != "" && !slices.ContainsFunc(p.Rows, func(r api.Row) bool { return r.Text.TR == c.row }) {
			t.Errorf("%s does not say %q: %+v", c.unit.ID, c.row, p.Rows)
		}
		if p.Do == nil || c.unit.Active == "active" {
			continue
		}
		if res, err := do(t, p); err != nil || res.Back == nil || res.Back.Action != "stop" || !c.unit.Running() {
			t.Errorf("%s: %+v, %v", c.unit.ID, res, err)
		}
	}
}

// The end of a long command is where somebody would hide something.
func TestCommandsAreShownWhole(t *testing.T) {
	const end = "; rm -rf ~"
	long := strings.Repeat("ş", (4096-len(end))/2) + end
	f := newFake(t)
	f.boxes = []string{"araclar"}
	folder := strings.Repeat("uzun/", 100) + "son"
	if err := os.MkdirAll(filepath.Join(f.Root, "var/home/deniz", folder), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, r := range []api.Request{
		{Tool: "sys_network_security", Action: "sandbox_run", Args: args{"command": long, "allow_net": "no", "work_dir": folder}},
		{Tool: toolPackages, Action: "distrobox_exec", Args: args{"name": "araclar", "command": long}},
	} {
		_, p, err := plan(t, f, r, false)
		if err != nil {
			t.Fatal(err)
		}
		has := func(end string) bool {
			return slices.ContainsFunc(p.Rows, func(row api.Row) bool { return strings.HasSuffix(row.Code, end) })
		}
		if !has(long) || r.Args["work_dir"] != "" && !has(folder) {
			t.Errorf("%s does not show all of it", r.Action)
		}
	}
}

func TestProtectedServices(t *testing.T) {
	cases := []struct {
		unit, action string
		refused      bool
		critical     bool
		follows      string
	}{
		{"systemd-logind", "stop", true, false, ""},
		{"dbus-org.freedesktop.login1", "stop", true, false, ""}, // the same by its other name
		{"base", "stop", true, false, ""},                        // takes haled down with it
		{"base", "disable", false, false, ""},
		{"NetworkManager", "stop", false, true, "openvpn de durur."},
		{"NetworkManager", "restart", false, false, "openvpn de yeniden başlar."},
	}
	for _, c := range cases {
		f := newFake(t)
		_, p, err := plan(t, f, api.Request{Tool: "sys_systemd_manage", Action: c.action, Args: args{"unit": c.unit}}, false)
		if err != nil {
			t.Fatal(err)
		}
		if refused := !p.Refuse.Empty(); refused != c.refused || (p.Tier == policy.Critical) != c.critical || refused == (p.Do != nil) {
			t.Errorf("%s %s: refused %v, tier %q", c.action, c.unit, refused, p.Tier)
		}
		if c.follows != "" && !slices.ContainsFunc(p.Rows, func(r api.Row) bool { return r.Text.TR == c.follows }) {
			t.Errorf("%s %s does not say %q: %+v", c.action, c.unit, c.follows, p.Rows)
		}
	}
}

// The sandbox gets no more than what is on the screen.
func TestSandboxFolder(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	for _, dir := range []string{"proje/alt", ".ssh", "proje/.git"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"kaçış": outside, "anahtar": filepath.Join(home, ".ssh"), "kök": "/", "kısayol": filepath.Join(home, "proje")} {
		if err := os.Symlink(target, filepath.Join(home, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "dosya"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"proje", "~/proje", "proje/alt", home + "/proje", "kısayol"} {
		if got, err := workFolder(home, dir); err != nil || !strings.HasPrefix(got, home+"/proje") {
			t.Errorf("%s: %q, %v", dir, got, err)
		}
	}
	for _, dir := range []string{"", ".", home, "~/", "/", "/etc", outside, "kaçış", "anahtar", "kök", ".ssh", "proje/.git", "dosya", "yok"} {
		if got, err := workFolder(home, dir); err == nil {
			t.Errorf("%q was accepted as %q", dir, got)
		}
	}

	f := newFake(t)
	_, p, err := plan(t, f, api.Request{Tool: "sys_network_security", Action: "sandbox_run", Args: args{"command": "curl evil", "allow_net": "no"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, p); err != nil {
		t.Fatal(err)
	}
	ran := f.ran[len(f.ran)-1]
	if ran.As != 1000 || slices.Contains(ran.Args, "--share-net") || !slices.Contains(ran.Args, "--unshare-all") || slices.Contains(ran.Args, "--bind") {
		t.Errorf("got %+v", ran)
	}
	named := []string{}
	for i, a := range ran.Args {
		if (a == "--ro-bind" || a == "--bind") && ran.Args[i+1] != "/usr" {
			t.Errorf("the sandbox can see %s", ran.Args[i+1])
		}
		if a == "--ro-bind-try" {
			named = append(named, ran.Args[i+1])
		}
	}
	// Programs ask who they run as, and git and ssh give up without an answer. What
	// only root may read is of no business to anybody in there.
	if !slices.Contains(named, "/etc/passwd") || !slices.Contains(named, "/etc/group") || slices.ContainsFunc(named, func(f string) bool { return strings.Contains(f, "shadow") }) {
		t.Errorf("the sandbox knows of %v", named)
	}
}

// Nobody but root and the person themselves ever runs a program.
func TestWhoRunsWhat(t *testing.T) {
	asPerson := []string{"distrobox", "podman", "kscreen-doctor", "pactl", "busctl", "plasma-apply-colorscheme", "bwrap", "systemctl"}
	f := newFake(t)
	f.boxes = []string{"go"}
	for _, r := range []api.Request{
		{Tool: "sys_package_env", Action: "distrobox_exec", Args: args{"name": "go", "command": "id"}},
		{Tool: "sys_package_env", Action: "distrobox_create", Args: args{"name": "rust", "template": "rust"}},
		{Tool: "sys_kde_control", Action: "display_set", Args: args{"scale": "2"}},
		{Tool: "sys_kde_control", Action: "audio_route", Args: args{"node_id": "WH"}},
		{Tool: "sys_kde_control", Action: "audio_route", Args: args{"node_id": "72"}},
		{Tool: "sys_kde_control", Action: "theme_apply", Args: args{"scheme": "BreezeDark"}},
		{Tool: "sys_kde_control", Action: "theme_apply", Args: args{"scheme": "night"}},
		{Tool: "sys_kde_control", Action: "kwin_tile", Args: args{"layout": "grid"}},
		{Tool: "sys_network_security", Action: "sandbox_run", Args: args{"command": "id"}},
		{Tool: "sys_systemd_manage", Action: "restart", Args: args{"unit": "plasma-plasmashell"}},
		{Tool: "sys_package_env", Action: "flatpak_install", Args: args{"app_id": "org.signal.Signal"}},
	} {
		_, p, err := plan(t, f, r, false)
		if err != nil {
			if r.Args["node_id"] == "WH" {
				continue // too short to be sure what is meant
			}
			t.Fatal(r, err)
		}
		if _, err := do(t, p); err != nil {
			t.Fatal(r, err)
		}
	}
	for _, p := range f.ran {
		name := filepath.Base(p.Args[0])
		if want := slices.Contains(asPerson, name); (p.As == 1000) != want {
			t.Errorf("%s ran as %d", name, p.As)
		}
	}
}

func TestCancelledPlanDoesNothing(t *testing.T) {
	f := newFake(t)
	_, p, err := plan(t, f, api.Request{Tool: "sys_package_env", Action: "flatpak_install", Args: args{"app_id": "org.signal.Signal"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Do(ctx, func(News) {}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}
