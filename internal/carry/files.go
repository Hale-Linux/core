package carry

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	labels  = "security.selinux"
	largest = 32 << 20 // of a file with settings
)

// entry is a file or a link with everything that belongs to it.
type entry struct {
	mode     fs.FileMode
	uid, gid int
	data     []byte // the content, or where a link leads
	label    []byte // for SELinux
}

// change is what happens to one name below /etc.
type change struct {
	name string
	want *entry // nil: it goes
	like string // where folders are looked up that have to be made for it
}

// equal reports whether two entries say the same. The label is not a part of it.
func (e *entry) equal(o *entry) bool {
	if e == nil || o == nil {
		return e == o
	}
	return e.mode == o.mode && e.uid == o.uid && e.gid == o.gid && bytes.Equal(e.data, o.data)
}

// look reads a file or a link; nil when there is none.
func look(name string) (*entry, error) {
	info, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, fmt.Errorf("%s has no owner", name)
	}
	e := &entry{mode: info.Mode(), uid: int(st.Uid), gid: int(st.Gid)}
	switch {
	case info.Mode().IsRegular() && info.Size() <= largest:
		e.data, err = os.ReadFile(name)
	case info.Mode()&fs.ModeSymlink != 0:
		var to string
		to, err = os.Readlink(name)
		e.data = []byte(to)
	default:
		return nil, fmt.Errorf("%s is not a file that holds settings", name)
	}
	if err != nil {
		return nil, err
	}
	e.label, err = label(name)
	return e, err
}

// label returns the SELinux label, or nothing where there are none.
func label(name string) ([]byte, error) {
	buf := make([]byte, 1024)
	n, err := unix.Lgetxattr(name, labels, buf)
	if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.ENOTSUP) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("label of %s: %w", name, err)
	}
	return buf[:n], nil
}

// files returns what is at a name below a folder, or everything below that name.
func files(dir, name string) (map[string]*entry, error) {
	all := map[string]*entry{}
	err := filepath.WalkDir(filepath.Join(dir, name), func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasSuffix(path, tail) { // left behind when the power went out
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		all[rel], err = look(path)
		return err
	})
	return all, err
}

// compare finds out what has to change at or below a name in an older version:
// what was changed on this computer is taken as it is now, everything else as the
// older version brings it. It is what happens on the way to a newer version, too.
func compare(now, old version, name string) ([]change, error) {
	var sets [4]map[string]*entry
	names := map[string]bool{}
	brought := filepath.Join(old.dir, "usr/etc")
	for i, dir := range []string{now.etc, filepath.Join(now.dir, "usr/etc"), old.etc, brought} {
		if _, err := os.Stat(dir); err != nil {
			return nil, err
		}
		var err error
		if sets[i], err = files(dir, name); err != nil {
			return nil, err
		}
		for n := range sets[i] {
			names[n] = true
		}
	}
	is, shipped, was, brings := sets[0], sets[1], sets[2], sets[3]
	var changes []change
	for _, n := range slices.Sorted(maps.Keys(names)) {
		c := change{name: n, want: is[n], like: now.etc}
		if is[n].equal(shipped[n]) {
			c.want, c.like = brings[n], brought
		} else if is[n] != nil && (is[n].uid != 0 || is[n].gid != 0) && !is[n].same(was[n]) {
			// The numbers of the system's own accounts can differ between versions.
			return nil, fmt.Errorf("%s does not belong to root", n)
		}
		if c.want.equal(was[n]) {
			continue
		}
		if c.want != nil && was[n] != nil && was[n].label != nil {
			next := *c.want
			next.label = was[n].label
			c.want = &next
		}
		changes = append(changes, c)
	}
	return changes, nil
}

// same reports whether two entries belong to the same owner.
func (e *entry) same(o *entry) bool { return o != nil && e.uid == o.uid && e.gid == o.gid }

// autologin takes over who gets in without a password when the computer starts.
// The rest of that file says how the login screen starts, which is a matter of
// each version.
func autologin(now, old version) ([]change, error) {
	const name, section = "greetd/config.toml", "[initial_session]"
	is, err := look(filepath.Join(now.etc, name))
	if err != nil {
		return nil, err
	}
	was, err := look(filepath.Join(old.etc, name))
	if err != nil || was == nil {
		return nil, err
	}
	split := func(e *entry) (rest, session string) {
		if e == nil {
			return "", ""
		}
		in := false
		for line := range strings.Lines(string(e.data)) {
			if t := strings.TrimSpace(line); strings.HasPrefix(t, "[") {
				in = strings.HasPrefix(t, section)
			}
			if in {
				session += line
			} else {
				rest += line
			}
		}
		return rest, strings.TrimSpace(session)
	}
	_, session := split(is)
	rest, before := split(was)
	if session == before {
		return nil, nil
	}
	next := *was
	if session != "" {
		rest = strings.TrimRight(rest, "\n") + "\n\n" + session + "\n"
	}
	next.data = []byte(rest)
	return []change{{name: name, want: &next}}, nil
}

// tail marks a new file that has not taken the place of the old one yet.
const tail = ".hale-new"

func waiting(name string) string {
	return filepath.Join(filepath.Dir(name), "."+filepath.Base(name)+tail)
}

// apply carries out the changes in an /etc that is not in use. Everything that
// can go wrong does so before the first file takes its place.
func apply(etc string, changes []change) (err error) {
	if len(changes) == 0 {
		return nil
	}
	root, err := os.OpenRoot(etc) // links in there lead nowhere else
	if err != nil {
		return err
	}
	defer root.Close()
	var made []string // in case it has to be undone
	defer func() {
		for _, name := range slices.Backward(made) {
			if err != nil {
				_ = root.Remove(name)
			}
		}
	}()
	for _, c := range changes {
		if info, err := root.Lstat(c.name); err == nil && info.IsDir() {
			return fmt.Errorf("%s is a folder in the older version", c.name)
		}
		if c.want == nil {
			continue
		}
		if err := folders(root, etc, c.like, filepath.Dir(c.name), &made); err != nil {
			return err
		}
		made = append(made, waiting(c.name))
		if err := write(root, etc, waiting(c.name), c.want); err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
	}
	if err := flush(root); err != nil {
		return err
	}
	for _, c := range changes {
		if c.want == nil {
			err = root.Remove(c.name)
		} else {
			err = root.Rename(waiting(c.name), c.name)
		}
		if err != nil {
			return err
		}
	}
	return flush(root)
}

// flush makes sure that everything is on the disk.
func flush(root *os.Root) error {
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	return unix.Syncfs(int(d.Fd()))
}

// folders makes the folder for a file, as it is in the place where it comes from.
func folders(root *os.Root, etc, like, dir string, made *[]string) error {
	if dir == "." {
		return nil
	}
	if info, err := root.Stat(dir); err == nil && info.IsDir() {
		return nil
	}
	if err := folders(root, etc, like, filepath.Dir(dir), made); err != nil {
		return err
	}
	info, err := os.Lstat(filepath.Join(like, dir))
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	if err := root.Mkdir(dir, 0o700); err != nil {
		return err
	}
	*made = append(*made, dir)
	l, err := label(filepath.Join(like, dir))
	if err != nil {
		return err
	}
	return dress(root, etc, dir, &entry{mode: info.Mode(), uid: int(st.Uid), gid: int(st.Gid), label: l})
}

// write makes a new file or link. The content comes last: until then nobody but
// root could read it.
func write(root *os.Root, etc, name string, e *entry) error {
	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if e.mode&fs.ModeSymlink != 0 {
		if err := root.Symlink(string(e.data), name); err != nil {
			return err
		}
		return dress(root, etc, name, e)
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := dress(root, etc, name, e); err != nil {
		return err
	}
	if _, err := f.Write(e.data); err != nil {
		return err
	}
	return f.Close()
}

// dress gives a new file its owner, label and rights.
func dress(root *os.Root, etc, name string, e *entry) error {
	if err := root.Lchown(name, e.uid, e.gid); err != nil {
		return err
	}
	if e.label != nil {
		if err := unix.Lsetxattr(filepath.Join(etc, name), labels, e.label, 0); err != nil {
			return fmt.Errorf("label: %w", err)
		}
	}
	if e.mode&fs.ModeSymlink != 0 {
		return nil
	}
	return root.Chmod(name, e.mode.Perm()|e.mode&(fs.ModeSetgid|fs.ModeSticky|fs.ModeSetuid))
}
