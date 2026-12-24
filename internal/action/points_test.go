package action

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/restore"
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

func TestReadDump(t *testing.T) {
	f := newFake(t)
	out, _ := f.btrfs([]string{"receive", "--dump"})
	want := changes{Added: []string{"Belgeler/yeni dosya.txt"}, Changed: []string{"notlar.txt"}, Deleted: []string{"eski.txt"}, Moved: []string{"a.txt → b.txt"}}
	if got := readDump(out); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}
