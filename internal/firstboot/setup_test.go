package firstboot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/journal"
)

func TestFirstStart(t *testing.T) {
	c := newPC(t, plan)
	if err, _ := c.start(); err != nil {
		t.Fatal(err, c.log.String())
	}
	for name, want := range map[string]string{
		"etc/hostname":                        "mutfak\n",
		"etc/locale.conf":                     "LANG=tr_TR.UTF-8\n",
		"etc/vconsole.conf":                   "KEYMAP=tr-f\nFONT=eurlatgr\nXKBLAYOUT=tr\nXKBMODEL=pc105\nXKBVARIANT=f\n",
		"etc/hale/xdg/knighttimerc":           "[General]\nSource=Location\n\n[Location]\nAutomatic=false\nLatitude=41.0167\nLongitude=28.9667\n",
		AppsFile:                              `{"apps":["org.mozilla.firefox","org.gimp.GIMP"]}` + "\n",
		"var/home/deniz/.bashrc":              "# hi\n",
		"etc/plasmalogin.conf.d/50-hale.conf": "[Autologin]\nUser=deniz\nSession=plasma\nRelogin=false\n",
		"etc/greetd/config.toml": "[terminal]\nvt = 1\n\n[default_session]\ncommand = \"/usr/libexec/hale/hale-greeter\"\nuser = \"greetd\"\n\n" +
			"[initial_session]\ncommand = \"/usr/bin/env XDG_SESSION_TYPE=wayland XDG_SESSION_DESKTOP=KDE XDG_CURRENT_DESKTOP=KDE /usr/libexec/plasma-dbus-run-session-if-needed /usr/bin/startplasma-wayland\"\nuser = \"deniz\"\n",
		File: "",
	} {
		if got := c.get(name); got != want {
			t.Errorf("%s: %q\nwant %q", name, got, want)
		}
	}
	if to, err := os.Readlink(c.file("etc/localtime")); err != nil || to != "../usr/share/zoneinfo/Europe/Istanbul" {
		t.Errorf("localtime is %q, %v", to, err)
	}
	if !strings.Contains(c.get("etc/X11/xorg.conf.d/00-keyboard.conf"), `Option "XkbVariant" "f"`) || c.name != "mutfak" {
		t.Errorf("keyboard or name: %s, %q", c.get("etc/X11/xorg.conf.d/00-keyboard.conf"), c.name)
	}
	for _, want := range []string{
		"useradd --no-create-home --home-dir /var/home/deniz --shell /usr/bin/fish --groups wheel --comment Deniz Kaya deniz",
		"btrfs subvolume create /var/home/.deniz.new",
		"deniz$ cp --recursive --no-dereference /etc/skel/. /var/home/.deniz.new",
		"chpasswd --encrypted",
		"systemctl set-environment LANG=tr_TR.UTF-8",
		"deniz$ setup ",
		"plymouth display-message --text=Hesabın oluşturuluyor",
		"plymouth hide-message --text=Dosyalar düzenleniyor",
	} {
		if !slices.Contains(c.commands, want) {
			t.Errorf("%q was not run:\n%s", want, strings.Join(c.commands, "\n"))
		}
	}
	if c.inputs["chpasswd"] != "deniz:"+hash+"\n" || !strings.Contains(c.inputs["setup"], `"api_key":"`+key+`"`) || strings.Contains(c.inputs["setup"], hash) {
		t.Errorf("wrong input: %q", c.inputs)
	}
	if i := slices.IndexFunc(c.commands, func(s string) bool { return strings.HasPrefix(s, "restorecon -RF -T 0 /var /etc/hale ") }); i < 0 || !strings.Contains(c.commands[i], " /etc/localtime") || !strings.Contains(c.commands[i], " /etc/hostname") {
		t.Errorf("labels: %q", c.commands)
	}
	if !strings.HasPrefix(c.shadow("deniz"), hash) {
		t.Errorf("shadow: %q", c.get("etc/shadow"))
	}
	info, err := os.Stat(c.file("var/home/deniz"))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("home: %v, %v", info, err)
	}
	c.nothingLeaks()
	if got := c.story(); len(got) != 1 || got[0] != "Hale kuruldu" {
		t.Errorf("journal: %q", got)
	}
	// The next start has nothing to do.
	c.boot()
	if err, _ := c.start(); err != nil || len(c.commands) != 0 {
		t.Errorf("%v, %q", err, c.commands)
	}
}

func (c *pc) shadow(name string) string {
	for l := range strings.Lines(c.get("etc/shadow")) {
		if f := strings.Split(l, ":"); f[0] == name {
			return f[1]
		}
	}
	return ""
}

func (c *pc) story() []string {
	book, err := journal.Open(c.file(stateDir), journalMax)
	if err != nil {
		c.t.Fatal(err)
	}
	defer book.Close()
	var titles []string
	for _, r := range book.List(100, 0, func(journal.Record) bool { return true }) {
		titles = append(titles, r.Title.TR)
	}
	return titles
}

// nothingLeaks looks for the secrets in every file, in the log and in what others
// can see of a program.
func (c *pc) nothingLeaks() {
	c.t.Helper()
	_ = filepath.WalkDir(c.root, func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if strings.Contains(string(raw), key) || strings.Contains(string(raw), pass) || strings.Contains(string(raw), hash) && filepath.Base(name) != "shadow" {
			c.t.Errorf("a secret is in %s", name)
		}
		return nil
	})
	if seen := c.log.String() + strings.Join(c.commands, "\n"); strings.Contains(seen, hash) || strings.Contains(seen, key) || strings.Contains(seen, pass) {
		c.t.Error("a secret is in the log or on a command line")
	}
}

// tree is everything on the disk, for a comparison.
func (c *pc) tree() map[string]string {
	all := map[string]string{}
	_ = filepath.WalkDir(c.root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		content := info.Mode().String()
		switch {
		case d.Type().IsRegular():
			raw, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			content += " " + string(raw)
		case d.Type()&fs.ModeSymlink != 0:
			to, _ := os.Readlink(name)
			content += " " + to
		}
		all[strings.TrimPrefix(name, c.root)] = content
		return nil
	})
	// Ids and times are new every time.
	const story = "/var/lib/hale/journal.jsonl"
	all[story] = regexp.MustCompile(`"id":"[^"]*","time":\d+`).ReplaceAllString(all[story], "")
	return all
}

// The power goes out before every single change, once and twice in a row. The
// next start must end in the same place, and nothing may be left lying around.
func TestPowerCuts(t *testing.T) {
	whole := chosen(t)
	if err, _ := whole.start(); err != nil {
		t.Fatal(err)
	}
	want, steps := whole.tree(), whole.n
	if steps < 25 {
		t.Fatalf("only %d steps", steps)
	}
	for first := range steps {
		t.Run(strconv.Itoa(first), func(t *testing.T) { t.Parallel(); cutAt(t, first, want) })
	}
}

// chosen is a computer whose person chose everything there is.
func chosen(t *testing.T) *pc {
	c := newPC(t, with(`"look":"day",`, `"picture":"tutulma",`))
	c.put("usr/share/hale/avatars/tutulma.png", avatar(t, 64))
	return c
}

func cutAt(t *testing.T, first int, want map[string]string) {
	for _, second := range []int{-1, 0, 1, 3, 7} {
		c := chosen(t)
		c.cutAt = first
		if err, cut := c.start(); err != nil || !cut {
			t.Fatalf("step %d: %v, %v", first, err, cut)
		}
		if second >= 0 {
			c.cutAt = second
			c.boot()
			if err, _ := c.start(); err != nil {
				t.Fatalf("steps %d and %d: %v\n%s", first, second, err, c.log.String())
			}
		}
		c.cutAt = -1
		c.boot()
		if err, _ := c.start(); err != nil {
			t.Fatalf("steps %d and %d: %v\n%s", first, second, err, c.log.String())
		}
		got := c.tree()
		for name, content := range want {
			if !same(name, got[name], content) {
				t.Fatalf("steps %d and %d: %s is\n%q\nwant\n%q", first, second, name, got[name], content)
			}
		}
		for name := range got {
			if _, ok := want[name]; !ok {
				t.Errorf("steps %d and %d: %s was left behind", first, second, name)
			}
		}
		c.nothingLeaks()
	}
}

// same ignores the order of lines in the files of accounts.
func same(name, a, b string) bool {
	if strings.HasPrefix(name, "/etc/") && strings.Count(b, "\n") > 1 {
		sorted := func(s string) string {
			l := strings.Split(s, "\n")
			slices.Sort(l)
			return strings.Join(l, "\n")
		}
		return sorted(a) == sorted(b)
	}
	return a == b
}

func TestGoesOnWithoutTheRest(t *testing.T) {
	t.Run("with a key", func(t *testing.T) { goesOn(t, plan) })
	before, _, _ := strings.Cut(plan, `"memo"`)
	t.Run("signed in", func(t *testing.T) { goesOn(t, before+signedIn) })
}

func goesOn(t *testing.T, plan string) {
	c := newPC(t, plan)
	for _, p := range []string{"plymouth", "systemctl", "setup", "restorecon", "cp", "btrfs"} {
		c.fail[p] = errors.New("exit status 1")
	}
	c.setup.Rename = func(string) error { return errors.New("no") }
	if err, _ := c.start(); err != nil {
		t.Fatal(err)
	}
	if c.get(File) != "" || c.shadow("deniz") != hash || !isDir(c.file("var/home/deniz")) {
		t.Errorf("the account is not complete: %s", c.get("etc/shadow"))
	}
	c.nothingLeaks() // the pretend programs repeat what they were told
	if !strings.Contains(c.log.String(), "a setting could not be made") {
		t.Error("the log says nothing")
	}
}

func TestWithoutAccount(t *testing.T) {
	change := func(old, new string) string { return strings.Replace(plan, old, new, 1) }
	for name, p := range map[string]string{
		"system account":  change(`"name":"deniz"`, `"name":"games"`),
		"root":            change(`"name":"deniz"`, `"name":"root"`),
		"no name":         change(`"name":"deniz"`, `"name":""`),
		"path as name":    change(`"name":"deniz"`, `"name":"../x"`),
		"option as name":  change(`"name":"deniz"`, `"name":"-r"`),
		"second line":     change(hash, `$y$a$b\nroot:$y$a$c`),
		"plain password":  change(hash, `secret`),
		"locked password": change(hash, `!`),
		"no password":     change(hash, ``),
		"half a file":     plan[:200],
		"not json":        "x",
	} {
		c := newPC(t, p)
		err, _ := c.start()
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		if strings.Contains(err.Error()+c.log.String(), hash) {
			t.Errorf("%s: the hash is in the log", name)
		}
		if name != "no password" && c.shadow("deniz")+c.shadow("games") != "" {
			t.Errorf("%s: an account was made", name)
		}
		if !strings.Contains(strings.Join(c.commands, "\n"), "yeniden kur") {
			t.Errorf("%s: the person hears nothing: %q", name, c.commands)
		}
		if c.get(File) == "" {
			t.Errorf("%s: the next start cannot try again", name)
		}
	}
	c := newPC(t, plan)
	c.fail["useradd"] = errors.New("exit status 1")
	if err, _ := c.start(); err == nil || strings.Contains(strings.Join(c.commands, "\n"), "chpasswd") {
		t.Errorf("%v, %q", err, c.commands)
	}

	// Nobody could log in, and with the plan gone nothing would ever repair it.
	c = newPC(t, plan)
	c.deaf = true
	if err, _ := c.start(); err == nil || strings.Contains(err.Error()+c.log.String(), hash) || !strings.Contains(c.get(File), hash) {
		t.Errorf("a password that did not arrive: %v, %q", err, c.commands)
	}
	c.deaf = false
	c.boot()
	if err, _ := c.start(); err != nil || !strings.Contains(c.shadow("deniz"), hash) || c.get(File) != "" {
		t.Errorf("the next start does not repair it: %v", err)
	}
}

func TestReplacesWhatCannotBeUsed(t *testing.T) {
	c := newPC(t, `{"version":7,"language":"tr","locale":"../../etc","timezone":"../../../etc/shadow","keyboard":{"layout":"tr\"\nevil","variant":"f"},
"user":{"name":"deniz","full_name":"Deniz:0:0, Kaya\nroot","password_hash":"`+hash+`"},"hostname":"a b\nc","apps":["org.a.B","--evil","x"," a.b.c"]}`)
	if err, _ := c.start(); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"etc/hostname": "hale\n", "etc/locale.conf": "LANG=tr_TR.UTF-8\n", "etc/vconsole.conf": "KEYMAP=tr\nFONT=eurlatgr\nXKBLAYOUT=tr\nXKBMODEL=pc105\n",
		AppsFile: `{"apps":["org.a.B"]}` + "\n", "etc/hale/xdg/knighttimerc": "", "etc/plasmalogin.conf.d/50-hale.conf": "",
	} {
		if got := c.get(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if exists(c.file("etc/localtime")) || !strings.Contains(c.get("etc/passwd"), fmt.Sprintf("deniz:x:%d:%d:Deniz 0 0 Kaya root:/var/home/deniz:", person(), group())) {
		t.Errorf("passwd: %s", c.get("etc/passwd"))
	}
	if slices.ContainsFunc(c.commands, func(s string) bool { return strings.Contains(s, "$ setup") }) {
		t.Error("Memo was set up without anything to say")
	}
	if !strings.Contains(c.log.String(), "version locale timezone hostname keyboard.layout apps apps apps") {
		t.Errorf("log: %s", c.log.String())
	}
}

// The keyboards are in one folder today, and old programs find them in another one. Either of them is enough.
func TestFindsKeyboardsInBothPlaces(t *testing.T) {
	for _, dir := range []string{"usr/share/xkeyboard-config-2", "usr/share/X11/xkb", "usr/share/gone"} {
		c := newPC(t, plan)
		keys := c.get("usr/share/xkeyboard-config-2/symbols/tr")
		if err := os.RemoveAll(c.file("usr/share/xkeyboard-config-2")); err != nil {
			t.Fatal(err)
		}
		c.put(dir+"/symbols/tr", keys)
		if err, _ := c.start(); err != nil {
			t.Fatal(err)
		}
		want := "KEYMAP=tr-f\nFONT=eurlatgr\nXKBLAYOUT=tr\nXKBMODEL=pc105\nXKBVARIANT=f\n"
		if dir == "usr/share/gone" {
			want = "KEYMAP=tr\nFONT=eurlatgr\nXKBLAYOUT=tr\nXKBMODEL=pc105\n"
		}
		if got := c.get("etc/vconsole.conf"); got != want {
			t.Errorf("%s: %q, want %q", dir, got, want)
		}
	}
}

func TestLanguageWithOtherFormats(t *testing.T) {
	c := newPC(t, strings.Replace(strings.Replace(plan, `"language":"tr"`, `"language":"en"`, 1), "tr_TR.UTF-8", "de_DE.UTF-8", 1))
	if err, _ := c.start(); err != nil {
		t.Fatal(err)
	}
	if got := c.get("etc/locale.conf"); !strings.HasPrefix(got, "LANG=en_US.UTF-8\nLC_TIME=de_DE.UTF-8\n") {
		t.Errorf("locale.conf: %q", got)
	}
	if !slices.Contains(c.commands, "plymouth display-message --text=Creating your account") {
		t.Errorf("commands: %q", c.commands)
	}
}

func TestHomeIsNotFollowed(t *testing.T) {
	c := newPC(t, plan)
	if err := os.Symlink("/etc", c.file("var/home/deniz")); err != nil {
		t.Fatal(err)
	}
	if err, _ := c.start(); err == nil {
		t.Error("a link was taken for the home folder")
	}
}

func TestNumbersForContainers(t *testing.T) {
	c := newPC(t, plan)
	c.put("etc/subuid", "ada:524288:65536\nold:100000:65536\nnonsense\n")
	if err := errors.Join(c.setup.numbers("etc/subuid", "deniz"), c.setup.numbers("etc/subgid", "deniz")); err != nil {
		t.Fatal(err)
	}
	if got := c.get("etc/subuid"); !strings.HasSuffix(got, "\nnonsense\ndeniz:589824:65536\n") {
		t.Errorf("subuid: %q", got)
	}
	if got := c.get("etc/subgid"); got != "deniz:524288:65536\n" {
		t.Errorf("subgid: %q", got)
	}
}

// Somebody has used the computer already when the file is still there: nothing in
// their home folder is changed.
func TestLeavesAUsedHomeAlone(t *testing.T) {
	c := newPC(t, plan)
	if err, _ := c.start(); err != nil {
		t.Fatal(err)
	}
	c.put("var/home/deniz/.bashrc", "mine\n")
	c.put(File, plan)
	c.boot()
	if err, _ := c.start(); err != nil {
		t.Fatal(err)
	}
	if got := c.get("var/home/deniz/.bashrc"); got != "mine\n" {
		t.Errorf("a file of the person was replaced: %q", got)
	}
}

func TestDegrees(t *testing.T) {
	c := newPC(t, plan)
	got, ok := place(c.root, "America/New_York")
	if !ok || !strings.Contains(got, "Latitude=40.7142\nLongitude=-74.0064\n") {
		t.Errorf("%v, %s", ok, got)
	}
	if _, ok := place(c.root, "Mars/Base"); ok {
		t.Error("an unknown place was found")
	}
}
