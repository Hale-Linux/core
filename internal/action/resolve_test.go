package action

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/words"
)

// memoRequests is everything the assistant can send: its tools with all their
// actions and arguments, as its tool descriptions have them. Every value is one a
// model would really write.
var memoRequests = []struct {
	tool, action string
	args         args
}{
	{"sys_systemd_manage", "status", args{"unit": "NetworkManager.service"}},
	{"sys_systemd_manage", "logs", args{"unit": "NetworkManager.service", "lines": "50"}},
	{"sys_systemd_manage", "start", args{"unit": "cups"}},
	{"sys_systemd_manage", "stop", args{"unit": "cups.service"}},
	{"sys_systemd_manage", "restart", args{"unit": "bluetooth.service", "lines": "50"}},
	{"sys_systemd_manage", "enable", args{"unit": "fstrim.timer"}},
	{"sys_systemd_manage", "disable", args{"unit": "cups.socket"}},
	{"sys_package_env", "flatpak_install", args{"app_id": "org.mozilla.firefox"}},
	{"sys_package_env", "flatpak_remove", args{"app_id": "com.github.tchx84.Flatseal"}},
	{"sys_package_env", "distrobox_create", args{"name": "korteks-go", "template": "go"}},
	{"sys_package_env", "distrobox_create", args{"name": "korteks-python-ai", "template": "python-ai", "command": ""}},
	{"sys_package_env", "distrobox_exec", args{"name": "korteks-go", "command": "cd ~/proje && go test ./... | tail -5"}},
	{"sys_package_env", "bootc_status", nil},
	{"sys_package_env", "bootc_upgrade", nil},
	{"sys_package_env", "bootc_rollback", nil},
	{"sys_btrfs_snapshot", "create", args{"label": "Tema değişikliğinden önce"}},
	{"sys_btrfs_snapshot", "list", nil},
	{"sys_btrfs_snapshot", "diff", args{"base_id": pointID}},
	{"sys_btrfs_snapshot", "diff", args{"base_id": pointID, "target_id": pointID}},
	{"sys_btrfs_snapshot", "rollback", args{"snapshot_id": pointID}},
	{"sys_kde_control", "display_set", args{"output": "eDP-1", "mode": "1920x1080@60", "scale": "1.25", "hdr": "false", "vrr": "automatic"}},
	{"sys_kde_control", "audio_route", args{"node_id": "52"}},
	{"sys_kde_control", "power_profile", args{"profile": "power-saver"}},
	{"sys_kde_control", "theme_apply", args{"scheme": "BreezeDark"}},
	{"sys_kde_control", "kwin_tile", args{"layout": "columns"}},
	{"sys_gpu_model_orchestrator", "gpu_telemetry", nil},
	{"sys_network_security", "audit", nil},
	{"sys_network_security", "firewall_add_port", args{"port": "8080/tcp"}},
	{"sys_network_security", "sandbox_run", args{"work_dir": "/home/deniz/proje", "command": "make test", "allow_net": "true"}},
}

func TestMemoRequestsAreUnderstood(t *testing.T) {
	covered := map[string]bool{}
	for _, m := range memoRequests {
		// The assistant's older and newer versions write the same thing differently.
		repeated := args{"action": m.action}
		for k, v := range m.args {
			repeated[k] = v
		}
		for _, req := range []api.Request{
			{Tool: m.tool, Action: m.action, Args: m.args, Reason: "wifi sürekli kopuyor, bak bakalım"},
			{Tool: m.tool, Action: m.action, Args: repeated, Approved: true},
		} {
			d, a, err := Resolve(req, false)
			if err != nil {
				t.Errorf("%s %v: %v", m.action, req.Args, err)
				continue
			}
			covered[d.Tool+"."+d.Name] = true
			for name := range a {
				if name == "action" {
					t.Errorf("%s: an argument is left over: %v", m.action, a)
				}
			}
		}
		if !words.Known(m.tool, m.action) {
			t.Errorf("there are no words for %s %s", m.tool, m.action)
		}
		if !words.Performed(m.tool) {
			t.Errorf("%s is not known as one of ours", m.tool)
		}
	}
	for _, d := range All() {
		if !d.Internal && !covered[d.Tool+"."+d.Name] {
			t.Errorf("%s.%s is missing here", d.Tool, d.Name)
		}
	}
}

// The tool descriptions of the assistant, if its source is next to this one: they
// must not know an action or an argument that this service does not.
func TestMemoSourceAgrees(t *testing.T) {
	source := os.Getenv("MEMO_SOURCE")
	if source == "" {
		source = "../../../memo"
	}
	raw, err := os.ReadFile(source + "/internal/agent/tools_os.go")
	if err != nil {
		t.Skip("the source of the assistant is not here")
	}
	for block := range strings.SplitSeq(string(raw), "\n") {
		_, schema, ok := strings.Cut(block, "`{\"type\":\"object\"")
		if !ok {
			continue
		}
		var s struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		}
		schema = `{"type":"object"` + schema[:strings.Index(schema, "`")]
		if err := json.Unmarshal([]byte(schema), &s); err != nil {
			t.Fatal(err)
		}
		actions := s.Properties["action"].Enum
		tool := ""
		for _, d := range All() {
			if len(actions) > 0 && d.Name == actions[0] {
				tool = d.Tool
			}
		}
		for _, action := range actions {
			if d := byName[tool+"."+action]; d == nil || d.Internal {
				t.Errorf("%s: the assistant offers %q, which is unknown here", tool, action)
			}
		}
		for name := range s.Properties {
			if name != "action" && !contains(knownArgs(tool), name) {
				t.Errorf("%s: the assistant offers the argument %q, which is unknown here", tool, name)
			}
		}
	}
}

// What an attacker would try with names and values.
func TestBadRequests(t *testing.T) {
	long := strings.Repeat("a", 5000)
	cases := []struct {
		tool, action string
		args         args
	}{
		{"", "", nil},
		{"sys_shell", "run", args{"command": "id"}},
		{"sys_systemd_manage", "mask", args{"unit": "x"}},
		{"sys_systemd_manage", "edit", args{"unit": "x"}},
		{"sys_systemd_manage", "restart", nil},
		{"sys_systemd_manage", "restart", args{"unit": " "}},
		{"sys_systemd_manage", "enable", args{"unit": "/tmp/evil.service"}},
		{"sys_systemd_manage", "enable", args{"unit": "../../../tmp/evil.service"}},
		{"sys_systemd_manage", "enable", args{"unit": "..service"}},
		{"sys_systemd_manage", "restart", args{"unit": ".service"}},
		{"sys_systemd_manage", "restart", args{"unit": "--force"}},
		{"sys_systemd_manage", "restart", args{"unit": "a.service b.service"}},
		{"sys_systemd_manage", "restart", args{"unit": "a.service\nb.service"}},
		{"sys_systemd_manage", "restart", args{"unit": "a;reboot"}},
		{"sys_systemd_manage", "restart", args{"unit": "$(reboot)"}},
		{"sys_systemd_manage", "stop", args{"unit": "*"}},
		{"sys_systemd_manage", "stop", args{"unit": "sys?emd-logind"}},
		{"sys_systemd_manage", "start", args{"unit": `foo@..\x2f..\x2ftmp.service`}},
		{"sys_systemd_manage", "start", args{"unit": "reboot.target"}},
		{"sys_systemd_manage", "stop", args{"unit": "user.slice"}},
		{"sys_systemd_manage", "stop", args{"unit": "session-2.scope"}},
		{"sys_systemd_manage", "stop", args{"unit": "var.mount"}},
		{"sys_systemd_manage", "restart", args{"unit": "blueto\u200both"}},
		{"sys_systemd_manage", "restart", args{"unit": "bluetooth", "force": "true"}},
		{"sys_systemd_manage", "restart", args{"unit": "bluetooth", "action": "stop"}},
		{"sys_systemd_manage", "logs", args{"unit": "x", "lines": "-1"}},
		{"sys_systemd_manage", "restart", args{"unit": long}},
		{"sys_package_env", "flatpak_install", args{"app_id": "firefox"}},
		{"sys_package_env", "flatpak_install", args{"app_id": "--from=https://evil.example/x.flatpakref"}},
		{"sys_package_env", "flatpak_install", args{"app_id": "https://evil.example/x.flatpakref"}},
		{"sys_package_env", "flatpak_install", args{"app_id": "org.mozilla.firefox//beta"}},
		{"sys_package_env", "flatpak_install", args{"app_id": "org.mozilla.firefox org.evil.App"}},
		{"sys_package_env", "flatpak_install", args{"app_id": "../../etc/passwd.a.b"}},
		{"sys_package_env", "distrobox_create", args{"name": "--root", "template": "go"}},
		{"sys_package_env", "distrobox_create", args{"name": "a b", "template": "go"}},
		{"sys_package_env", "distrobox_create", args{"name": "a", "template": "../go"}},
		{"sys_package_env", "distrobox_exec", args{"name": "a", "command": "a\x00b"}},
		{"sys_package_env", "distrobox_exec", args{"name": "a", "command": long}},
		{"sys_package_env", "bootc_undo_upgrade", args{"digest": "sha256:" + strings.Repeat("a", 64)}},
		{"sys_package_env", "distrobox_remove", args{"name": "a"}},
		{"sys_btrfs_snapshot", "rollback", args{"snapshot_id": "../../../etc"}},
		{"sys_btrfs_snapshot", "rollback", nil},
		{"sys_btrfs_snapshot", "delete", args{"snapshot_id": pointID}},
		{"sys_btrfs_snapshot", "create", args{"label": "a\nb"}},
		{"sys_kde_control", "display_set", args{"output": "DP-1.disable", "scale": "1"}},
		{"sys_kde_control", "display_set", args{"output": "DP-1"}},
		{"sys_kde_control", "display_set", args{"mode": "0x0"}},
		{"sys_kde_control", "display_set", args{"scale": "NaN"}},
		{"sys_kde_control", "display_set", args{"scale": "0.01"}},
		{"sys_kde_control", "power_profile", args{"profile": "turbo"}},
		{"sys_kde_control", "theme_apply", args{"scheme": "/etc/shadow"}},
		{"sys_kde_control", "theme_apply", args{"scheme": "--help"}},
		{"sys_kde_control", "kwin_tile", args{"layout": "../../tmp/evil"}},
		{"sys_network_security", "firewall_add_port", args{"port": "0/tcp"}},
		{"sys_network_security", "firewall_add_port", args{"port": "70000/tcp"}},
		{"sys_network_security", "firewall_add_port", args{"port": "9000-8000/tcp"}},
		{"sys_network_security", "firewall_add_port", args{"port": "80/sctp"}},
		{"sys_network_security", "firewall_remove_port", args{"port": "80/tcp", "zone": "public"}},
		{"sys_network_security", "sandbox_run", args{"command": "ls", "work_dir": "../../etc"}},
		{"hale", "mode", args{"mode": "autonomous"}},
	}
	for _, c := range cases {
		if _, a, err := Resolve(api.Request{Tool: c.tool, Action: c.action, Args: c.args}, false); !errors.Is(err, ErrBadRequest) {
			t.Errorf("%s %v was understood as %v (%v)", c.action, c.args, a, err)
		}
	}
	if _, _, err := Resolve(api.Request{Tool: "sys_btrfs_snapshot", Action: "create", TargetSubvol: "home", Args: args{"target_subvol": "system"}}, false); err == nil {
		t.Error("contradicting places were accepted")
	}
}

// The same wish always looks the same, however it is written.
func TestOneWayToWriteIt(t *testing.T) {
	cases := []struct {
		tool, action, name, in, want string
	}{
		{"sys_systemd_manage", "restart", "unit", " bluetooth ", "bluetooth.service"},
		{"sys_systemd_manage", "status", "unit", "fstrim.timer", "fstrim.timer"},
		{"sys_systemd_manage", "status", "unit", "dbus-org.freedesktop.login1", "dbus-org.freedesktop.login1.service"},
		{"sys_systemd_manage", "logs", "lines", "100000", "500"},
		{"sys_network_security", "firewall_add_port", "port", "8080", "8080/tcp"},
		{"sys_network_security", "firewall_add_port", "port", "8080-8080/UDP", "8080/udp"},
		{"sys_kde_control", "display_set", "mode", "1920 x 1080 @ 60 Hz", "1920x1080@60"},
		{"sys_kde_control", "display_set", "mode", "1920×1080", "1920x1080"},
		{"sys_kde_control", "display_set", "scale", "%125", "1.25"},
		{"sys_kde_control", "display_set", "scale", "125 %", "1.25"},
		{"sys_kde_control", "display_set", "scale", "1,5", "1.5"},
		{"sys_kde_control", "display_set", "hdr", "On", "true"},
		{"sys_kde_control", "kwin_tile", "layout", "Side_By_Side", "columns"},
		{"sys_btrfs_snapshot", "rollback", "snapshot_id", strings.ToLower(pointID), pointID},
	}
	for _, c := range cases {
		a := args{c.name: c.in}
		if c.action == "logs" {
			a["unit"] = "x"
		}
		_, got, err := Resolve(api.Request{Tool: c.tool, Action: c.action, Args: a}, false)
		if got[c.name] != c.want || err != nil {
			t.Errorf("%s=%q became %q (%v), want %q", c.name, c.in, got[c.name], err, c.want)
		}
	}
}
