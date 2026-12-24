package restore

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/text"
)

var errDisk = errors.New("the disk is full")

// folders is a place with a home, a restore point and an order.
func folders(t *testing.T) (file string, o Order) {
	t.Helper()
	dir := t.TempDir()
	o = Order{Home: filepath.Join(dir, "deniz"), From: filepath.Join(dir, "points", "7"), Keep: filepath.Join(dir, "points", "before")}
	for name, content := range map[string]string{o.Home: "now", o.From: "then"} {
		if err := errors.Join(os.MkdirAll(name, 0o700), os.WriteFile(filepath.Join(name, "letter"), []byte(content), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	file = filepath.Join(dir, "restore.json")
	if err := Schedule(file, o); err != nil {
		t.Fatal(err)
	}
	return file, o
}

func letter(dir string) string {
	raw, _ := os.ReadFile(filepath.Join(dir, "letter"))
	return string(raw)
}

// copyOf stands for a snapshot.
func copyOf(_ context.Context, from, to string) error { return os.CopyFS(to, os.DirFS(from)) }

func TestPowerCut(t *testing.T) {
	for name, before := range map[string]func(file string, o Order) error{
		"nothing done yet": func(string, Order) error { return nil },
		"the present state was put aside": func(_ string, o Order) error {
			return os.Rename(o.Home, o.Keep)
		},
		"everything but the order was done": func(_ string, o Order) error {
			return errors.Join(os.Rename(o.Home, o.Keep), copyOf(t.Context(), o.From, o.Home))
		},
	} {
		file, o := folders(t)
		if err := before(file, o); err != nil {
			t.Fatal(name, err)
		}
		frozen := ""
		told := []error{}
		do := Steps{copyOf, func(_ context.Context, dir string) error { frozen = dir; return nil }, func(_ Order, why error) error { told = append(told, why); return nil }}
		if err := Run(t.Context(), file, do); err != nil {
			t.Error(name, err)
		}
		if letter(o.Home) != "then" || letter(o.Keep) != "now" || letter(o.From) != "then" || frozen != o.Keep || len(told) != 1 || told[0] != nil {
			t.Errorf("%s: home %q, kept %q, frozen %q, told %v", name, letter(o.Home), letter(o.Keep), frozen, told)
		}
		// The next start does nothing.
		if _, err := Read(file); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the order is still there: %v", name, err)
		}
		if err := Run(t.Context(), file, Steps{}); err != nil {
			t.Error(name, err)
		}
	}
}

// Whatever goes wrong, the person has a home afterwards.
func TestNobodyLosesTheirHome(t *testing.T) {
	freeze := func(context.Context, string) error { return nil }
	fails := func(context.Context, string, string) error { return errDisk }
	for name, c := range map[string]struct {
		before   func(o Order) error
		snapshot func(context.Context, string, string) error
	}{
		"the snapshot fails":      {func(Order) error { return nil }, fails},
		"it fails after a cut":    {func(o Order) error { return os.Rename(o.Home, o.Keep) }, fails},
		"the point is gone":       {func(o Order) error { return os.Rename(o.From, o.From+"x") }, copyOf},
		"it is gone after a cut":  {func(o Order) error { return errors.Join(os.Rename(o.From, o.From+"x"), os.Rename(o.Home, o.Keep)) }, copyOf},
		"no place to put it away": {func(o Order) error { return os.Rename(filepath.Dir(o.From), o.From[:len(o.From)-2]+"x") }, copyOf},
	} {
		file, o := folders(t)
		if err := c.before(o); err != nil {
			t.Fatal(name, err)
		}
		told := []error{}
		if err := Run(t.Context(), file, Steps{c.snapshot, freeze, func(_ Order, why error) error { told = append(told, why); return nil }}); err == nil || len(told) != 1 || told[0] == nil {
			t.Errorf("%s: %v, told %v", name, err, told)
		}
		if letter(o.Home) != "now" {
			t.Errorf("%s: home %q", name, letter(o.Home))
		}
		if _, err := Read(file); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: every start would try again: %v", name, err)
		}
	}
}

// As long as a person has no home, every start tries again.
func TestOrderStaysWithoutAHome(t *testing.T) {
	freeze := func(context.Context, string) error { return nil }
	fails := func(context.Context, string, string) error { return errDisk }
	other, err := os.MkdirTemp("/dev/shm", "restore")
	if err != nil {
		t.Skip("there is no second file system: ", err)
	}
	t.Cleanup(func() { os.RemoveAll(other) })
	for name, keep := range map[string]string{
		"it cannot be moved back": other, // a folder does not move between file systems
		"it is gone as well":      filepath.Join(other, "nothing"),
	} {
		file, o := folders(t)
		o.Keep = keep
		if err := errors.Join(Schedule(file, o), os.RemoveAll(o.Home)); err != nil {
			t.Fatal(name, err)
		}
		told := 0
		tell := func(Order, error) error { told++; return nil }
		if err := Run(t.Context(), file, Steps{fails, freeze, tell}); err == nil || told != 0 {
			t.Errorf("%s: %v, told %d times that it is over", name, err, told)
		}
		if _, err := Read(file); err != nil {
			t.Errorf("%s: the order is gone: %v", name, err)
		}
		if err := Run(t.Context(), file, Steps{copyOf, freeze, tell}); err != nil || letter(o.Home) != "then" || told != 1 {
			t.Errorf("%s: at the next start: home %q, %v", name, letter(o.Home), err)
		}
	}
}

func TestOrdersAreChecked(t *testing.T) {
	file := filepath.Join(t.TempDir(), "restore.json")
	good := Order{Home: "/home/deniz", From: "/home/.hale/1", Keep: "/home/.hale/2"}
	for _, o := range []Order{{}, {Home: "home", From: good.From, Keep: good.Keep}, {Home: "/", From: good.From, Keep: good.Keep}, {Home: "/home/../etc", From: good.From, Keep: good.Keep},
		{Home: "/home", From: good.From, Keep: good.Keep}, {Home: good.Home, From: good.Home, Keep: good.Keep}, {Home: good.Home, From: good.From, Keep: good.From}} {
		if err := Schedule(file, o); err == nil {
			t.Errorf("%+v was accepted", o)
		}
	}
	if err := Schedule(file, good); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(file); err != nil || got != good {
		t.Errorf("got %+v, %v", got, err)
	}
	for _, bad := range []string{"", "{", `{"home":"/"}`} {
		if err := os.WriteFile(file, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Run(t.Context(), file, Steps{}); err == nil {
			t.Errorf("%q was carried out", bad)
		}
		if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%q stops every start", bad)
		}
	}
}

// Whoever reads the flow after the restart sees what became of it.
func TestWrite(t *testing.T) {
	book, err := journal.Open(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	o := Order{Event: "E", Done: text.New("Döndü", "Back"), Failed: text.New("Dönülemedi", "Not back")}
	ready := journal.Record{Event: api.Event{ID: "E", State: api.StateDone, Undo: api.UndoYes, Title: text.New("Hazır", "Ready")}, Back: &api.Request{Action: "undo_rollback"}}
	for name, c := range map[string]struct {
		order       Order
		before      string
		why         error
		title, undo string
	}{
		"it went back":           {o, api.StateDone, nil, "Döndü", api.UndoYes},
		"it did not":             {o, api.StateDone, errDisk, "Dönülemedi", api.UndoNo},
		"it was taken back":      {o, api.StateUndone, nil, "Hazır", api.UndoYes},
		"an order without words": {Order{Event: "E"}, api.StateDone, nil, "Hazır", api.UndoYes},
		"an unknown event":       {Order{Event: "X", Done: o.Done, Failed: o.Failed}, api.StateDone, nil, "Hazır", api.UndoYes},
	} {
		rec := ready
		rec.State = c.before
		if err := errors.Join(book.Put(rec), Write(book, c.order, c.why)); err != nil {
			t.Fatal(name, err)
		}
		got, _ := book.Get("E")
		if got.Title.TR != c.title || got.Undo != c.undo || (got.Back != nil) != (c.undo == api.UndoYes) {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}
