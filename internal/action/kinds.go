package action

import (
	"slices"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

// kind is a group of actions a person thinks of as one thing.
type kind struct {
	title   text.T
	actions []string
}

// kinds has every action that can be asked for, in the order to show them.
var kinds = []kind{
	{text.New("Bakmak ve okumak", "Looking and reading"), []string{toolServices + ".status", toolServices + ".logs", toolSnapshots + ".list", toolSnapshots + ".diff",
		toolPackages + ".bootc_status", toolPackages + ".bootc_check", toolGraphics + ".gpu_telemetry", toolNetwork + ".audit",
		toolDesktop + ".design_show", toolDesktop + ".design_palette", toolDesktop + ".design_widget_show"}},
	{text.New("Uygulama kurmak ve kaldırmak", "Installing and removing apps"), []string{toolPackages + ".flatpak_install", toolPackages + ".flatpak_remove"}},
	{text.New("Ses, ekran, görünüm, güç", "Sound, display, looks, power"), []string{toolDesktop + ".display_set", toolDesktop + ".audio_route", toolDesktop + ".power_profile",
		toolDesktop + ".theme_apply", toolDesktop + ".kwin_tile",
		toolDesktop + ".design_apply", toolDesktop + ".design_undo", toolDesktop + ".design_reset",
		toolDesktop + ".design_widget_put", toolDesktop + ".design_widget_remove", toolDesktop + ".design_widget_revoke"}},
	{text.New("Masaüstündeki parçalara izin vermek", "Giving permissions to widgets"), []string{toolDesktop + ".design_widget_allow"}},
	{text.New("Ayrı bir ortamda komut çalıştırmak", "Running commands in a separate place"), []string{toolPackages + ".distrobox_create", toolPackages + ".distrobox_exec", toolNetwork + ".sandbox_run"}},
	{text.New("Dosyaların için geri dönüş noktası almak", "Making a restore point of your files"), []string{toolSnapshots + ".create"}},
	{text.New("Hizmetler", "Services"), []string{toolServices + ".start", toolServices + ".stop", toolServices + ".restart", toolServices + ".enable", toolServices + ".disable"}},
	{text.New("Güvenlik duvarı", "Firewall"), []string{toolNetwork + ".firewall_add_port"}},
	{text.New("Sistemin sürümü", "The version of the system"), []string{toolPackages + ".bootc_upgrade", toolPackages + ".bootc_rollback"}},
	{text.New("Geri alınamayan ya da korunan işler", "What cannot be undone or is protected"), []string{toolSnapshots + ".rollback", toolSnapshots + ".delete"}},
}

// Verdict is what happens to an action in a mode, whatever its plan says later.
// admin tells whether whoever asks administers the computer.
func (d *Def) Verdict(p *policy.Policy, mode policy.Mode, admin bool) policy.Verdict {
	tier := d.TierOf(p, &Plan{})
	if d.ForAdmins(&Plan{}, tier) && !admin {
		return policy.Refuse
	}
	verdict := policy.Decide(mode, tier)
	if d.Asks && verdict == policy.Run {
		return policy.Hold
	}
	return verdict
}

// ForAdmins reports whether only people who administer the computer may do it.
func (d *Def) ForAdmins(plan *Plan, tier policy.Tier) bool {
	return d.Admin || plan.Admin || tier == policy.System || tier == policy.Critical
}

// Rules is what the policy comes to for somebody, the strictest of each kind.
func Rules(p *policy.Policy, admin bool) api.Rules {
	rules := api.Rules{Updates: p.Updates, Kinds: make([]api.Kind, len(kinds))}
	for i, k := range kinds {
		strictest := func(mode policy.Mode) string {
			verdicts := make([]policy.Verdict, len(k.actions))
			for n, name := range k.actions {
				verdicts[n] = byName[name].Verdict(p, mode, admin)
			}
			return slices.Max(verdicts).String()
		}
		rules.Kinds[i] = api.Kind{Title: k.title, Locked: strictest(policy.Locked), Hybrid: strictest(policy.Hybrid), Autonomous: strictest(policy.Autonomous)}
	}
	return rules
}
