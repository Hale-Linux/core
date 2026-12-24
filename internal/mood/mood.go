// Package mood keeps for each account whether its desktop is dark or bright, where
// the login screen can read it: that one cannot look into anybody's home.
package mood

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/Hale-Linux/core/internal/atomicfile"
)

// Dir is where the files are, below the root. Each has the name of an account.
const Dir = "var/lib/hale/mood"

// People have numbers from here to there (/etc/login.defs).
const minUID, maxUID = 1000, 60000

// Errors that are the fault of whoever calls.
var (
	ErrWord   = errors.New("a mood is night, day or auto")
	ErrNobody = errors.New("only a person with an account that can log in has a mood")
)

// login is a name that can become the name of a file.
var login = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,254}$`)

// Keeper writes the files. Only root may write into Dir.
type Keeper struct {
	Dir            string
	Passwd, Shadow string // /etc/passwd and /etc/shadow
	mu             sync.Mutex
}

// Set writes down the mood of the person with this number.
func (k *Keeper) Set(uid uint32, word string) error {
	if !slices.Contains([]string{"night", "day", "auto"}, word) {
		return ErrWord
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	name, known, err := k.person(uid)
	if err != nil {
		return err
	}
	if err := k.folder(); err != nil {
		return err
	}
	file := filepath.Join(k.Dir, name)
	if says(file, word) {
		return nil
	}
	if err := atomicfile.Write(file, []byte(word+"\n"), 0o644); err != nil {
		return err
	}
	return k.tidy(known)
}

// folder makes the folder, and sure that it is one and not a way to another.
func (k *Keeper) folder() error {
	if err := os.Mkdir(k.Dir, 0o755); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat(k.Dir)
	switch {
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("%s is not a folder", k.Dir)
	case info.Mode().Perm() != 0o755: // the umask took something away
		return os.Chmod(k.Dir, 0o755)
	}
	return nil
}

// says reports whether a file is there as it should be.
func says(file, word string) bool {
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o644 || info.Size() != int64(len(word)+1) {
		return false
	}
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	have := make([]byte, len(word)+1)
	n, _ := f.Read(have)
	return string(have[:n]) == word+"\n"
}

// person returns the name that belongs to a number, and all names there are.
func (k *Keeper) person(uid uint32) (name string, known map[string]bool, err error) {
	known = map[string]bool{}
	if uid < minUID || uid > maxUID {
		return "", nil, ErrNobody
	}
	want, shell := strconv.FormatUint(uint64(uid), 10), ""
	if err := fields(k.Passwd, func(f []string) {
		if len(f) < 7 {
			return
		}
		known[f[0]] = true
		if name == "" && f[2] == want {
			name, shell = f[0], filepath.Base(f[6])
		}
	}); err != nil {
		return "", nil, err
	}
	if !login.MatchString(name) || shell == "nologin" || shell == "false" {
		return "", nil, ErrNobody
	}
	open := false
	if err := fields(k.Shadow, func(f []string) {
		if len(f) > 1 && f[0] == name {
			open = !strings.HasPrefix(f[1], "!") && !strings.HasPrefix(f[1], "*")
		}
	}); err != nil {
		return "", nil, err
	}
	if !open {
		return "", nil, ErrNobody
	}
	return name, known, nil
}

// tidy removes the files of accounts that are gone.
func (k *Keeper) tidy(known map[string]bool) error {
	files, err := os.ReadDir(k.Dir)
	if err != nil {
		return err
	}
	for _, f := range files {
		if name := f.Name(); login.MatchString(name) && !known[name] && !f.IsDir() {
			err = errors.Join(err, atomicfile.Remove(filepath.Join(k.Dir, name)))
		}
	}
	return err
}

// fields reads a file with fields between colons.
func fields(name string, line func([]string)) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line(strings.Split(s.Text(), ":"))
	}
	return s.Err()
}
