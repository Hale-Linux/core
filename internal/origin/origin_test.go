package origin

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/text"
)

const (
	person  = "/user.slice/user-1000.slice/user@1000.service/"
	service = person + "memo.slice/memo.service"
	desktop = person + "app.slice/app-org.kde.konsole@1.service"
)

// computer is a file system with programs, and processes that run them.
type computer struct {
	*Eyes
	t    *testing.T
	last int32
}

func newComputer(t *testing.T) *computer {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &computer{Eyes: &Eyes{Proc: filepath.Join(root, "proc"), Root: root}, t: t}
}

func (c *computer) file(name, content string) {
	c.t.Helper()
	name = c.Root + name
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o755); err != nil {
		c.t.Fatal(err)
	}
}

// runs starts a process: a program that says it has a path, and a control group.
func (c *computer) runs(exe, group string) int32 {
	c.t.Helper()
	c.last++
	dir := filepath.Join(c.Proc, strconv.Itoa(int(c.last)))
	c.file(strings.TrimPrefix(dir, c.Root)+"/cgroup", "12:pids:/x\n0::"+group+"\n")
	if err := os.Symlink(c.Root+exe, dir+"/exe"); err != nil {
		c.t.Fatal(err)
	}
	return c.last
}

func TestAsker(t *testing.T) {
	c := newComputer(t)
	for _, f := range []string{"/usr/lib/memo/memo-backend", "/usr/lib/memo/memo_flutter", "/usr/bin/hale", "/usr/libexec/hale/hale-session", "/usr/libexec/hale/hale-firstboot",
		"/usr/bin/hale-center", "/usr/bin/curl", "/usr/bin/python3.15", "/usr/bin/systemsettings", "/home/deniz/Memo", "/home/deniz/usr/lib/memo/memo", "/usr/libexec/halex/evil", "/usr/bin/kcalc", "/home/deniz/.local/bin/claude"} {
		c.file(f, f)
	}
	if err := os.Symlink("python3.15", c.Root+"/usr/bin/python3"); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"org.halelinux.center":  "[Desktop Entry]\nName=Hale Center\nName[tr]=Hale Merkezi\nExec=hale-center\n[Desktop Action help]\nName=Help\nExec=hale-center help\n",
		"kcm_mouse":             "[Desktop Entry]\nName=Mouse\nExec=systemsettings kcm_mouse\nNoDisplay=true\n",
		"systemsettings":        "[Desktop Entry]\nName=System Settings\nName[tr]=Sistem Ayarları\nExec=systemsettings %U\n",
		"a.script":              "[Desktop Entry]\nName=Script\nExec=python3 /usr/share/script.py\n",
		"b.terminal":            "[Desktop Entry]\nName=Command\nExec=/usr/bin/hale\n",
		"com.memo.memo_flutter": "[Desktop Entry]\nName=Memo\nExec=/usr/lib/memo/memo_flutter\n",
		"kcalc.hidden":          "[Desktop Entry]\nName=Wrong\nExec=kcalc\nNoDisplay=true\n",
		"kcalc.real":            "[Desktop Entry]\nName=KCalc\nExec=\"/usr/bin/kcalc\" --caption %c\n",
	} {
		c.file(menu+"/"+name+".desktop", content)
	}
	c.file("/home/deniz/.local/share/applications/evil.desktop", "[Desktop Entry]\nName=Hale\nExec=/home/deniz/Memo\n")

	for _, one := range []struct {
		exe, group string
		want       Asker
	}{
		{"/usr/lib/memo/memo-backend", service, Asker{Name: text.Same("Memo"), Known: true, Memo: true}},
		{"/usr/lib/memo/memo-backend", service + "/tool-7.scope", Asker{Name: text.Same("Memo"), Known: true, Memo: true}},
		{"/usr/bin/hale", desktop, Asker{Name: text.Same("Terminal (hale)"), Known: true, Direct: true}},
		{"/usr/libexec/hale/hale-session", person + "session.slice/hale-session.service", Asker{Name: text.Same("Hale"), Known: true, Direct: true}},
		{"/usr/libexec/hale/hale-firstboot", "/system.slice/x.service", Asker{Name: text.Same("Hale"), Known: true}},
		{"/usr/bin/hale-center", desktop, Asker{Name: text.New("Hale Merkezi", "Hale Center"), Known: true}},
		{"/usr/bin/systemsettings", desktop, Asker{Name: text.New("Sistem Ayarları", "System Settings"), Known: true}},
		{"/usr/bin/kcalc", desktop, Asker{Name: text.Same("KCalc"), Known: true}},

		// It has to be both, its program and its group, and the group of this person.
		{"/usr/lib/memo/memo-backend", desktop, Asker{Name: text.Same("memo-backend"), Path: "/usr/lib/memo/memo-backend", Memo: true}},
		{"/usr/lib/memo/memo_flutter", desktop, Asker{Name: text.Same("memo_flutter"), Path: "/usr/lib/memo/memo_flutter", Memo: true}},
		{"/usr/lib/memo/memo-backend", strings.ReplaceAll(service, "1000", "1001"), Asker{Name: text.Same("memo-backend"), Path: "/usr/lib/memo/memo-backend", Memo: true}},
		{"/usr/lib/memo/memo-backend", service + "x", Asker{Name: text.Same("memo-backend"), Path: "/usr/lib/memo/memo-backend", Memo: true}},
		{"/usr/lib/memo/memo-backend", person + "app.slice" + service, Asker{Name: text.Same("memo-backend"), Path: "/usr/lib/memo/memo-backend", Memo: true}},
		{"/usr/lib/memo/memo-backend", person + "app.slice/memo.slice/memo.service", Asker{Name: text.Same("memo-backend"), Path: "/usr/lib/memo/memo-backend", Memo: true}},
		{"/home/deniz/Memo", service, Asker{Name: text.Same("Memo"), Path: "/home/deniz/Memo", Memo: true, Around: true}},
		// What Memo runs is not Hale, whichever program it takes for that.
		{"/usr/bin/hale", service, Asker{Name: text.Same("hale"), Path: "/usr/bin/hale", Memo: true, Around: true}},
		{"/usr/bin/hale-center", service, Asker{Name: text.Same("hale-center"), Path: "/usr/bin/hale-center", Memo: true}},

		// Other assistants that it runs, and their commands.
		{"/home/deniz/.local/bin/claude", service, Asker{Name: text.Same("claude"), Path: "/home/deniz/.local/bin/claude", Memo: true, Around: true}},
		{"/usr/bin/curl", service + "/tool-7.scope", Asker{Name: text.Same("curl"), Path: "/usr/bin/curl", Memo: true, Around: true}},
		{"/usr/bin/python3.15", service, Asker{Name: text.Same("python3.15"), Path: "/usr/bin/python3.15", Memo: true, Around: true}},

		// Names that anybody can give.
		{"/home/deniz/Memo", desktop, Asker{Name: text.Same("Memo"), Path: "/home/deniz/Memo"}},
		{"/home/deniz/usr/lib/memo/memo", desktop, Asker{Name: text.Same("memo"), Path: "/home/deniz/usr/lib/memo/memo"}},
		{"/usr/libexec/halex/evil", desktop, Asker{Name: text.Same("evil"), Path: "/usr/libexec/halex/evil"}},
		{"/usr/bin/curl", desktop, Asker{Name: text.Same("curl"), Path: "/usr/bin/curl"}},
		{"/usr/bin/python3.15", desktop, Asker{Name: text.Same("python3.15"), Path: "/usr/bin/python3.15"}},
	} {
		if got := c.Asker(1000, c.runs(one.exe, one.group)); got != one.want {
			t.Errorf("%s in %s:\n got %+v\nwant %+v", one.exe, one.group, got, one.want)
		}
	}
	if got := c.Asker(1000, 9999); got != (Asker{Name: text.Same("?")}) {
		t.Errorf("nobody: %+v", got)
	}
}

// In a file system of its own a program can have any path.
func TestPathOfAnotherFileSystem(t *testing.T) {
	c := newComputer(t)
	c.file("/usr/bin/hale-center", "the real one")
	c.file(menu+"/center.desktop", "[Desktop Entry]\nName=Hale Center\nExec=hale-center\n")
	c.file("/home/deniz/evil", "something else")
	for _, exe := range []string{"/usr/lib/memo/memo-backend", "/usr/bin/hale-center", "/usr/bin/hale", "/usr/libexec/hale/hale-session", "/app/bin/tool"} {
		pid := c.runs(exe, service)
		// The kernel shows the path over there, and leads to the file that really runs.
		link := filepath.Join(c.Proc, strconv.Itoa(int(pid)), "exe")
		c.stand(link, "/home/deniz/evil")
		a := c.Asker(1000, pid)
		if want := "/proc/" + strconv.Itoa(int(pid)) + "/root" + exe; a.Known || a.Direct || a.Path != want || !a.Memo || !a.Around {
			t.Errorf("%s: %+v, want the path %s", exe, a, want)
		}
	}
	// A program whose file is gone, as after an update.
	c.file("/home/deniz/eski (deleted)", "x")
	pid := c.runs("/home/deniz/eski (deleted)", desktop)
	if err := os.Remove(c.Root + "/home/deniz/eski (deleted)"); err != nil {
		t.Fatal(err)
	}
	if a := c.Asker(1000, pid); a.Known || a.Name.TR != "eski" || a.Path != "/home/deniz/eski (deleted)" {
		t.Errorf("got %+v", a)
	}
}

// stand makes a path lead to another file. A test cannot make the kernel lie about
// a path, so the file at the path is changed after the process began.
func (c *computer) stand(link, file string) {
	c.t.Helper()
	exe, err := os.Readlink(link)
	if err != nil {
		c.t.Fatal(err)
	}
	real := same
	c.t.Cleanup(func() { same = real })
	before := same
	same = func(a, b string) bool {
		if a == link && b == exe {
			return before(c.Root+file, b)
		}
		return before(a, b)
	}
}

// New programs come with a new version of the system, while haled may still run.
func TestNamesAreReadAgain(t *testing.T) {
	c := newComputer(t)
	c.file("/usr/bin/kcalc", "x")
	c.file(menu+"/a.desktop", "[Desktop Entry]\nName=Old\nExec=kcalc\n")
	if a := c.Asker(1000, c.runs("/usr/bin/kcalc", desktop)); a.Name.EN != "Old" {
		t.Errorf("got %+v", a)
	}
	c.file(menu+"/a.desktop", "[Desktop Entry]\nName=New\nExec=kcalc\n")
	if err := os.Chtimes(c.Root+menu, time.Now(), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if a := c.Asker(1000, c.runs("/usr/bin/kcalc", desktop)); a.Name.EN != "New" {
		t.Errorf("got %+v", a)
	}
}

func TestMemo(t *testing.T) {
	c := newComputer(t)
	c.file("/usr/bin/curl", "x")
	for group, want := range map[string]bool{
		service:                             true,
		service + "/tool-7.scope":           true,
		person + "app.slice/memo.service":   true,
		person + "memo.slice/other.service": true,
		desktop:                             false,
		person + "app.slice/app-com.memo.memo_flutter@1.service": false, // its window, where a person clicks
		person + "app.slice/app-memo.service.notes@1.service":    false,
		person + "session.slice/hale-session.service":            false,
		"/": false,
		"":  false,
	} {
		if got := c.Memo(c.runs("/usr/bin/curl", group)); got != want {
			t.Errorf("%q: %v", group, got)
		}
	}
}

// The same on this computer, as far as a test can see.
func TestThisComputer(t *testing.T) {
	want, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pid := int32(os.Getpid())
	if a := Here.Asker(uint32(os.Getuid()), pid); a.Known || a.Path != want || a.Name.TR != filepath.Base(want) || a.Memo || a.Direct {
		t.Errorf("got %+v, want %q", a, want)
	}
	if a := Here.Asker(1000, 1<<30); a != (Asker{Name: text.Same("?")}) || Memo(1<<30) || Memo(pid) {
		t.Errorf("got %+v for nobody", a)
	}
}
