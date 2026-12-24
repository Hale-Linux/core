// Package memotest has everything the assistant can ask of haled, for tests.
package memotest

import "github.com/Hale-Linux/core/internal/api"

// PointID is the id of a restore point that does not have to exist.
const PointID = "01KCXNYEZ0000000000000000A"

type args = map[string]string

// Requests has the assistant's tools with all their actions and arguments, as its
// tool descriptions have them. Every value is one a model would really write.
var Requests = []api.Request{
	{Tool: "sys_systemd_manage", Action: "status", Args: args{"unit": "NetworkManager.service"}},
	{Tool: "sys_systemd_manage", Action: "logs", Args: args{"unit": "NetworkManager.service", "lines": "50"}},
	{Tool: "sys_systemd_manage", Action: "start", Args: args{"unit": "cups"}},
	{Tool: "sys_systemd_manage", Action: "stop", Args: args{"unit": "cups.service"}},
	{Tool: "sys_systemd_manage", Action: "restart", Args: args{"unit": "bluetooth.service", "lines": "50"}},
	{Tool: "sys_systemd_manage", Action: "enable", Args: args{"unit": "fstrim.timer"}},
	{Tool: "sys_systemd_manage", Action: "disable", Args: args{"unit": "cups.socket"}},
	{Tool: "sys_package_env", Action: "flatpak_install", Args: args{"app_id": "org.mozilla.firefox"}},
	{Tool: "sys_package_env", Action: "flatpak_remove", Args: args{"app_id": "com.github.tchx84.Flatseal"}},
	{Tool: "sys_package_env", Action: "distrobox_create", Args: args{"name": "korteks-go", "template": "go"}},
	{Tool: "sys_package_env", Action: "distrobox_create", Args: args{"name": "korteks-python-ai", "template": "python-ai", "command": ""}},
	{Tool: "sys_package_env", Action: "distrobox_exec", Args: args{"name": "korteks-go", "command": "cd ~/proje && go test ./... | tail -5"}},
	{Tool: "sys_package_env", Action: "bootc_status"},
	{Tool: "sys_package_env", Action: "bootc_check"},
	{Tool: "sys_package_env", Action: "bootc_upgrade"},
	{Tool: "sys_package_env", Action: "bootc_rollback"},
	{Tool: "sys_btrfs_snapshot", Action: "create", Args: args{"label": "Tema değişikliğinden önce"}},
	{Tool: "sys_btrfs_snapshot", Action: "list"},
	{Tool: "sys_btrfs_snapshot", Action: "diff", Args: args{"base_id": PointID}},
	{Tool: "sys_btrfs_snapshot", Action: "diff", Args: args{"base_id": PointID, "target_id": PointID}},
	{Tool: "sys_btrfs_snapshot", Action: "rollback", Args: args{"snapshot_id": PointID}},
	{Tool: "sys_kde_control", Action: "display_set", Args: args{"output": "eDP-1", "mode": "1920x1080@60", "scale": "1.25", "hdr": "false", "vrr": "automatic"}},
	{Tool: "sys_kde_control", Action: "audio_route", Args: args{"node_id": "52"}},
	{Tool: "sys_kde_control", Action: "power_profile", Args: args{"profile": "power-saver"}},
	{Tool: "sys_kde_control", Action: "theme_apply", Args: args{"scheme": "BreezeDark"}},
	{Tool: "sys_kde_control", Action: "kwin_tile", Args: args{"layout": "columns"}},
	{Tool: "sys_kde_control", Action: "design_show"},
	{Tool: "sys_kde_control", Action: "design_palette", Args: args{"file": "/run/user/1000/memo/picture.png"}},
	{Tool: "sys_kde_control", Action: "design_apply", Args: args{"design": `{"colors":{"night":{"accent":"#C9A06B"}},"strip":{"position":"top"}}`}},
	{Tool: "sys_kde_control", Action: "design_undo"},
	{Tool: "sys_kde_control", Action: "design_reset", Args: args{"fields": "strip colors.night"}},
	{Tool: "sys_kde_control", Action: "design_reset", Args: args{"confirmed": "yes"}},
	{Tool: "sys_kde_control", Action: "design_widget_show", Args: args{"name": "saat"}},
	{Tool: "sys_kde_control", Action: "design_widget_put", Args: args{"name": "saat", "files": `{"main.qml":"Text { text: \"12.00\" }","widget.json":"{\"title\":\"Saat\"}"}`, "place": `{"anchor":"top-right"}`}},
	{Tool: "sys_kde_control", Action: "design_widget_allow", Args: args{"name": "saat"}},
	{Tool: "sys_kde_control", Action: "design_widget_revoke", Args: args{"name": "saat"}},
	{Tool: "sys_kde_control", Action: "design_widget_remove", Args: args{"name": "saat"}},
	{Tool: "sys_gpu_model_orchestrator", Action: "gpu_telemetry"},
	{Tool: "sys_network_security", Action: "audit"},
	{Tool: "sys_network_security", Action: "firewall_add_port", Args: args{"port": "8080/tcp"}},
	{Tool: "sys_network_security", Action: "sandbox_run", Args: args{"work_dir": "/home/deniz/proje", "command": "make test", "allow_net": "true"}},
}
