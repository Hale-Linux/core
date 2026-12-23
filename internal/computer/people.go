package computer

import (
	"bufio"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/Hale-Linux/core/internal/action"
)

// People reads the accounts of this computer. The files are read every time:
// they are small, and an old answer about who administers it would be dangerous.
type People struct {
	Passwd, Group string // /etc/passwd and /etc/group
}

type account struct {
	name, home, shell string
	uid, gid          uint32
	groups            []uint32
	wheel             bool
}

// Person implements action.People.
func (p *People) Person(uid uint32) (action.Person, error) {
	a, err := p.account(uid)
	return action.Person{UID: a.uid, GID: a.gid, Name: a.name, Home: a.home}, err
}

// Admin reports whether a person administers the computer.
func (p *People) Admin(uid uint32) bool {
	a, err := p.account(uid)
	return err == nil && a.wheel
}

// self reports whether this process already has the rights of a person, as in
// tests. There is no way and no need to change to somebody else then.
func (p *People) self(uid uint32) bool { return uid != 0 && uint32(os.Getuid()) == uid }

func (p *People) account(uid uint32) (account, error) {
	var a account
	want := strconv.FormatUint(uint64(uid), 10)
	err := lines(p.Passwd, func(f []string) bool {
		if len(f) < 7 || f[2] != want {
			return true
		}
		gid, err := strconv.ParseUint(f[3], 10, 32)
		if err != nil || !strings.HasPrefix(f[5], "/") {
			return true
		}
		a = account{name: f[0], uid: uid, gid: uint32(gid), home: f[5], shell: f[6], groups: []uint32{uint32(gid)}}
		return false
	})
	if err != nil {
		return a, err
	}
	if a.name == "" {
		return a, fmt.Errorf("there is no account with the number %d", uid)
	}
	err = lines(p.Group, func(f []string) bool {
		if len(f) < 4 {
			return true
		}
		gid, err := strconv.ParseUint(f[2], 10, 32)
		if err != nil {
			return true
		}
		if slices.Contains(strings.Split(f[3], ","), a.name) && !slices.Contains(a.groups, uint32(gid)) {
			a.groups = append(a.groups, uint32(gid))
		}
		if f[0] == "wheel" {
			a.wheel = slices.Contains(a.groups, uint32(gid))
		}
		return true
	})
	return a, err
}

// lines reads a file with fields between colons until next says stop.
func lines(name string, next func([]string) bool) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if !next(strings.Split(s.Text(), ":")) {
			return nil
		}
	}
	return s.Err()
}
