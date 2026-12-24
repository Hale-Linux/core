package grants

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestGrants(t *testing.T) {
	told := 0
	k := &Keeper{Dir: filepath.Join(t.TempDir(), "widgets"), Changed: func(uint32) { told++ }}
	names := func(uid uint32) []string {
		t.Helper()
		all, err := k.All(uid)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for name, g := range all {
			out = append(out, name+" "+g.Allows[0])
		}
		slices.Sort(out)
		return out
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(names(1000)) != 0 {
		t.Error("something is allowed before anybody was asked")
	}
	must(k.Drop(1000, "saat"))
	must(k.Keep(1000, nil))
	if _, err := os.Stat(k.Dir); told != 0 || err == nil {
		t.Error("nothing changed, and something was written or told")
	}
	must(k.Set(1000, "saat", Grant{Allows: []string{"calendar", "media"}}))
	must(k.Set(1000, "saat", Grant{Allows: []string{"tasks"}}))
	must(k.Set(1000, "hava", Grant{Allows: []string{"weather"}}))
	must(k.Set(1001, "hava", Grant{Allows: []string{"media"}}))
	if got := names(1000); !slices.Equal(got, []string{"hava weather", "saat tasks"}) {
		t.Errorf("grants add up or are lost: %q", got)
	}
	for name, perm := range map[string]os.FileMode{"": 0o700, "1000.json": 0o600} {
		if info, err := os.Stat(filepath.Join(k.Dir, name)); err != nil || info.Mode().Perm() != perm {
			t.Errorf("%q: %v %v", name, info, err)
		}
	}
	must(k.Keep(1000, []string{"saat", "yok"}))
	if got := names(1000); !slices.Equal(got, []string{"saat tasks"}) {
		t.Errorf("%q", got)
	}
	must(k.Drop(1000, "saat"))
	if len(names(1000)) != 0 || len(names(1001)) != 1 {
		t.Error("the wrong one was dropped")
	}
	if told != 6 {
		t.Errorf("told %d times", told)
	}
	for _, uid := range []uint32{0, 999, 60001} {
		if k.Set(uid, "saat", Grant{}) == nil {
			t.Errorf("%d is a person", uid)
		}
	}
}

// What cannot be read allows nothing, and can be replaced.
func TestBrokenFile(t *testing.T) {
	k := &Keeper{Dir: t.TempDir()}
	for _, s := range []string{"", "{", "null", "[]", `{"saat":{"allows":"media"}}`} {
		if err := os.WriteFile(filepath.Join(k.Dir, "1000.json"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if all, err := k.All(1000); err != nil || len(all) != 0 {
			t.Errorf("%q: %v %v", s, all, err)
		}
		if err := k.Set(1000, "saat", Grant{Allows: []string{"media"}}); err != nil {
			t.Error(err)
		}
	}
	if (Grant{Allows: []string{"media"}}).Covers([]string{"media", "tasks"}) || !(Grant{}).Covers(nil) {
		t.Error("covers")
	}
}
