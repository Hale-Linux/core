package firstboot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	hash = "$y$j9T$abcdefghijklmnopqrstuv$0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefg"
	key  = "sk-or-v1-0123456789abcdef"
	pass = "eyJhbGciOiJSUzI1NiJ9.c2lnbmVkLWlu"
)

// signedIn is the choice of somebody who signed in to a service during the installation.
const signedIn = `"memo":{"mode":"subscription","service":"codex","state":{"service":"codex","file":"codex-deniz.json","credential":{"type":"codex","tokens":[{"access":"` + pass + `"}]}}}}`

const plan = `{"version":1,"language":"tr","locale":"tr_TR.UTF-8","timezone":"Europe/Istanbul",
"keyboard":{"layout":"tr","variant":"f"},
"user":{"name":"deniz","full_name":"Deniz Kaya","password_hash":"` + hash + `","autologin":true},
"hostname":"mutfak","apps":["org.mozilla.firefox","org.gimp.GIMP"],
"memo":{"mode":"key","provider":"openrouter","api_key":"` + key + `","model":"x/y"}}`

// errCut is the power going out.
var errCut = errors.New("power cut")

// pc is a computer in a folder, with pretend programs that write the same files
// as the real ones.
type pc struct {
	t        *testing.T
	root     string
	log      bytes.Buffer
	commands []string
	name     string
	inputs   map[string]string // what a program got on its standard input
	deaf     bool              // chpasswd sees an empty input and is content
	fail     map[string]error  // programs that do not work
	setup    *Setup
	n, cutAt int
}

// person is the number the account gets: that of whoever runs the test, as only
// root can give files to somebody else.
func person() int { return max(os.Getuid(), 1000) }

func group() int {
	if os.Getuid() == 0 {
		return 1000
	}
	return os.Getgid()
}

func newPC(t *testing.T, plan string) *pc {
	t.Helper()
	c := &pc{t: t, root: t.TempDir(), inputs: map[string]string{}, fail: map[string]error{}, cutAt: -1}
	for name, content := range map[string]string{
		File:         plan,
		"etc/passwd": "root:x:0:0:Super User:/root:/bin/bash\ngames:x:12:100:games:/usr/games:/usr/sbin/nologin\n",
		"etc/shadow": "root:*::0:99999:7:::\n", "etc/group": "root:x:0:\nwheel:x:10:\n", "etc/gshadow": "root:*::\nwheel:::\n",
		"etc/subuid": "", "etc/subgid": "", "etc/skel/.bashrc": "# hi\n",
		"etc/greetd/config.toml": "[terminal]\nvt = 1\n\n[default_session]\ncommand = \"/usr/libexec/hale/hale-greeter\"\nuser = \"greetd\"\n",
		"usr/bin/fish":           "", "usr/lib/memo/setup": "", "usr/lib/locale/tr_TR.utf8/LC_TIME": "", "usr/lib/locale/en_US.utf8/LC_TIME": "", "usr/lib/locale/de_DE.utf8/LC_TIME": "",
		"usr/share/zoneinfo/Europe/Istanbul": "TZif", "usr/share/zoneinfo/zone1970.tab": "# comment\nTR\t+4101+02858\tEurope/Istanbul\nUS\t+404251-0740023\tAmerica/New_York\tEastern\n",
		"usr/share/xkeyboard-config-2/symbols/tr": "xkb_symbols \"basic\" {\nxkb_symbols \"f\" {\n", "usr/share/xkeyboard-config-2/symbols/us": "xkb_symbols \"basic\" {\n",
		"usr/lib/kbd/keymaps/xkb/tr.map.gz": "", "usr/lib/kbd/keymaps/xkb/tr-f.map.gz": "", "usr/lib/kbd/keymaps/xkb/us.map.gz": "",
		"usr/share/wayland-sessions/plasma.desktop": "[Desktop Entry]\nExec=/usr/libexec/plasma-dbus-run-session-if-needed /usr/bin/startplasma-wayland\nName=Plasma\n",
		"sys/fs/selinux/enforce":                    "1", "var/home/.keep": "",
	} {
		c.put(name, content)
	}
	c.boot()
	return c
}

// boot makes a new run on the same disk.
func (c *pc) boot() {
	c.n, c.commands = 0, nil
	c.setup = &Setup{Root: c.root, Log: slog.New(slog.NewTextHandler(&c.log, nil)), Run: c.run, Btrfs: func(string) bool { return true },
		Rename: func(n string) error { c.name = n; return nil }, Sync: func() {}, step: c.maybeCut}
}

func (c *pc) maybeCut() {
	if c.n == c.cutAt {
		panic(errCut)
	}
	c.n++
}

// start turns the computer on. It reports whether the power went out.
func (c *pc) start() (err error, cut bool) {
	defer func() {
		if r := recover(); r != nil {
			if r != errCut {
				panic(r)
			}
			cut = true
		}
	}()
	return c.setup.Do(c.t.Context()), false
}

func (c *pc) file(name string) string { return filepath.Join(c.root, name) }

func (c *pc) put(name, content string) {
	c.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(c.file(name)), 0o755), os.WriteFile(c.file(name), []byte(content), 0o644)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *pc) get(name string) string {
	raw, err := os.ReadFile(c.file(name))
	if err != nil && !os.IsNotExist(err) {
		c.t.Fatal(err)
	}
	return string(raw)
}

func (c *pc) add(name, line string) { c.put(name, c.get(name)+line+"\n") }

func (c *pc) run(_ context.Context, cmd Command) (string, error) {
	name := filepath.Base(cmd.Args[0])
	who := ""
	if cmd.As != nil {
		who = cmd.As.Name + "$ "
	}
	c.commands = append(c.commands, who+name+" "+strings.Join(cmd.Args[1:], " "))
	c.inputs[name] = cmd.Input
	if err := c.fail[name]; err != nil {
		return "it says " + cmd.Input, err
	}
	last := cmd.Args[len(cmd.Args)-1]
	flag := func(name string) string {
		if i := slices.Index(cmd.Args, name); i >= 0 {
			return cmd.Args[i+1]
		}
		return ""
	}
	switch name {
	case "useradd":
		// The files are replaced one after the other: the power can go out between.
		if strings.Contains(c.get("etc/passwd"), "\n"+last+":") {
			return "already exists", errors.New("exit status 9")
		}
		c.put("etc/passwd.lock", "77")
		c.maybeCut()
		c.add("etc/passwd", fmt.Sprintf("%s:x:%d:%d:%s:%s:%s", last, person(), group(), flag("--comment"), flag("--home-dir"), flag("--shell")))
		c.maybeCut()
		c.add("etc/shadow", last+":!:20000:0:99999:7:::")
		c.maybeCut()
		if flag("--gid") == "" {
			if strings.Contains(c.get("etc/group"), "\n"+last+":") {
				return "group exists", errors.New("exit status 9")
			}
			c.put("etc/group", strings.Replace(c.get("etc/group"), "wheel:x:10:", "wheel:x:10:"+last, 1)+fmt.Sprintf("%s:x:%d:\n", last, group()))
		}
		c.maybeCut()
		c.put("etc/gshadow", strings.Replace(c.get("etc/gshadow"), "wheel:::", "wheel:::"+last, 1)+last+":!::\n")
		c.maybeCut()
		c.add("etc/subuid", last+":524288:65536")
		c.maybeCut()
		c.add("etc/subgid", last+":524288:65536")
		return "", os.Remove(c.file("etc/passwd.lock"))
	case "groupadd":
		c.add("etc/group", last+":x:"+flag("--gid")+":")
	case "usermod":
		c.put("etc/group", strings.Replace(c.get("etc/group"), "wheel:x:10:", "wheel:x:10:"+last, 1))
	case "chpasswd":
		if c.deaf {
			return "", nil
		}
		user, secret, _ := strings.Cut(strings.TrimSpace(cmd.Input), ":")
		var lines []string
		for l := range strings.Lines(c.get("etc/shadow")) {
			if !strings.HasPrefix(l, user+":") {
				lines = append(lines, l)
			}
		}
		c.put("etc/shadow", strings.Join(lines, "")+user+":"+secret+":20000:0:99999:7:::\n")
	case "btrfs":
		return "", os.Mkdir(c.file(last), 0o755)
	case "cp":
		c.maybeCut()
		return "", os.CopyFS(c.file(last), os.DirFS(c.file("etc/skel")))
	}
	return "", nil
}
