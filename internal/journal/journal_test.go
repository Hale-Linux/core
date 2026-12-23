package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/text"
)

func all(Record) bool { return true }

func rec(n int, state string) Record {
	return Record{Event: api.Event{ID: fmt.Sprintf("E%05d", n), Time: int64(1000 + n), Actor: api.ActorMemo, UID: 1000,
		Tool: "sys_systemd_manage", Action: "restart", Title: text.New("Bluetooth yeniden başlatıldı", "Bluetooth restarted"),
		State: state, Undo: api.UndoNo}}
}

func reopen(t *testing.T, dir string, limit int64) *Journal {
	t.Helper()
	j, err := Open(dir, limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	return j
}

func put(t *testing.T, j *Journal, r Record) {
	t.Helper()
	if err := j.Put(r); err != nil {
		t.Fatal(err)
	}
}

func TestLastLineCounts(t *testing.T) {
	dir := t.TempDir()
	j := reopen(t, dir, 1<<20)
	put(t, j, rec(1, api.StateRunning))
	put(t, j, rec(2, api.StateDone))
	put(t, j, rec(1, api.StateDone))
	for _, j := range []*Journal{j, reopen(t, dir, 1<<20)} {
		got := j.List(10, 0, all)
		if len(got) != 2 || got[0].ID != "E00002" || got[1].State != api.StateDone {
			t.Fatalf("got %+v", got)
		}
		if got := j.List(10, 1002, all); len(got) != 1 || got[0].ID != "E00001" {
			t.Fatalf("before: got %+v", got)
		}
	}
	info, err := os.Stat(filepath.Join(dir, "journal.jsonl"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("only root may read the journal: %v %v", info.Mode(), err)
	}
}

// A power cut can leave half a line at the end and rubbish in the middle.
func TestTornLines(t *testing.T) {
	dir := t.TempDir()
	j := reopen(t, dir, 1<<20)
	put(t, j, rec(1, api.StateDone))
	put(t, j, rec(2, api.StateRunning))
	j.Close()
	name := filepath.Join(dir, "journal.jsonl")
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	first, second, _ := strings.Cut(string(raw), "\n")
	for _, cut := range []int{1, 10, len(second) - 1} {
		damaged := first + "\n\x00\x00\x00{\n" + strings.Repeat("x", maxLine+10) + "\n" + second[:cut]
		if err := os.WriteFile(name, []byte(damaged), 0o600); err != nil {
			t.Fatal(err)
		}
		j := reopen(t, dir, 1<<20)
		if got := j.List(10, 0, all); len(got) != 1 || got[0].ID != "E00001" {
			t.Fatalf("cut at %d: got %+v", cut, got)
		}
		put(t, j, rec(3, api.StateDone))
		j.Close()
		if got := reopen(t, dir, 1<<20).List(10, 0, all); len(got) != 2 || got[0].ID != "E00003" {
			t.Fatalf("cut at %d: what was written afterwards is lost: %+v", cut, got)
		}
	}
}

func TestSettle(t *testing.T) {
	dir := t.TempDir()
	j := reopen(t, dir, 1<<20)
	put(t, j, rec(1, api.StateRunning))
	put(t, j, rec(2, api.StateWaiting))
	put(t, j, rec(3, api.StateDone))
	j.Close() // as if the service had been killed

	j = reopen(t, dir, 1<<20)
	if n, err := j.Settle(); n != 2 || err != nil {
		t.Fatalf("settled %d, %v", n, err)
	}
	for id, state := range map[string]string{"E00001": api.StateFailed, "E00002": api.StateRefused, "E00003": api.StateDone} {
		r, ok := j.Get(id)
		if !ok || r.State != state {
			t.Errorf("%s: %s, want %s", id, r.State, state)
		}
		if state != api.StateDone && r.Detail.Empty() {
			t.Errorf("%s: no sentence says why", id)
		}
	}
	if n, _ := j.Settle(); n != 0 {
		t.Error("a second time there is nothing to do")
	}
}

func TestRotation(t *testing.T) {
	dir := t.TempDir()
	j := reopen(t, dir, 20<<10)
	open := rec(0, api.StateRunning)
	put(t, j, open)
	const n = 400
	for i := 1; i <= n; i++ {
		put(t, j, rec(i, api.StateDone))
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != files {
		t.Fatalf("got %v files, want %d", entries, files)
	}
	for _, e := range entries {
		if info, _ := e.Info(); info.Size() > 20<<10 {
			t.Errorf("%s has %d bytes", e.Name(), info.Size())
		}
	}
	if len(j.recent) > inMind {
		t.Errorf("%d records in memory", len(j.recent))
	}
	for _, j := range []*Journal{j, reopen(t, dir, 20<<10)} {
		if r, ok := j.Get(open.ID); !ok || r.State != api.StateRunning {
			t.Error("work that is still running must not be lost with the oldest file")
		}
		got := j.List(1000, 0, func(r Record) bool { return r.ID != open.ID })
		for i, r := range got {
			if want := fmt.Sprintf("E%05d", n-i); r.ID != want {
				t.Fatalf("at %d: %s, want %s", i, r.ID, want)
			}
		}
		if len(got) < 60 {
			t.Errorf("only %d events are left", len(got))
		}
		if old := got[len(got)-1]; true {
			if r, ok := j.Get(old.ID); !ok || r.ID != old.ID {
				t.Error("an old event must be found in the files")
			}
		}
	}
	if _, ok := j.Get("nothing"); ok {
		t.Error("found an event that does not exist")
	}
}

func TestManyWriters(t *testing.T) {
	dir := t.TempDir()
	j := reopen(t, dir, 1<<20)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 10 {
				r := rec(0, api.StateDone)
				r.ID = id.New()
				if err := j.Put(r); err != nil {
					t.Error(err)
				}
				j.List(5, 0, all)
			}
		})
	}
	wg.Wait()
	if got := reopen(t, dir, 1<<20).List(1000, 0, all); len(got) != 80 {
		t.Errorf("got %d events, want 80", len(got))
	}
}

func TestPutRefusesNonsense(t *testing.T) {
	j := reopen(t, t.TempDir(), 1<<20)
	if err := j.Put(Record{}); err == nil {
		t.Error("a record without id was accepted")
	}
	long := rec(1, api.StateDone)
	long.Reason = strings.Repeat("x", maxLine)
	if err := j.Put(long); err == nil {
		t.Error("a record that could not be read back was accepted")
	}
	j.Close()
	if err := j.Put(rec(2, api.StateDone)); err == nil {
		t.Error("a closed journal must say so")
	}
}
