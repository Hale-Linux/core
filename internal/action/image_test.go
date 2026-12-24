package action

import (
	"testing"

	"github.com/Hale-Linux/core/internal/api"
)

// An update that came by itself and was not wanted does not come back by itself.
func TestUpdatesOnTheirOwn(t *testing.T) {
	upgrade := func(f *fake, uid uint32) *Plan {
		t.Helper()
		d, a, err := Resolve(api.Request{Tool: toolPackages, Action: "bootc_upgrade"}, false)
		if err != nil {
			t.Fatal(err)
		}
		p, err := d.Plan(t.Context(), f.World, Call{UID: uid, Admin: true, Args: a})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	const notWanted = "Sürüm 45.2 istenmemişti, kendiliğinden kurulmaz."
	f := newFake(t)
	f.file("var/lib/hale/journal.jsonl", "")
	f.image = "1///2"
	res, err := do(t, upgrade(f, 0))
	if err != nil || res.Back == nil {
		t.Fatal(res, err)
	}
	_, back, err := plan(t, f, *res.Back, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, back); err != nil {
		t.Fatal(err)
	}
	sentence(t, upgrade(f, 0).Nothing)
	if got := upgrade(f, 0).Nothing.TR; got != notWanted {
		t.Errorf("after the update was dropped: %q", got)
	}
	if got := upgrade(f, 1000).Nothing; !got.Empty() { // a person may change their mind
		t.Errorf("for a person: %q", got.TR)
	}
	if _, err := do(t, upgrade(f, 1000)); err != nil || unwanted(f.World) != "" {
		t.Errorf("%v, still dropped: %q", err, unwanted(f.World))
	}
	for image, want := range map[string]string{
		"1//2/2": notWanted, // went back from 2 to 1
		"1//2/3": "",        // something newer than that
		"2//1/3": "",
	} {
		f.image = image
		if got := upgrade(f, 0).Nothing.TR; got != want {
			t.Errorf("%s: %q, want %q", image, got, want)
		}
	}
	f.image = "2//1/3!"
	if upgrade(f, 0).Nothing.Empty() {
		t.Error("an update would push aside the version that somebody chose for the next start")
	}
}
