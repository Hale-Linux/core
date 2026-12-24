package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const shipped = "../../data/share/policy.json"

func load(t *testing.T, local string) (*Policy, error) {
	t.Helper()
	name := filepath.Join(t.TempDir(), "etc", "policy.json")
	if local != "" {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(local), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, problem, err := Load(shipped, name)
	if err != nil {
		t.Fatal(err)
	}
	return p, problem
}

// The table of CONTRACTS.md, 3.2.
func TestDecide(t *testing.T) {
	want := map[Tier][3]Verdict{ // locked, hybrid, autonomous
		Read:     {Run, Run, Run},
		Session:  {Hold, Run, Run},
		System:   {Refuse, Hold, Run},
		Critical: {Refuse, Password, Password},
		"typo":   {Refuse, Refuse, Refuse},
	}
	for tier, row := range want {
		for i, mode := range []Mode{Locked, Hybrid, Autonomous} {
			if got := Decide(mode, tier); got != row[i] {
				t.Errorf("Decide(%s, %s) = %d, want %d", mode, tier, got, row[i])
			}
		}
		if got := Decide("typo", tier); tier != Read && tier != Session && got == Run {
			t.Errorf("an unknown mode must not run %s", tier)
		}
	}
}

func TestShippedPolicyProtects(t *testing.T) {
	p, problem := load(t, "")
	if problem != nil {
		t.Fatal(problem)
	}
	if p.Mode() != Hybrid {
		t.Errorf("the default mode must be hybrid, not %s", p.Mode())
	}
	cases := []struct {
		names    string
		verb     string
		refused  bool
		critical bool
	}{
		{"bluetooth.service", "restart", false, false},
		{"NetworkManager.service", "restart", false, false},
		{"NetworkManager.service", "stop", false, true},
		{"firewalld.service", "disable", false, true},
		{"haled.service", "stop", true, true},
		{"haled.socket", "disable", true, true},
		{"hale-guard.service", "restart", true, true},
		{"dbus-broker.service", "restart", true, true},
		{"polkit.service", "restart", false, true},
		{"polkit.service", "stop", true, true},
		{"greetd.service", "restart", false, true},
		{"greetd.service", "stop", true, true},
		{"systemd-logind.service", "stop", true, true},
		{"systemd-resolved.service", "restart", false, false},
		{"systemd-oomd.service", "restart", false, true},
		{"systemd-poweroff.service", "start", true, true},
		{"systemd-factory-reset-request.service", "start", true, true},
		{"debug-shell.service", "start", true, true},
		{"selinux-autorelabel.service", "start", true, true},
		{"selinux-autorelabel-mark.service", "enable", true, true},
		{"user@1000.service", "stop", true, true},
		{"sshd.service", "start", false, true},
		{"sshd.service", "stop", false, false},
		// An alias must not open a way around the list.
		{"innocent.service dbus-org.freedesktop.login1.service systemd-logind.service", "stop", true, true},
		{"display-manager.service", "stop", true, true},
	}
	for _, c := range cases {
		got := p.Protect(strings.Fields(c.names), c.verb)
		if got.Refused != c.refused || got.Critical != c.critical {
			t.Errorf("%s %s: got %+v, want refused %v critical %v", c.verb, c.names, got, c.refused, c.critical)
		}
		if got.Critical && got.Why.Empty() {
			t.Errorf("%s %s: no reason to show", c.verb, c.names)
		}
	}
	for _, r := range p.Protected {
		for _, v := range slices.Concat(r.Refuse, r.Critical) {
			if !slices.Contains([]string{"start", "stop", "restart", "enable", "disable"}, v) {
				t.Errorf("%v: %q is not a verb, the rule would never match", r.Units, v)
			}
		}
	}
}

func TestLocalChanges(t *testing.T) {
	p, problem := load(t, `{"mode": "autonomous", "tiers": {"sys_package_env.flatpak_install": "system", "hale.mode": "read"},
		"protected": [{"units": ["cups.*"], "refuse": ["stop"], "why": {"tr": "x", "en": "x"}}], "apps": {"remote": "fedora"}}`)
	if problem != nil {
		t.Fatal(problem)
	}
	if p.Mode() != Autonomous || p.Apps.Remote != "fedora" {
		t.Errorf("local values must win: %s %s", p.Mode(), p.Apps.Remote)
	}
	if p.TierOf("sys_package_env", "flatpak_install", Session) != System {
		t.Error("a tier can be raised")
	}
	if p.TierOf("hale", "mode", Critical) != Critical {
		t.Error("nothing critical can be lowered by a setting")
	}
	if !p.Protect([]string{"cups.service"}, "stop").Refused || !p.Protect([]string{"haled.service"}, "stop").Refused {
		t.Error("local rules must be added to the shipped ones")
	}
	if len(p.Boxes) < 3 {
		t.Error("what is not mentioned must stay")
	}
}

func TestDamagedLocalPolicyLocks(t *testing.T) {
	for _, content := range []string{"{", `{"mode": "root"}`, `{"tiers": {"a.b": "free"}}`, `{"protected": [{"units": ["["]}]}`} {
		p, problem := load(t, content)
		if problem == nil {
			t.Errorf("%s: the problem must be reported", content)
		}
		if p.Mode() != Locked {
			t.Errorf("%s: a damaged file must lead to the strictest mode, got %s", content, p.Mode())
		}
		if !p.Protect([]string{"haled.service"}, "stop").Refused {
			t.Errorf("%s: the shipped rules must stay", content)
		}
	}
}

func TestWritableLocalPolicyIsNotTrusted(t *testing.T) {
	name := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(name, []byte(`{"mode": "autonomous"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, 0o666); err != nil {
		t.Fatal(err)
	}
	p, problem, err := Load(shipped, name)
	if err != nil || problem == nil || p.Mode() != Locked {
		t.Fatalf("a file others can write must not be believed: %v %v", problem, err)
	}
}

func TestSetModeKeepsTheRest(t *testing.T) {
	p, _ := load(t, `{"mode": "hybrid", "future": {"a": 1}, "apps": {"remote": "x"}}`)
	if err := p.SetMode(Locked); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p.local)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["mode"] != "locked" || got["future"] == nil || got["apps"] == nil {
		t.Errorf("got %s", raw)
	}
	again, problem, err := Load(shipped, p.local)
	if err != nil || problem != nil || again.Mode() != Locked {
		t.Errorf("the mode must survive a restart: %v %v %v", again.Mode(), problem, err)
	}
	if err := p.SetMode("root"); err == nil || p.Mode() != Locked {
		t.Error("an unknown mode must not be accepted")
	}
	entries, _ := os.ReadDir(filepath.Dir(p.local))
	if len(entries) != 1 {
		t.Errorf("no temporary files may stay: %v", entries)
	}
}

// Without a place to write only what is stricter counts, and it is not given up.
func TestModeThatCannotBeSaved(t *testing.T) {
	etc := filepath.Join(t.TempDir(), "etc")
	name := filepath.Join(etc, "policy.json")
	p, problem, err := Load(shipped, name)
	if err != nil || problem != nil || p.Mode() != Hybrid {
		t.Fatal(p.Mode(), problem, err)
	}
	if err := os.WriteFile(etc, nil, 0o644); err != nil { // no folder can be made there
		t.Fatal(err)
	}
	if err := p.SetMode(Autonomous); err == nil || p.Mode() != Hybrid || p.Unsaved() {
		t.Errorf("milder: %v, %v, unsaved %t", p.Mode(), err, p.Unsaved())
	}
	if err := p.SetMode(Locked); err == nil || p.Mode() != Locked || !p.Unsaved() {
		t.Errorf("stricter: %v, %v, unsaved %t", p.Mode(), err, p.Unsaved())
	}
	if err := p.SetMode(Hybrid); err == nil || p.Mode() != Locked || !p.Unsaved() || p.Save() == nil {
		t.Errorf("back again: %v, %v, unsaved %t", p.Mode(), err, p.Unsaved())
	}
	if err := os.Remove(etc); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(); err != nil || p.Unsaved() {
		t.Errorf("there is a place now: %v", err)
	}
	if again, problem, err := Load(shipped, name); err != nil || problem != nil || again.Mode() != Locked {
		t.Errorf("after a restart: %v, %v, %v", again.Mode(), problem, err)
	}
}

func TestRaises(t *testing.T) {
	if !Locked.Raises(Hybrid) || !Hybrid.Raises(Autonomous) || Autonomous.Raises(Hybrid) || Hybrid.Raises(Hybrid) {
		t.Error("wrong order of modes")
	}
}
