// Package origin tells where a request on this computer comes from.
//
// It keeps a request of one program from looking like one of another. It is no
// wall: a program of the person can take over another one of the same person. So
// nothing is ever approved because of who asks.
package origin

import (
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/Hale-Linux/core/internal/text"
)

// The programs of Hale that a person gives orders with.
const (
	command = "/usr/bin/hale"
	session = "/usr/libexec/hale/hale-session"

	ofHale = "/usr/libexec/hale/"
	ofMemo = "/usr/lib/memo/"
)

// Asker is the program at the other end of a request.
type Asker struct {
	// Name is what people call the program when Known is set, and otherwise the name
	// of its file, which anybody can choose.
	Name  text.T
	Known bool
	// Path is the whole path of a program that is not known.
	Path string
	// Memo is set for the assistant and for everything that it has started, such as a
	// command in its shell.
	Memo bool
	// Around is set for a command that runs below the assistant without being part of
	// it: of its shell, or of another assistant that it runs. Those have the tools of
	// Memo to ask with. An app that the assistant has opened is none.
	Around bool
	// Direct is set when the person asks with their own hands.
	Direct bool
}

// Eyes is where to look. Tests look somewhere else.
type Eyes struct {
	Proc string // where the processes are
	Root string // where the file system begins, "" on a real computer
	apps apps
}

// Here is this computer.
var Here = &Eyes{Proc: "/proc"}

// Asker tells which program a process of a person runs.
func (e *Eyes) Asker(uid uint32, pid int32) Asker {
	dir := path.Join(e.Proc, strconv.Itoa(int(pid)))
	link, err := os.Readlink(dir + "/exe")
	if err != nil {
		below := e.Memo(pid)
		return Asker{Name: text.Same("?"), Memo: below, Around: below}
	}
	exe := strings.TrimPrefix(link, e.Root)
	a := Asker{Name: text.Same(text.Clean(path.Base(strings.TrimSuffix(exe, gone)), 40)), Memo: e.Memo(pid)}
	// A program can live in a file system of its own, where any file can have any
	// path. Only when the path leads to the same file here does it mean something.
	real := same(dir+"/exe", link)
	switch {
	case real && a.Memo && strings.HasPrefix(exe, ofMemo) && inService(e.group(pid), uid):
		a.Name, a.Known = text.Same("Memo"), true
	case real && !a.Memo && exe == command:
		a.Name, a.Known, a.Direct = text.Same("Terminal (hale)"), true, true
	case real && !a.Memo && strings.HasPrefix(exe, ofHale):
		a.Name, a.Known, a.Direct = text.Same("Hale"), true, exe == session
	case real && !a.Memo && strings.HasPrefix(exe, "/usr/"):
		if name := e.apps.name(e.Root, exe); !name.Empty() {
			a.Name, a.Known = name, true
		}
	}
	if a.Known {
		return a
	}
	if a.Memo && !(real && strings.HasPrefix(exe, ofMemo)) {
		app := real && exe != command && strings.HasPrefix(exe, "/usr/") && !e.apps.name(e.Root, exe).Empty()
		a.Around = !app
	}
	if !real && !strings.HasSuffix(exe, gone) {
		exe = path.Join("/proc", strconv.Itoa(int(pid)), "root", exe)
	}
	a.Path = text.Code(exe, 4096)
	return a
}

// gone is what the kernel adds to the path of a file that was deleted meanwhile.
const gone = " (deleted)"

// same reports whether two paths lead to the same file. Tests let the kernel lie.
var same = func(a, b string) bool {
	one, err1 := os.Stat(a)
	other, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(one, other)
}

// group returns the control group of a process.
func (e *Eyes) group(pid int32) string {
	raw, err := os.ReadFile(path.Join(e.Proc, strconv.Itoa(int(pid)), "cgroup"))
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(raw)) {
		if group, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			return group
		}
	}
	return ""
}

// inService reports whether a group is that of a person's assistant or one below.
func inService(group string, uid uint32) bool {
	service := fmt.Sprintf("/user.slice/user-%d.slice/user@%d.service/memo.slice/memo.service", uid, uid)
	return group == service || strings.HasPrefix(group, service+"/")
}

// Memo tells whether a process is the assistant or something it has started. All
// of that stays in the control group of its service unless it wants to leave. In
// doubt it is: whoever looks like the assistant gets less, never more.
func (e *Eyes) Memo(pid int32) bool {
	exe, _ := os.Readlink(path.Join(e.Proc, strconv.Itoa(int(pid)), "exe"))
	if strings.HasPrefix(strings.TrimPrefix(exe, e.Root), ofMemo) {
		return true
	}
	for part := range strings.SplitSeq(e.group(pid), "/") {
		if part == "memo.slice" || part == "memo.service" {
			return true
		}
	}
	return false
}

// Memo is Memo on this computer.
func Memo(pid int32) bool { return Here.Memo(pid) }
