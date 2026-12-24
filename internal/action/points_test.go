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
	"github.com/Hale-Linux/core/internal/policy"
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

// made makes a restore point and returns the request that takes it back.
func made(t *testing.T, f *fake) *api.Request {
	t.Helper()
	_, p, err := plan(t, f, api.Request{Tool: toolSnapshots, Action: "create"}, false)
	if err != nil {
		t.Fatal(err)
	}
	res, err := do(t, p)
	if err != nil {
		t.Fatal(err)
	}
	return res.Back
}

// Making many restore points must not push out the good ones, however old they are.
func TestNoRoomForRestorePoints(t *testing.T) {
	f := newFake(t)
	create := api.Request{Tool: toolSnapshots, Action: "create"}
	for range f.Policy.Snapshots.Keep - 1 {
		made(t, f)
	}
	_, first, err := plan(t, f, create, false)
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := plan(t, f, create, false) // both see one free place
	if err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, first); err != nil {
		t.Fatal(err)
	}
	var full *Problem
	if _, err := do(t, second); !errors.As(err, &full) {
		t.Errorf("one more than there is room for: %v", err)
	}
	before := f.points(1000)
	later := f.Now().Add(300 * 24 * time.Hour)
	f.World.Now = func() time.Time { return later }
	if _, _, err := plan(t, f, create, false); !errors.As(err, &full) {
		t.Errorf("an old one was given up: %v", err)
	}
	sentence(t, full.Text)
	if now := f.points(1000); !reflect.DeepEqual(now, before) || len(now) != f.Policy.Snapshots.Keep {
		t.Errorf("%d restore points, there were %d", len(now), len(before))
	}
	_, p, err := plan(t, f, api.Request{Tool: toolSnapshots, Action: "delete", Args: args{"snapshot_id": before[3].ID}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, p); err != nil {
		t.Fatal(err)
	}
	made(t, f)
}

// Deleting one is final, so it is asked about. Only what somebody made a moment ago
// can be taken back like any other change.
func TestDeletingRestorePoints(t *testing.T) {
	f := newFake(t)
	tier := func(id string, undoes bool) policy.Tier {
		t.Helper()
		d, a, err := Resolve(api.Request{Tool: toolSnapshots, Action: "delete", Args: args{"snapshot_id": id}}, false)
		if err != nil {
			t.Fatal(err)
		}
		p, err := d.Plan(t.Context(), f.World, Call{UID: 1000, Admin: true, Args: a, Undoes: undoes})
		if err != nil {
			t.Fatal(err)
		}
		if p.Undo.Possible {
			t.Error("this cannot be undone")
		}
		sentences(t, p)
		return d.TierOf(f.Policy, p)
	}
	id := made(t, f).Args["snapshot_id"]
	start := f.Now()
	at := func(d time.Duration) { f.World.Now = func() time.Time { return start.Add(d) } }
	for _, c := range []struct {
		what   string
		undoes bool
		after  time.Duration
		want   policy.Tier
	}{
		{"it was made a moment ago", true, 9 * time.Minute, policy.Session},
		{"nobody made it with this request", false, time.Minute, policy.Critical},
		{"it is older", true, 10 * time.Minute, policy.Critical},
		{"the clock went back", true, -time.Second, policy.Critical},
	} {
		at(c.after)
		if got := tier(id, c.undoes); got != c.want {
			t.Errorf("%s: %s, want %s", c.what, got, c.want)
		}
	}
	at(time.Minute)
	made(t, f)
	if got := tier(id, true); got != policy.Critical {
		t.Errorf("there is a newer one: %s", got)
	}
	// Whoever makes the rules milder on this computer does not make this milder.
	f.Policy.Tiers = map[string]policy.Tier{toolSnapshots + ".delete": policy.Session}
	if got := tier(id, false); got != policy.Critical {
		t.Errorf("a setting made it %s", got)
	}
}

// A home folder that is about to go back needs its restore point until then.
func TestRestorePointInUse(t *testing.T) {
	f := newFake(t)
	id := made(t, f).Args["snapshot_id"]
	remove := api.Request{Tool: toolSnapshots, Action: "delete", Args: args{"snapshot_id": id}}
	_, early, err := plan(t, f, remove, false)
	if err != nil {
		t.Fatal(err)
	}
	_, p, err := plan(t, f, api.Request{Tool: toolSnapshots, Action: "rollback", Args: args{"snapshot_id": id}}, false)
	if err != nil {
		t.Fatal(err)
	}
	chosen, err := do(t, p)
	if err != nil {
		t.Fatal(err)
	}
	var used *Problem
	if _, _, err := plan(t, f, remove, false); !errors.As(err, &used) {
		t.Fatalf("it can go although it is needed: %v", err)
	}
	sentence(t, used.Text)
	if _, err := do(t, early); !errors.As(err, &used) {
		t.Errorf("what was agreed to before still deletes it: %v", err)
	}
	if len(f.points(1000)) != 1 {
		t.Fatal("it is gone")
	}
	// Called off, it can go. A choice that comes too late finds nothing.
	_, off, err := plan(t, f, *chosen.Back, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, off); err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, early); err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, p); err == nil {
		t.Error("the home folder shall go back to a point that is gone")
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
