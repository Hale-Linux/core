package action

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/restore"
	"github.com/Hale-Linux/core/internal/text"
)

func TestRestoreOrder(t *testing.T) {
	f := newFake(t)
	point1(f)
	_, p, err := plan(t, f, api.Request{Tool: toolSnapshots, Action: "rollback", Args: args{"snapshot_id": strings.ToLower(pointID)}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, p); err != nil {
		t.Fatal(err)
	}
	o, err := restore.Read(f.path(restore.File))
	if err != nil || filepath.Base(o.From) != pointID || filepath.Base(o.Home) != "deniz" || filepath.Dir(o.Keep) != filepath.Dir(o.From) {
		t.Errorf("got %+v, %v", o, err)
	}
	sentence(t, o.Done)
	sentence(t, o.Failed)
	// What is read later must not say "today".
	for _, s := range []text.T{p.Titles.Done, p.Titles.Failed, p.Titles.Refused, o.Done, o.Failed} {
		if strings.Contains(s.TR, "bugün") || strings.Contains(s.EN, "today") {
			t.Errorf("tomorrow this is wrong: %+v", s)
		}
	}
}

func TestTooManyRestorePoints(t *testing.T) {
	f := newFake(t)
	create := api.Request{Tool: toolSnapshots, Action: "create"}
	for range f.Policy.Snapshots.Keep {
		_, p, err := plan(t, f, create, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := do(t, p); err != nil {
			t.Fatal(err)
		}
	}
	var problem *Problem
	if _, _, err := plan(t, f, create, false); !errors.As(err, &problem) {
		t.Errorf("making many of them must not push out the good ones: %v", err)
	}
	later := f.Now().Add(young * 2)
	oldest := f.points(1000)[0].ID
	f.World.Now = func() time.Time { return later }
	_, p, err := plan(t, f, create, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, p); err != nil {
		t.Fatal(err)
	}
	have := f.points(1000)
	if len(have) != f.Policy.Snapshots.Keep || have[0].ID == oldest {
		t.Errorf("%d restore points, the oldest is %v", len(have), have[0].ID)
	}
}

func TestCompare(t *testing.T) {
	f := newFake(t)
	c := comparison{}
	out, _ := f.btrfs([]string{"receive", "--dump"})
	for line := range strings.Lines(out) {
		c.read(line)
	}
	want := changes{Added: []string{"Belgeler/yeni dosya.txt"}, Changed: []string{"notlar.txt"}, Deleted: []string{"eski.txt"}, Moved: []string{"a.txt → b.txt"}}
	if got := c.changes(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

// What a person knows comes before what apps keep, and caches are only counted.
func TestCompareMany(t *testing.T) {
	c := comparison{}
	for i := range 5000 {
		c.read(fmt.Sprintf("rename ./01K/o%d-1-0 dest=./01K/.cache/fish/%d.fish", i, i))
		c.read(fmt.Sprintf("rename ./01K/o%d-2-0 dest=./01K/.config/app/%d", i, i))
		c.read(fmt.Sprintf("write ./01K/.config/app/%d offset=0 len=1", i))
	}
	for i := range 60 {
		c.read(fmt.Sprintf("rename ./01K/o%d-3-0 dest=./01K/Resimler/%d.jpg", i, i))
		for n := range 3 { // one of them in several pieces
			c.read(fmt.Sprintf("write ./01K/Resimler/%d.jpg offset=%d len=1", i, n))
		}
	}
	got := c.changes()
	if len(got.Added) != mostNames || got.Added[0] != "Resimler/0.jpg" || got.Added[59] != "Resimler/59.jpg" || got.Added[60] != ".config/app/0" ||
		len(got.Changed) != 0 || got.More != 5060-mostNames || got.Caches != 5000 {
		t.Errorf("got %d added, first %q, %d changed, %d more, %d in caches", len(got.Added), got.Added[:min(3, len(got.Added))], len(got.Changed), got.More, got.Caches)
	}
	if len(c.seen) > 2*mostNames {
		t.Errorf("it remembers %d names", len(c.seen))
	}
}
