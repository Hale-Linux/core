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

// A step names the thing it is about when people know it by a name.
func TestStep(t *testing.T) {
	for _, c := range [][4]string{
		{"restart", `{"action":"restart","unit":"bluetooth.service"}`, "Bluetooth’u yeniden başlatıyor", "Restarting Bluetooth"},
		{"restart", `{"unit":"NetworkManager"}`, "Ağ bağlantısını yeniden başlatıyor", "Restarting network connection"},
		{"stop", `{"unit":"cups"}`, "Yazdırmayı durduruyor", "Stopping printing"},
		{"start", `{"unit":"sshd"}`, "Uzaktan erişimi (SSH) başlatıyor", "Starting remote access (SSH)"},
		{"enable", `{"unit":"plasma-plasmashell"}`, "Masaüstünü açılışa ekliyor", "Turning on desktop"},
		{"disable", `{"unit":"packagekit"}`, "Yazılım yöneticisini açılıştan çıkarıyor", "Turning off software manager"},
		{"restart", `{"unit":"flatpak-system-helper"}`, "Uygulama kurucuyu yeniden başlatıyor", "Restarting app installer"},
		{"restart", `{"unit":"hale-guard"}`, "Hale korumasını yeniden başlatıyor", "Restarting Hale protection"},
		{"restart", `{"unit":"iwd"}`, "Wi-Fi’yi yeniden başlatıyor", "Restarting Wi-Fi"},
		{"restart", `{"unit":"docker"}`, "Docker’ı yeniden başlatıyor", "Restarting Docker"},
		{"restart", `{"unit":"memo"}`, "Memo’yu yeniden başlatıyor", "Restarting Memo"},
		// what nobody has a name for, and what is broken
		{"restart", `{"unit":"foo-%s.service"}`, "Hizmeti yeniden başlatıyor", "Restarting a service"},
		{"restart", `{"unit":7}`, "Hizmeti yeniden başlatıyor", "Restarting a service"},
		{"restart", ``, "Hizmeti yeniden başlatıyor", "Restarting a service"},
		{"logs", `{"unit":"bluetooth"}`, "Kayıtları okuyor", "Reading the logs"},
	} {
		if got := Step("sys_systemd_manage", c[0], c[1]).Doing; got != text.New(c[2], c[3]) {
			t.Errorf("%s %s: got %+v", c[0], c[1], got)
		}
	}
	if got := Step("web_search", "restart", `{"unit":"bluetooth"}`).Did.TR; got != "Web’de aradı" {
		t.Errorf("got %q", got)
	}
	for unit, name := range services {
		if name.TR != name.EN && strings.HasSuffix(accusative(name), "’") {
			t.Errorf("%s: %q", unit, accusative(name))
		}
	}
}

func TestCanUndo(t *testing.T) {
	for _, c := range []struct {
		possible bool
		answer   text.T
		want     string
	}{
		{true, text.New("Evet, yeniden kurulur.", "Yes."), "Sonradan geri alınabilir."},
		{false, text.New("Hayır, geri alınamaz.", "No."), "Geri alınamaz."},
		{false, NoUndoNeeded, ""},
		{false, text.T{}, ""},
	} {
		if got := CanUndo(c.possible, c.answer).TR; got != c.want {
			t.Errorf("%v %q: got %q", c.possible, c.answer.TR, got)
		}
	}
}
