package firstboot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/Hale-Linux/core/internal/mood"
)

// Account is the person's account.
type Account struct {
	Name, Home, Shell string
	UID, GID          uint32
}

// Accounts of people have numbers from here to there (/etc/login.defs).
const minUID, maxUID = 1000, 60000

const admins = "wheel"

// account creates the account, or completes one that was begun before the power
// went out.
func (s *Setup) account(ctx context.Context) (*Account, error) {
	u := &s.plan.User
	// Nothing else creates accounts now: a lock was left behind by an interrupted
	// attempt, and the tools would wait for a process that may have its number.
	for _, f := range []string{"passwd", "shadow", "group", "gshadow", "subuid", "subgid"} {
		if name := "etc/" + f + ".lock"; exists(s.path(name)) {
			if err := s.remove(name); err != nil {
				return nil, err
			}
		}
	}
	for _, f := range []string{"etc/subuid", "etc/subgid"} { // containers of a person need them
		if !exists(s.path(f)) {
			s.try(f, s.write(f, "", 0o644))
		}
	}
	a, err := s.lookup(u.Name)
	if err != nil {
		return nil, err
	}
	if a == nil {
		if a, err = s.create(ctx); err != nil {
			return nil, err
		}
	}
	if a.UID < minUID || a.UID > maxUID {
		return nil, errors.New("the name of the account belongs to the system")
	}
	if err := s.complete(ctx, a); err != nil {
		return nil, err
	}
	// So that the very first login screen is as dark or bright as the desktop.
	s.try("mood", s.write(filepath.Join(mood.Dir, a.Name), s.plan.Look+"\n", 0o644))
	if err := s.home(ctx, a); err != nil {
		return nil, err
	}
	return a, s.password(ctx)
}

func (s *Setup) create(ctx context.Context) (*Account, error) {
	u := s.plan.User
	shell := "/usr/bin/fish"
	if !isFile(s.path(shell)) {
		shell = "/bin/bash"
	}
	args := []string{"/usr/bin/useradd", "--no-create-home", "--home-dir", "/var/home/" + u.Name, "--shell", shell, "--groups", admins}
	if s.has("etc/group", u.Name) { // written before the power went out, the account was not
		args = append(args, "--gid", u.Name)
	}
	if u.FullName != "" {
		args = append(args, "--comment", u.FullName)
	}
	if err := s.must(ctx, Command{Args: append(args, u.Name)}); err != nil {
		return nil, fmt.Errorf("create the account: %w", err)
	}
	a, err := s.lookup(u.Name)
	if err == nil && a == nil {
		err = errors.New("the account was created but is not there")
	}
	return a, err
}

// complete adds what an interrupted attempt left out.
func (s *Setup) complete(ctx context.Context, a *Account) error {
	gid := strconv.FormatUint(uint64(a.GID), 10)
	own, wheel := false, false
	err := s.fields("etc/group", func(f []string) {
		if len(f) >= 4 {
			own = own || f[2] == gid
			wheel = wheel || f[0] == admins && slices.Contains(strings.Split(f[3], ","), a.Name)
		}
	})
	if err != nil {
		return err
	}
	if !own {
		if err := s.must(ctx, Command{Args: []string{"/usr/bin/groupadd", "--gid", gid, a.Name}}); err != nil {
			return fmt.Errorf("create the group: %w", err)
		}
	}
	if !wheel {
		if err := s.must(ctx, Command{Args: []string{"/usr/bin/usermod", "--append", "--groups", admins, a.Name}}); err != nil {
			return fmt.Errorf("make the person an administrator: %w", err)
		}
	}
	s.try("groups", s.shadowGroups(a.Name))
	for _, f := range []string{"etc/subuid", "etc/subgid"} {
		if !s.has(f, a.Name) {
			s.try("containers", s.numbers(f, a.Name))
		}
	}
	return nil
}

// shadowGroups brings gshadow to the state of the group file: the two are written
// one after the other. The tool for this (grpconv) would also throw out the
// groups that live in /usr/lib/group.
func (s *Setup) shadowGroups(name string) error {
	const file = "etc/gshadow"
	info, err := os.Stat(s.path(file))
	if os.IsNotExist(err) {
		return nil
	}
	old, readErr := os.ReadFile(s.path(file))
	if err := errors.Join(err, readErr); err != nil {
		return err
	}
	var lines []string
	own := false
	for line := range strings.Lines(string(old)) {
		f := strings.Split(strings.TrimRight(line, "\n"), ":")
		own = own || f[0] == name
		if f[0] == admins && len(f) == 4 && !slices.Contains(strings.Split(f[3], ","), name) {
			f[3] = strings.TrimPrefix(f[3]+","+name, ",")
		}
		lines = append(lines, strings.Join(f, ":")+"\n")
	}
	if !own {
		lines = append(lines, name+":!::\n")
	}
	if all := strings.Join(lines, ""); all != string(old) {
		return s.write(file, all, info.Mode().Perm())
	}
	return nil
}

// numbers gives the person a range of numbers for the people inside of their
// containers, as useradd does it (/etc/login.defs).
func (s *Setup) numbers(file, name string) error {
	const first, count = 524288, 65536
	next := uint64(first)
	old, err := os.ReadFile(s.path(file))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for line := range strings.Lines(string(old)) {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) != 3 {
			continue
		}
		from, fromErr := strconv.ParseUint(f[1], 10, 32)
		n, nErr := strconv.ParseUint(f[2], 10, 32)
		if fromErr == nil && nErr == nil {
			next = max(next, from+n)
		}
	}
	return s.write(file, fmt.Sprintf("%s%s:%d:%d\n", old, name, next, count), 0o644)
}

// home creates the folder of the person. Its own subvolume makes it possible to
// go back to a restore point. It gets its name when it is complete: what has the
// name is never touched again, as the person may have used it.
func (s *Setup) home(ctx context.Context, a *Account) error {
	dir := s.path(a.Home)
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			return errors.New("something else is in the place of the home folder")
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid == 0 {
			s.before()
			return errors.Join(os.Lchown(dir, int(a.UID), int(a.GID)), os.Chmod(dir, 0o700))
		}
		return nil
	}
	name := filepath.Join(filepath.Dir(a.Home), "."+a.Name+".new")
	next := s.path(name)
	s.before()
	if err := errors.Join(os.MkdirAll(filepath.Dir(dir), 0o755), os.RemoveAll(next)); err != nil {
		return err
	}
	made := errors.New("no subvolumes here")
	if s.Btrfs(filepath.Dir(dir)) {
		made = s.must(ctx, Command{Args: []string{"/usr/bin/btrfs", "subvolume", "create", name}})
	}
	if made != nil {
		s.before()
		if err := os.Mkdir(next, 0o700); err != nil {
			return err
		}
	}
	s.before()
	if err := errors.Join(os.Lchown(next, int(a.UID), int(a.GID)), os.Chmod(next, 0o700)); err != nil {
		return err
	}
	if isDir(s.path("etc/skel")) {
		// With the rights of the person, so that everything belongs to them.
		s.try("first files", s.must(ctx, Command{As: a, Args: []string{"/usr/bin/cp", "--recursive", "--no-dereference", "/etc/skel/.", name}}))
	}
	s.try("look", s.look(a, next))
	s.Sync()
	s.before()
	return os.Rename(next, dir)
}

// password hands the hash to the account and takes it out of the file.
func (s *Setup) password(ctx context.Context) error {
	u := &s.plan.User
	has := func(good func(hash string) bool) error {
		found := false
		err := s.fields("etc/shadow", func(f []string) {
			found = found || len(f) > 1 && f[0] == u.Name && good(f[1])
		})
		if err == nil && !found {
			err = errors.New("the account has no password")
		}
		return err
	}
	if u.PasswordHash == "" {
		// It was taken out before the power went out: then the account has it.
		return has(func(hash string) bool { return strings.HasPrefix(hash, "$") })
	}
	if err := s.must(ctx, Command{Args: []string{"/usr/bin/chpasswd", "--encrypted"}, Input: u.Name + ":" + u.PasswordHash + "\n"}); err != nil {
		return fmt.Errorf("set the password: %w", err)
	}
	// It would also be content with an empty line.
	if err := has(func(hash string) bool { return hash == u.PasswordHash }); err != nil {
		return fmt.Errorf("set the password: %w", err)
	}
	u.PasswordHash = ""
	return s.save()
}

func (s *Setup) lookup(name string) (*Account, error) {
	var a *Account
	err := s.fields("etc/passwd", func(f []string) {
		if len(f) < 7 || f[0] != name || a != nil {
			return
		}
		uid, uidErr := strconv.ParseUint(f[2], 10, 32)
		gid, gidErr := strconv.ParseUint(f[3], 10, 32)
		if uidErr == nil && gidErr == nil {
			a = &Account{Name: name, Home: f[5], Shell: f[6], UID: uint32(uid), GID: uint32(gid)}
		}
	})
	if err == nil && a != nil && !strings.HasPrefix(filepath.Clean(a.Home), "/var/home/") && a.UID >= minUID {
		err = errors.New("the account has its home folder in another place")
	}
	return a, err
}

func (s *Setup) has(file, name string) bool {
	found := false
	_ = s.fields(file, func(f []string) { found = found || f[0] == name })
	return found
}

// fields reads a file with fields between colons.
func (s *Setup) fields(file string, line func([]string)) error {
	raw, err := os.ReadFile(s.path(file))
	if err != nil {
		return err
	}
	for l := range strings.Lines(string(raw)) {
		line(strings.Split(strings.TrimRight(l, "\n"), ":"))
	}
	return nil
}
