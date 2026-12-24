// Package grants keeps what a person allowed the widgets on their desktop. The files
// belong to root, because every program of a person can write into their home.
package grants

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	"github.com/Hale-Linux/core/internal/atomicfile"
	"github.com/Hale-Linux/core/internal/text"
)

// Dir is where the files are, below the root, one for each person by number.
const Dir = "var/lib/hale/widgets"

// People have numbers from here to there (/etc/login.defs).
const minUID, maxUID = 1000, 60000

// most is how many widgets of one person can have a grant.
const most = 64

// Grant is what one widget may do.
type Grant struct {
	Allows []string `json:"allows"`
	Title  text.T   `json:"title"`
	Time   int64    `json:"time"` // milliseconds since 1970
}

// Covers reports whether everything that is wished for was allowed.
func (g Grant) Covers(wishes []string) bool {
	return !slices.ContainsFunc(wishes, func(w string) bool { return !slices.Contains(g.Allows, w) })
}

// Keeper reads and writes the files.
type Keeper struct {
	Dir string
	// Changed is called after the grants of somebody changed.
	Changed func(uid uint32)
	mu      sync.Mutex
}

func (k *Keeper) file(uid uint32) string {
	return filepath.Join(k.Dir, strconv.FormatUint(uint64(uid), 10)+".json")
}

// read returns no grants for a file that cannot be understood: less is safe.
func (k *Keeper) read(uid uint32) (map[string]Grant, error) {
	all := map[string]Grant{}
	raw, err := os.ReadFile(k.file(uid))
	if errors.Is(err, os.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(raw, &all) != nil || all == nil {
		return map[string]Grant{}, nil
	}
	return all, nil
}

// All returns the grants of a person by the names of the widgets.
func (k *Keeper) All(uid uint32) (map[string]Grant, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.read(uid)
}

// Set allows a widget something, in place of what it was allowed before.
func (k *Keeper) Set(uid uint32, name string, g Grant) error {
	if uid < minUID || uid > maxUID {
		return errors.New("only a person can allow a widget something")
	}
	return k.change(uid, func(all map[string]Grant) (bool, error) {
		if _, ok := all[name]; !ok && len(all) >= most {
			return false, fmt.Errorf("more than %d widgets", most)
		}
		all[name] = g
		return true, nil
	})
}

// Drop takes back what a widget was allowed.
func (k *Keeper) Drop(uid uint32, name string) error {
	return k.change(uid, func(all map[string]Grant) (bool, error) {
		_, ok := all[name]
		delete(all, name)
		return ok, nil
	})
}

// Keep takes back everything from widgets that are not among names.
func (k *Keeper) Keep(uid uint32, names []string) error {
	return k.change(uid, func(all map[string]Grant) (bool, error) {
		before := len(all)
		for name := range all {
			if !slices.Contains(names, name) {
				delete(all, name)
			}
		}
		return len(all) != before, nil
	})
}

func (k *Keeper) change(uid uint32, do func(map[string]Grant) (bool, error)) error {
	changed, err := k.write(uid, do)
	if changed && err == nil && k.Changed != nil {
		k.Changed(uid)
	}
	return err
}

func (k *Keeper) write(uid uint32, do func(map[string]Grant) (bool, error)) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	all, err := k.read(uid)
	if err != nil {
		return false, err
	}
	if changed, err := do(all); !changed || err != nil {
		return false, err
	}
	if len(all) == 0 {
		return true, atomicfile.Remove(k.file(uid))
	}
	raw, err := json.Marshal(all)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(k.Dir, 0o700); err != nil {
		return false, err
	}
	return true, atomicfile.Write(k.file(uid), append(raw, '\n'), 0o600)
}
