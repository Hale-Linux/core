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

func TestQuestion(t *testing.T) {
	for name, w := range questions {
		if w.title.TR == "" || w.title.EN == "" || strings.ContainsAny(w.title.TR+w.title.EN, "!_") || len([]rune(w.title.TR)) > 64 {
			t.Errorf("%s: %+v", name, w.title)
		}
	}
	const missing = "Ayrıntısı Memo’nun penceresinde."
	for _, c := range []struct{ tool, action, args, title, about string }{
		{"browser_click", "", `{"ref":"e7"}`, "Memo sayfada bir yere tıklamak istiyor", ""},
		{"run_command", "", `{"command":"ls -la ~/Belgeler","cwd":"/home/deniz"}`, "Memo bir komut çalıştırmak istiyor", "ls -la ~/Belgeler\n/home/deniz"},
		{"sys_package_env", "distrobox_exec", `{"action":"distrobox_exec","name":"dev","command":"make"}`, "Memo ayrı bir ortamda komut çalıştırmak istiyor", "make"},
		{"mail_send", "", `{"account_id":"7","to":["ada@example.org","can@example.org"],"subject":"Toplantı","body":"Yarın 10'da."}`, "Memo bir posta göndermek istiyor", "ada@example.org, can@example.org\nToplantı\nYarın 10'da."},
		{"whatsapp_send", "", `{"jid":"905321234567@s.whatsapp.net","text":"Geliyorum"}`, "Memo bir mesaj göndermek istiyor", "905321234567\nGeliyorum"},
		{"configure_provider", "", `{"name":"openai","api_key":"sk-secret","model":"m"}`, "Memo kullandığı modeli değiştirmek istiyor", "openai\nm"},
		{"run_command", "", `{"command":"echo a\u202eb\u0000"}`, "Memo bir komut çalıştırmak istiyor", `echo a\u202eb\u0000`},
		{"new_tool", "", `{"token":"secret"}`, "Memo bir adım için iznini istiyor", missing},
		{"run_command", "", `nonsense`, "Memo bir komut çalıştırmak istiyor", missing},
		{"run_command", "", `{"command":7,"cwd":"/"}`, "Memo bir komut çalıştırmak istiyor", missing},
		{"run_command", "", ``, "Memo bir komut çalıştırmak istiyor", missing},
	} {
		if title, about, clear := Question(c.tool, c.action, c.args); title.TR != c.title || about.TR != c.about || clear != (c.about != missing) {
			t.Errorf("%s %s: %q, %q, %v", c.tool, c.args, title.TR, about.TR, clear)
		}
	}
	if _, about, clear := Question("run_command", "", `{"command":"`+strings.Repeat("x", 5000)+`"}`); !strings.HasSuffix(about.TR, "… (+4400)") || clear {
		t.Errorf("a long command: %v, it ends with %q", clear, about.TR[len(about.TR)-20:])
	}
}
