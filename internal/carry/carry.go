// Package carry keeps people and their settings the same in every version of the
// system that is on this computer. Each version has an /etc of its own, as it was
// when that version ran last: without this, going back to an older one would also
// bring back old passwords, people who were removed and rules that were changed.
//
// What it writes to is not in use: the /etc of the versions that do not run. If
// anything there or here is not as expected, nothing is written.
package carry

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// deployments is where the versions of the system live.
const deployments = "sysroot/ostree/deploy"

// settings are the files and folders below /etc that come along. What was changed
// on this computer is taken as it is now, also when it was removed. What nobody
// changed stays as each version brings it.
var settings = []string{
	"hale", // the rules, the mode, the first start
	"hostname", "hosts", "localtime", "locale.conf", "vconsole.conf", "X11/xorg.conf.d",
	"NetworkManager/system-connections", "firewalld",
	"plasmalogin.conf.d", "sudoers", "sudoers.d", "ssh",
	"crypttab", "fstab",
}

// version is one version of the system: where its files begin and where its /etc is.
type version struct{ dir, etc string }

// Name returns how ostree calls the folder of a version.
func Name(checksum string, serial int) string { return fmt.Sprintf("%s.%d", checksum, serial) }

// To carries people and settings of the version that runs into one other.
func To(root, name string) error {
	if name == "" || strings.Contains(name, "/") || strings.HasPrefix(name, ".") {
		return fmt.Errorf("not the name of a version: %q", name)
	}
	all, err := others(root)
	if err != nil {
		return err
	}
	for _, v := range all {
		if filepath.Base(v.dir) == name {
			return into(version{dir: root, etc: filepath.Join(root, "etc")}, v)
		}
	}
	return fmt.Errorf("there is no other version %s on this computer", name)
}

// Everywhere carries them into every other version, for whoever chooses one of
// them while the computer starts. It returns how many there are.
func Everywhere(root string) (int, error) {
	all, err := others(root)
	for _, v := range all {
		if problem := into(version{dir: root, etc: filepath.Join(root, "etc")}, v); problem != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", filepath.Base(v.dir), problem))
		}
	}
	return len(all), err
}

// others finds the versions that do not run. A new one that waits for the next
// start has no /etc yet: it gets one made of the present /etc.
func others(root string) ([]version, error) {
	here, err := os.Stat(filepath.Join(root, "etc"))
	if err != nil {
		return nil, err
	}
	found, err := filepath.Glob(filepath.Join(root, deployments, "*/deploy/*.*/etc"))
	if err != nil {
		return nil, err
	}
	var all []version
	runs := false
	for _, etc := range found {
		info, err := os.Lstat(etc)
		if err != nil {
			return nil, err
		}
		if os.SameFile(info, here) {
			runs = true
		} else if info.IsDir() {
			all = append(all, version{dir: filepath.Dir(etc), etc: etc})
		}
	}
	if !runs {
		return nil, errors.New("the version that runs is not among those on the disk")
	}
	return all, nil
}

// into does it: first everything is worked out, then written next to the old
// files, and only when all of it is there it takes their places.
func into(now, old version) error {
	unlock, err := lock(now.etc)
	if err != nil {
		return err
	}
	defer unlock()
	from, err := read(now)
	if err != nil {
		return fmt.Errorf("now: %w", err)
	}
	to, err := read(old)
	if err != nil {
		return fmt.Errorf("the older system: %w", err)
	}
	next, err := merge(from, to)
	if err != nil {
		return err
	}
	var changes []change
	for file := range tables {
		c, err := account(now, old, file, next.tables[file])
		if err != nil {
			return err
		}
		changes = append(changes, c...)
	}
	for _, name := range settings {
		c, err := compare(now, old, name)
		if err != nil {
			return err
		}
		changes = append(changes, c...)
	}
	c, err := autologin(now, old)
	if err != nil {
		return err
	}
	return apply(old.etc, append(changes, c...))
}

// read reads the accounts of a version.
func read(v version) (*accounts, error) {
	a := &accounts{tables: map[string]table{}, users: map[string]string{}, groups: map[string]string{}}
	for file := range tables {
		raw, err := os.ReadFile(filepath.Join(v.etc, file))
		if errors.Is(err, fs.ErrNotExist) && !slices.Contains(needed, file) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if a.tables[file], err = parse(file, raw); err != nil {
			return nil, err
		}
	}
	for file, numbers := range map[string]map[string]string{"passwd": a.users, "group": a.groups} {
		raw, err := os.ReadFile(filepath.Join(v.dir, "usr/lib", file))
		if err != nil {
			return nil, err
		}
		t, err := parse(file, raw)
		if err != nil {
			return nil, fmt.Errorf("usr/lib: %w", err)
		}
		for _, f := range t {
			numbers[f[0]] = f[2]
		}
	}
	return a, nil
}

// account makes the change of one of the files with the accounts. It keeps the
// owner, the rights and the label that the older version gave it.
func account(now, old version, file string, t table) ([]change, error) {
	is, err := look(filepath.Join(old.etc, file))
	if err != nil {
		return nil, err
	}
	want := is
	if is == nil {
		if len(t) == 0 {
			return nil, nil
		}
		if want, err = look(filepath.Join(now.etc, file)); err != nil {
			return nil, err
		}
	}
	if want == nil || !want.mode.IsRegular() {
		return nil, fmt.Errorf("%s is not a file", file)
	}
	next := *want
	next.data = t.bytes()
	if is.equal(&next) {
		return nil, nil
	}
	return []change{{name: file, want: &next}}, nil
}

// lock keeps the tools that change accounts away, the way they do it among
// themselves (lckpwdf).
func lock(etc string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(etc, ".pwd.lock"), os.O_CREATE|os.O_WRONLY|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	for range 100 {
		if err = unix.FcntlFlock(f.Fd(), unix.F_SETLK, &unix.Flock_t{Type: unix.F_WRLCK}); err == nil {
			return func() { f.Close() }, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	f.Close()
	return nil, fmt.Errorf("somebody else is changing the accounts: %w", err)
}
