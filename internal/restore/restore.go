// Package restore puts a home folder back to a restore point while the computer
// starts, before anybody uses it. The order survives in a file until it is done;
// a power cut at any moment only means that the next start goes on from there.
package restore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Hale-Linux/core/internal/atomicfile"
)

// File is where an order waits for the next start.
const File = "/var/lib/hale/restore.json"

// Order says which folder becomes what.
type Order struct {
	Home string `json:"home"` // the folder that goes back
	From string `json:"from"` // the restore point
	Keep string `json:"keep"` // where the present state is kept
}

func (o Order) check() error {
	for _, p := range []string{o.Home, o.From, o.Keep} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || strings.Count(p, "/") < 2 {
			return fmt.Errorf("not a usable folder: %q", p)
		}
	}
	if o.Home == o.From || o.Home == o.Keep || o.From == o.Keep {
		return errors.New("the three folders must be different")
	}
	return nil
}

// Schedule leaves an order for the next start, in place of an older one.
func Schedule(file string, o Order) error {
	if err := o.check(); err != nil {
		return err
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return atomicfile.Write(file, raw, 0o600)
}

// Read returns the order that waits, or fs.ErrNotExist.
func Read(file string) (Order, error) {
	var o Order
	raw, err := os.ReadFile(file)
	if err != nil {
		return o, err
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return o, err
	}
	return o, o.check()
}

// Run carries out the order, if there is one. snapshot makes a writable copy of
// a restore point; freeze makes a folder read-only.
func Run(ctx context.Context, file string, snapshot func(ctx context.Context, from, to string) error, freeze func(ctx context.Context, dir string) error) error {
	o, err := Read(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.Join(err, atomicfile.Remove(file)) // an order nobody can read must not stop every start
	}
	if !exists(o.From) {
		return giveUp(file, o, fmt.Errorf("the restore point %s is gone", o.From))
	}
	if !exists(o.Keep) && exists(o.Home) {
		if err := os.Rename(o.Home, o.Keep); err != nil {
			return giveUp(file, o, err)
		}
	}
	if !exists(o.Home) {
		if err := snapshot(ctx, o.From, o.Home); err != nil && !exists(o.Home) {
			return giveUp(file, o, err)
		}
	}
	return errors.Join(freeze(ctx, o.Keep), atomicfile.Remove(file))
}

// giveUp puts the present state back in place: that is better than no home at
// all. As long as there is none, the order stays and the next start tries again.
func giveUp(file string, o Order, why error) error {
	if !exists(o.Home) && exists(o.Keep) {
		why = errors.Join(why, os.Rename(o.Keep, o.Home))
	}
	if !exists(o.Home) {
		return why
	}
	return errors.Join(why, atomicfile.Remove(file))
}

func exists(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}
