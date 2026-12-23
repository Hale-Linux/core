package words

import (
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/text"
)

// Every sentence must exist in both languages and follow the rules of the
// brand: no exclamation marks, no "please", no names of internal parts.
func TestPhrasesFollowTheRules(t *testing.T) {
	check := func(where string, s text.T) {
		t.Helper()
		if s.TR == "" || s.EN == "" {
			t.Errorf("%s: missing a language: %+v", where, s)
		}
		for _, bad := range []string{"!", "lütfen", "Lütfen", "please", "Please", "haled", "sys_", "Memo", "_"} {
			if strings.Contains(s.TR, bad) || strings.Contains(s.EN, bad) {
				t.Errorf("%s: %q must not appear in %+v", where, bad, s)
			}
		}
		// The step column of the command field holds about 30 characters.
		if n := len([]rune(s.TR)); n > 32 {
			t.Errorf("%s: %q is too long (%d)", where, s.TR, n)
		}
		if n := len([]rune(s.EN)); n > 32 {
			t.Errorf("%s: %q is too long (%d)", where, s.EN, n)
		}
	}
	for name, ph := range system {
		check(name, ph.Doing)
		check(name, ph.Did)
	}
	for name, ph := range own {
		check(name, ph.Doing)
		check(name, ph.Did)
	}
	check("general", general.Doing)
	check("general", general.Did)
	for _, s := range []string{"idle", "working", "waiting", "failed", "off"} {
		check(s, State(s))
	}
}

func TestForNeverShowsAToolName(t *testing.T) {
	if got := For("sys_systemd_manage", "logs").Doing.TR; got != "Kayıtları okuyor" {
		t.Errorf("got %q", got)
	}
	if got := For("some_new_tool", "").Doing; strings.Contains(got.TR+got.EN, "some") {
		t.Errorf("a tool name leaked: %+v", got)
	}
	if got := For("sys_systemd_manage", "explode").Doing; strings.Contains(got.TR+got.EN, "explode") {
		t.Errorf("an action name leaked: %+v", got)
	}
}

func TestService(t *testing.T) {
	cases := map[string]string{
		"bluetooth.service":        "Bluetooth",
		"NetworkManager.service":   "Ağ bağlantısı",
		"foo-bar.service":          "foo-bar",
		"syncthing@deniz.service":  "Syncthing",
		"evil\u202eecivres.socket": "evilecivres",
	}
	for in, want := range cases {
		if got := Service(in).TR; got != want {
			t.Errorf("Service(%q) = %q, want %q", in, got, want)
		}
	}
}
