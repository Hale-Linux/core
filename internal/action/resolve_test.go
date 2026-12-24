package action

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/memotest"
	"github.com/Hale-Linux/core/internal/words"
)

// notMemo has what people can ask for and the assistant has no tool for.
var notMemo = []api.Request{{Tool: "sys_btrfs_snapshot", Action: "delete", Args: args{"snapshot_id": pointID}}}

func TestMemoRequestsAreUnderstood(t *testing.T) {
	covered := map[string]bool{}
	for _, m := range slices.Concat(memotest.Requests, notMemo) {
		// The assistant's older and newer versions write the same thing differently.
		repeated := args{"action": m.Action}
		for k, v := range m.Args {
			repeated[k] = v
		}
		for _, req := range []api.Request{
			{Tool: m.Tool, Action: m.Action, Args: m.Args, Reason: "wifi sürekli kopuyor, bak bakalım"},
			{Tool: m.Tool, Action: m.Action, Args: repeated, Approved: true},
		} {
			d, a, err := Resolve(req, false)
			if err != nil {
				t.Errorf("%s %v: %v", m.Action, req.Args, err)
				continue
			}
			covered[d.Tool+"."+d.Name] = true
			for name := range a {
				if name == "action" {
					t.Errorf("%s: an argument is left over: %v", m.Action, a)
				}
			}
		}
		if !words.Known(m.Tool, m.Action) {
			t.Errorf("there are no words for %s %s", m.Tool, m.Action)
		}
		if !words.Performed(m.Tool) {
			t.Errorf("%s is not known as one of ours", m.Tool)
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
		t.Skip("the source of Memo is not here")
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
			if tool == toolDesktop && (action == "design_help" || action == "design_widget_help") {
				continue // the assistant answers these itself
			}
			if d := byName[tool+"."+action]; d == nil || d.Internal {
				t.Errorf("%s: the assistant offers %q, which is unknown here", tool, action)
			}
		}
		for name := range s.Properties {
			if tool == toolDesktop && name == "picture" {
				continue // it becomes "file" before it gets here
			}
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
		{"sys_btrfs_snapshot", "undo_rollback", args{"snapshot_id": pointID}},
		{"sys_btrfs_snapshot", "delete", args{"snapshot_id": "../" + pointID}},
		{"sys_btrfs_snapshot", "create", args{"label": "a\nb"}},
		{"sys_kde_control", "display_set", args{"output": "DP-1.disable", "scale": "1"}},
		{"sys_kde_control", "display_set", args{"output": "DP-1"}},
		{"sys_kde_control", "display_set", args{"mode": "0x0"}},
		{"sys_kde_control", "display_set", args{"scale": "NaN"}},
		{"sys_kde_control", "display_set", args{"scale": "0.01"}},
		{"sys_kde_control", "power_profile", args{"profile": "turbo"}},
		{"sys_kde_control", "theme_apply", args{"scheme": "/etc/shadow"}},
		{"sys_kde_control", "design_apply", nil},
		{"sys_kde_control", "design_apply", args{"design": "[]"}},
		{"sys_kde_control", "design_apply", args{"design": "{}"}},
		{"sys_kde_control", "design_apply", args{"design": `{"strip":`}},
		{"sys_kde_control", "design_apply", args{"design": "{\"a\":\"\xff\"}"}},
		{"sys_kde_control", "design_apply", args{"design": `{"name":"` + strings.Repeat("a", maxDesign) + `"}`}},
		{"sys_kde_control", "design_undo", args{"id": "--help"}},
		{"sys_kde_control", "design_undo", args{"id": "../x"}},
		{"sys_kde_control", "design_reset", args{"fields": "--all"}},
		{"sys_kde_control", "design_reset", args{"fields": "strip;id"}},
		{"sys_kde_control", "design_reset", args{"fields": ","}},
		{"sys_kde_control", "design_reset", args{"confirmed": "maybe"}},
		{"sys_kde_control", "design_palette", nil},
		{"sys_kde_control", "design_palette", args{"file": "a.png"}},
		{"sys_kde_control", "design_palette", args{"file": "/a\x00b"}},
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
