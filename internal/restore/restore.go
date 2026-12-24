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

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/atomicfile"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/text"
)

// File is where an order waits for the next start.
const File = "/var/lib/hale/restore.json"

// Order says which folder becomes what.
type Order struct {
	Home string `json:"home"` // the folder that goes back
	From string `json:"from"` // the restore point
	Keep string `json:"keep"` // where the present state is kept

	Event  string `json:"event,omitempty"` // the event that announced it
	Done   text.T `json:"done,omitzero"`   // the title of the event when it went back
	Failed text.T `json:"failed,omitzero"` // and when it did not
}

// Steps is what Run needs to be able to do.
type Steps struct {
	Snapshot func(ctx context.Context, from, to string) error // makes a writable copy of a restore point
	Freeze   func(ctx context.Context, dir string) error      // makes a folder read-only
	// Tell hears how it ended before the order goes: why is nil when the home folder
	// went back. After a power cut it may hear it once more.
	Tell func(o Order, why error) error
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

// Run carries out the order, if there is one.
func Run(ctx context.Context, file string, do Steps) error {
	o, err := Read(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.Join(err, atomicfile.Remove(file)) // an order nobody can read must not stop every start
	}
	if !exists(o.From) {
		return giveUp(file, o, do, fmt.Errorf("the restore point %s is gone", o.From))
	}
	if !exists(o.Keep) && exists(o.Home) {
		if err := os.Rename(o.Home, o.Keep); err != nil {
			return giveUp(file, o, do, err)
		}
	}
	if !exists(o.Home) {
		if err := do.Snapshot(ctx, o.From, o.Home); err != nil && !exists(o.Home) {
			return giveUp(file, o, do, err)
		}
	}
	return errors.Join(do.Freeze(ctx, o.Keep), do.Tell(o, nil), atomicfile.Remove(file))
}

// giveUp puts the present state back in place: that is better than no home at
// all. As long as there is none, the order stays and the next start tries again.
func giveUp(file string, o Order, do Steps, why error) error {
	if !exists(o.Home) && exists(o.Keep) {
		why = errors.Join(why, os.Rename(o.Keep, o.Home))
	}
	if !exists(o.Home) {
		return why
	}
	return errors.Join(why, do.Tell(o, why), atomicfile.Remove(file))
}

// Write puts how it ended into the event that announced it.
func Write(book *journal.Journal, o Order, why error) error {
	rec, ok := book.Get(o.Event)
	if !ok || rec.State != api.StateDone || o.Done.Empty() || o.Failed.Empty() {
		return nil
	}
	if why == nil {
		rec.Title, rec.Detail = o.Done, text.New("Önceki hâli de duruyor.", "How it was before is kept, too.")
	} else {
		rec.State, rec.Undo, rec.Back = api.StateFailed, api.UndoNo, nil
		rec.Title, rec.Detail = o.Failed, text.New("Ev klasörün olduğu gibi duruyor.", "Your home folder is as it was.")
	}
	return book.Put(rec)
}

func exists(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}
