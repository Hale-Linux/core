package carry

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

const (
	runs  = "sysroot/ostree/deploy/default/deploy/bbbb.0"
	older = "sysroot/ostree/deploy/default/deploy/aaaa.1"
)

// tree is a computer with two versions of the system. The newer one runs: deniz has
// a new password and an administrator less, zeynep is new, kerem was removed.
type tree struct {
	t    *testing.T
	root string
}

func plant(t *testing.T) *tree {
	t.Helper()
	x := &tree{t, t.TempDir()}
	base := map[string]string{
		"usr/lib/passwd": "root:x:0:0:Super User:/root:/bin/bash\ndbus:x:81:81:D-Bus:/:/usr/sbin/nologin\nnobody:x:65534:65534:Overflow:/:/usr/sbin/nologin\n",
		"usr/lib/group":  "root:x:0:\nwheel:x:10:\ndialout:x:18:\ndbus:x:81:\nnobody:x:65534:\n",
		"usr/etc/hosts":  "127.0.0.1 localhost\n", "usr/etc/sudoers.d/50-hale": "Defaults insults\n", "usr/etc/firewalld/firewalld.conf": "DefaultZone=public\n",
		"usr/etc/greetd/config.toml": "[terminal]\nvt = 1\n", "usr/etc/ssh/sshd_config": "Include x\n", "usr/etc/locale.conf": "LANG=C.UTF-8\n",
	}
	for name, content := range base {
		x.write(filepath.Join(older, name), content)
		x.write(filepath.Join(runs, name), content)
		if etc, ok := strings.CutPrefix(name, "usr/etc/"); ok {
			x.write(filepath.Join(older, "etc", etc), content)
			x.write(filepath.Join(runs, "etc", etc), content)
		}
	}
	// What only the older version has: an account of its own, a default of its own.
	x.write(older+"/usr/etc/ssh/sshd_config", "Include old\n")
	x.write(older+"/etc/ssh/sshd_config", "Include old\n")
	for name, content := range map[string]string{
		"passwd": "root:x:0:0:Super User:/root:/bin/bash\noldsvc:x:971:971:Old:/:/usr/sbin/nologin\ngreetd:x:970:970::/var/lib/greetd:/usr/sbin/nologin\n" +
			"deniz:x:1000:1000:Deniz:/var/home/deniz:/usr/bin/fish\nkerem:x:1001:1001:Kerem:/var/home/kerem:/bin/bash\n",
		"shadow":  "root:!locked::0:99999:7:::\noldsvc:!:20000::::::\ngreetd:!:20000::::::\ndeniz:$y$OLD:20000:0:99999:7:::\nkerem:$y$KEREM:20000:0:99999:7:::\n",
		"group":   "wheel:x:10:deniz,kerem\noldsvc:x:971:greetd,kerem\ngreetd:x:970:\nonlyold:x:960:deniz,kerem\ndeniz:x:1000:\nkerem:x:1001:\n",
		"gshadow": "root:::\nwheel:::deniz,kerem\ndialout:::\noldsvc:!:kerem:greetd,kerem\ngreetd:!::\nonlyold:!::deniz,kerem\ndeniz:!::\nkerem:!::\n",
		"subuid":  "deniz:524288:65536\nkerem:589824:65536\nbuild:900000:10\n", "subgid": "deniz:524288:65536\nkerem:589824:65536\n",
		"hale/policy.json": `{"mode":"autonomous"}`, "hostname": "eski\n", "fstab": "UUID=1 / btrfs\n",
		"NetworkManager/system-connections/ev.nmconnection": "psk=old", "NetworkManager/system-connections/okul.nmconnection": "psk=school",
		"sudoers.d/kerem": "kerem ALL=(ALL) NOPASSWD: ALL\n", "firewalld/zones/public.xml": "<port 22/>",
		"greetd/config.toml": "[terminal]\nvt = 1\n# old\n\n[initial_session]\ncommand = \"plasma\"\nuser = \"kerem\"\n",
	} {
		x.write(filepath.Join(older, "etc", name), content)
	}
	for name, content := range map[string]string{
		"passwd": "root:x:0:0:Super User:/root:/bin/bash\n\ngreetd:x:968:968::/var/lib/greetd:/usr/sbin/nologin\nnewsvc:x:965:965:New:/:/usr/sbin/nologin\n" +
			"deniz:x:1000:1000:Deniz Kaya:/var/home/deniz:/usr/bin/fish\nzeynep:x:1002:1002:Zeynep:/var/home/zeynep:/usr/bin/fish\n",
		"shadow":  "root:$y$ROOT:20001:0:99999:7:::\ngreetd:!:20000::::::\nnewsvc:!:20000::::::\ndeniz:$y$NEW:20001:0:99999:7:::\nzeynep:$y$ZEYNEP:20001:0:99999:7:::\n",
		"group":   "wheel:x:10:zeynep\ngreetd:x:968:\nnewsvc:x:965:deniz\ndialout:x:18:deniz\ndeniz:x:1000:\nzeynep:x:1002:deniz\n",
		"gshadow": "root:::\nwheel:::zeynep\ngreetd:!::\nnewsvc:!::deniz\ndialout:::deniz\ndeniz:!::\nzeynep:!:zeynep:deniz\n",
		"subuid":  "deniz:524288:65536\nzeynep:655360:65536\n", "subgid": "deniz:524288:65536\n1002:655360:65536\n",
		"hale/policy.json": `{"mode":"locked"}`, "hale/xdg/knighttimerc": "Latitude=41\n", "hostname": "yeni\n", "fstab": "UUID=1 / btrfs\n",
		"NetworkManager/system-connections/ev.nmconnection": "psk=new", "hosts": "127.0.0.1 localhost\n10.0.0.2 nas\n",
	} {
		x.write(filepath.Join(runs, "etc", name), content)
	}
	for _, v := range []string{runs, older} {
		for _, name := range []string{"shadow", "gshadow"} {
			x.must(os.Chmod(x.path(v, "etc", name), 0))
		}
		x.must(os.Chmod(x.path(v, "etc/NetworkManager/system-connections/ev.nmconnection"), 0o600))
	}
	x.must(os.Symlink("../usr/share/zoneinfo/Europe/Berlin", x.path(older, "etc/localtime")))
	x.must(os.Symlink("../usr/share/zoneinfo/Europe/Istanbul", x.path(runs, "etc/localtime")))
	// The version that runs is what the computer looks like.
	x.must(errors.Join(os.Symlink(filepath.Join(runs, "etc"), x.path("etc")), os.Symlink(filepath.Join(runs, "usr"), x.path("usr"))))
	return x
}

func (x *tree) path(parts ...string) string {
	return filepath.Join(append([]string{x.root}, parts...)...)
}

func (x *tree) must(err error) {
	x.t.Helper()
	if err != nil {
		x.t.Fatal(err)
	}
}

func (x *tree) write(name, content string) {
	x.t.Helper()
	name = x.path(name)
	if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		x.t.Fatal(err)
	}
	x.must(os.MkdirAll(filepath.Dir(name), 0o755))
	x.must(os.WriteFile(name, []byte(content), 0o644))
}

// old reads a file of the older version, or says what is there instead.
func (x *tree) old(name string) string {
	x.t.Helper()
	name = x.path(older, "etc", name)
	if to, err := os.Readlink(name); err == nil {
		return "-> " + to
	}
	info, err := os.Lstat(name)
	if err != nil {
		return "nothing"
	}
	x.must(os.Chmod(name, info.Mode().Perm()|0o400)) // tests do not run as root everywhere
	raw, err := os.ReadFile(name)
	x.must(errors.Join(err, os.Chmod(name, info.Mode().Perm())))
	return string(raw)
}

// all is every file of the older version, to see whether anything changed.
func (x *tree) all() map[string]string {
	x.t.Helper()
	found := map[string]string{}
	x.must(filepath.WalkDir(x.path(older), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(x.path(older, "etc"), path); err == nil && !d.IsDir() {
			found[rel] = info.Mode().String() + " " + x.old(rel)
		} else {
			found[path] = info.Mode().String()
		}
		return nil
	}))
	return found
}

func mkfifo(name string) error { return syscall.Mkfifo(name, 0o600) }

func readable(t *testing.T) {
	t.Helper()
	if os.Getuid() != 0 {
		t.Skip("only root can read files that nobody may read")
	}
}

func TestGoingBackKeepsPeopleAndSettings(t *testing.T) {
	readable(t)
	x := plant(t)
	if err := To(x.root, "aaaa.1"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"passwd": "root:x:0:0:Super User:/root:/bin/bash\noldsvc:x:971:971:Old:/:/usr/sbin/nologin\ngreetd:x:970:970::/var/lib/greetd:/usr/sbin/nologin\n" +
			"deniz:x:1000:1000:Deniz Kaya:/var/home/deniz:/usr/bin/fish\nzeynep:x:1002:1002:Zeynep:/var/home/zeynep:/usr/bin/fish\n",
		"shadow": "root:$y$ROOT:20001:0:99999:7:::\noldsvc:!:20000::::::\ngreetd:!:20000::::::\ndeniz:$y$NEW:20001:0:99999:7:::\nzeynep:$y$ZEYNEP:20001:0:99999:7:::\n",
		// deniz is no administrator any more, and stays in the group only the older one knows.
		"group":   "wheel:x:10:zeynep\noldsvc:x:971:greetd\ngreetd:x:970:\nonlyold:x:960:deniz\ndialout:x:18:deniz\ndeniz:x:1000:\nzeynep:x:1002:deniz\n",
		"gshadow": "root:::\nwheel:::zeynep\ndialout:::deniz\noldsvc:!::greetd\ngreetd:!::\nonlyold:!::deniz\ndeniz:!::\nzeynep:!:zeynep:deniz\n",
		"subuid":  "build:900000:10\ndeniz:524288:65536\nzeynep:655360:65536\n", "subgid": "deniz:524288:65536\n1002:655360:65536\n",
		"hale/policy.json": `{"mode":"locked"}`, "hale/xdg/knighttimerc": "Latitude=41\n", "hostname": "yeni\n", "hosts": "127.0.0.1 localhost\n10.0.0.2 nas\n",
		"NetworkManager/system-connections/ev.nmconnection": "psk=new", "NetworkManager/system-connections/okul.nmconnection": "nothing",
		"sudoers.d/kerem": "nothing", "sudoers.d/50-hale": "Defaults insults\n", "firewalld/zones/public.xml": "nothing", "firewalld/firewalld.conf": "DefaultZone=public\n",
		"localtime": "-> ../usr/share/zoneinfo/Europe/Istanbul", "greetd/config.toml": "[terminal]\nvt = 1\n# old\n\n",
		"ssh/sshd_config": "Include old\n", // nobody changed it: each version has its own
	} {
		if got := x.old(name); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, want)
		}
	}
	for name, want := range map[string]fs.FileMode{"passwd": 0o644, "shadow": 0, "gshadow": 0, "NetworkManager/system-connections/ev.nmconnection": 0o600} {
		if info, err := os.Lstat(x.path(older, "etc", name)); err != nil || info.Mode() != want {
			t.Errorf("%s: %v, %v", name, info.Mode(), err)
		}
	}
	// A second time there is nothing left to do, and nothing is left behind.
	before := x.all()
	if n, err := Everywhere(x.root); n != 1 || err != nil {
		t.Error(n, err)
	}
	if after := x.all(); !maps.Equal(before, after) {
		t.Errorf("the second time changed something:\n%v\n%v", before, after)
	}
	for name := range before {
		if strings.HasSuffix(name, tail) {
			t.Errorf("%s was left behind", name)
		}
	}
	// Somebody who logs in without a password now does so there as well.
	x.write(runs+"/etc/greetd/config.toml", "[terminal]\nvt = 7\n\n[initial_session]\ncommand = \"plasma\"\nuser = \"deniz\"\n")
	if err := To(x.root, "aaaa.1"); err != nil {
		t.Fatal(err)
	}
	if got := x.old("greetd/config.toml"); got != "[terminal]\nvt = 1\n# old\n\n[initial_session]\ncommand = \"plasma\"\nuser = \"deniz\"\n" {
		t.Error(got)
	}
}

// The other way round: whoever went back and changes something there finds it in
// the newer version, too, without losing what only the newer one knows.
func TestTheNewerVersionFollows(t *testing.T) {
	readable(t)
	x := plant(t)
	x.must(errors.Join(To(x.root, "aaaa.1"), os.Remove(x.path("etc")), os.Remove(x.path("usr")),
		os.Symlink(older+"/etc", x.path("etc")), os.Symlink(older+"/usr", x.path("usr"))))
	x.write(older+"/etc/shadow", strings.Replace(x.old("shadow"), "$y$NEW", "$y$NEWER", 1))
	if err := To(x.root, "bbbb.0"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"shadow": "deniz:$y$NEWER:", "group": "newsvc:x:965:deniz\n", "passwd": "newsvc:x:965:965:"} {
		if raw, err := os.ReadFile(x.path(runs, "etc", name)); err != nil || !strings.Contains(string(raw), want) {
			t.Errorf("%s: %s %v", name, raw, err)
		}
	}
}

// Whatever is odd, the older version stays as it is, to the last file.
func TestOddFilesChangeNothing(t *testing.T) {
	readable(t)
	edit := func(v, name, from, to string) func(*tree) {
		return func(x *tree) {
			raw, err := os.ReadFile(x.path(v, "etc", name))
			x.must(err)
			if !strings.Contains(string(raw), from) {
				t.Fatalf("%s has no %q", name, from)
			}
			x.write(filepath.Join(v, "etc", name), strings.Replace(string(raw), from, to, 1))
		}
	}
	gone := func(v, name string) func(*tree) { return func(x *tree) { x.must(os.Remove(x.path(v, name))) } }
	for name, c := range map[string]struct {
		odd  func(*tree)
		want string
	}{
		"two people with one number":        {edit(runs, "passwd", "zeynep:x:1002", "zeynep:x:1000"), "the same number"},
		"a second root":                     {edit(runs, "passwd", "zeynep:x:1002", "zeynep:x:0"), "the same number"},
		"a name twice":                      {edit(runs, "passwd", "zeynep:x:1002", "deniz:x:1002"), "twice"},
		"a name twice in the older one":     {edit(older, "shadow", "kerem:", "deniz:"), "twice"},
		"a line that is cut off":            {edit(runs, "passwd", ":/var/home/zeynep:/usr/bin/fish", ""), "fields"},
		"half a line in the older one":      {edit(older, "group", "kerem:x:1001:", "kerem:x"), "fields"},
		"a number that is none":             {edit(runs, "passwd", "zeynep:x:1002", "zeynep:x:-2"), "number"},
		"a number written in another way":   {edit(runs, "passwd", "zeynep:x:1002", "zeynep:x:01002"), "number"},
		"another way to name people":        {edit(runs, "passwd", "deniz:x:1000", "+deniz:x:1000"), "usable"},
		"no password file":                  {gone(runs, "etc/shadow"), "shadow"},
		"no accounts in the older one":      {gone(older, "etc/passwd"), "passwd"},
		"no groups":                         {gone(runs, "etc/group"), "group"},
		"no accounts of the system":         {gone(older, "usr/lib/passwd"), "passwd"},
		"a person without a line in shadow": {edit(runs, "shadow", "zeynep:", "zeynepp:"), "zeynep is missing"},
		"a password that lies open":         {edit(runs, "passwd", "zeynep:x:", "zeynep::"), "not in shadow"},
		"no root":                           {edit(runs, "passwd", "root:x:0", "admin:x:999"), "root is missing"},
		"nobody but root":                   {func(x *tree) { x.write(runs+"/etc/passwd", "root:x:0:0::/root:/bin/bash\n") }, "nobody but root"},
		"a name of the older system":        {edit(older, "passwd", "oldsvc:x:971", "zeynep:x:971"), "account of the older system"},
		"a name the older version brings":   {func(x *tree) { x.write(older+"/usr/lib/passwd", "zeynep:x:77:77::/:/bin/false\n") }, "account of the older system"},
		"a group of the older system":       {edit(older, "group", "oldsvc:x:971", "zeynep:x:971"), "group of the older system"},
		"a group the older version brings":  {func(x *tree) { x.write(older+"/usr/lib/group", "zeynep:x:77:\n") }, "group of the older system"},
		"a group that does not exist there": {edit(runs, "passwd", "zeynep:x:1002:1002", "zeynep:x:1002:965"), "does not exist"},
		"nobody could administer it": {func(x *tree) {
			edit(older, "group", "wheel:", "rad:")(x)
			edit(older, "../usr/lib/group", "wheel:", "rad:")(x)
		}, "administrators"},
		"a pipe among the settings": {func(x *tree) { x.must(mkfifo(x.path(runs, "etc/hale/pipe"))) }, "not a file"},
		"a folder in the place of a file": {func(x *tree) {
			x.must(errors.Join(os.Remove(x.path(older, "etc/hostname")), os.MkdirAll(x.path(older, "etc/hostname/x"), 0o755)))
		}, "folder"},
		"a link that leads out of the older /etc": {func(x *tree) {
			x.must(errors.Join(os.RemoveAll(x.path(older, "etc/hale")), os.Symlink(x.path(runs, "etc/hale"), x.path(older, "etc/hale"))))
		}, "hale"},
		"no defaults": {func(x *tree) { x.must(os.RemoveAll(x.path(older, "usr/etc"))) }, "usr/etc"},
	} {
		x := plant(t)
		c.odd(x)
		before := x.all()
		if err := To(x.root, "aaaa.1"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if after := x.all(); !maps.Equal(before, after) {
			t.Errorf("%s: something changed", name)
			for _, n := range slices.Sorted(maps.Keys(after)) {
				if before[n] != after[n] {
					t.Errorf("  %s: %s", n, after[n])
				}
			}
		}
	}
}

func TestWhichVersion(t *testing.T) {
	x := plant(t)
	for _, name := range []string{"", "..", "../deploy/aaaa.1", "bbbb.0", "cccc.0", ".aaaa.1"} {
		if err := To(x.root, name); err == nil {
			t.Errorf("%q was accepted", name)
		}
	}
	x.must(os.MkdirAll(x.path("sysroot/ostree/deploy/default/deploy/cccc.0/usr/etc"), 0o755)) // waits for the next start
	x.must(os.WriteFile(x.path("sysroot/ostree/deploy/default/deploy/cccc.0.origin"), nil, 0o644))
	if all, err := others(x.root); err != nil || len(all) != 1 || filepath.Base(all[0].dir) != "aaaa.1" {
		t.Error(all, err)
	}
	x.must(errors.Join(os.Remove(x.path("etc")), os.Mkdir(x.path("etc"), 0o755)))
	if _, err := Everywhere(x.root); err == nil {
		t.Error("nobody knows which version runs")
	}
}
