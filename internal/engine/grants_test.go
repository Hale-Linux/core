package engine

import (
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/worldtest"
)

func wishing(main, wish string) api.Request {
	r := widget(main)
	r.Args["files"] = strings.Replace(r.Args["files"], `"widget.json":"{}"`, `"widget.json":"{\"allows\":[\"`+wish+`\"]}"`, 1)
	return r
}

// A grant lasts, so the person is asked in every mode, by holding Enter. Taking it
// back is never asked about.
func TestGrantIsAskedForInEveryMode(t *testing.T) {
	b := newBench(t)
	grants := func() int {
		t.Helper()
		all, err := b.world.Grants.All(worldtest.Deniz)
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	for _, mode := range []string{"locked", "hybrid", "autonomous"} {
		if a := b.mode(person, mode); a.Status == api.StatusPending {
			b.approve(b.Pending(person)[0])
		}
		eventually(t, "the mode", func() bool { return string(b.Mode()) == mode })
		p := b.wants(memo, wishing(mode, "host:api.example.org"))
		if p.Needs != api.NeedsHold || !strings.Contains(p.Rows[1].Text.TR, "yalnızca api.example.org adresine") {
			t.Errorf("%s: %+v", mode, p)
		}
		if grants() != 0 {
			t.Fatalf("%s: allowed before the person was asked", mode)
		}
		b.approve(p)
		eventually(t, "the grant", func() bool { return b.event(p.ID).State == api.StateDone })
		if grants() != 1 || !strings.Contains(b.event(p.ID).Detail.EN, "api.example.org") {
			t.Errorf("%s: %d, %+v", mode, grants(), b.event(p.ID))
		}
		if a := b.send(memo, api.Request{Tool: "sys_kde_control", Action: "design_widget_revoke", Args: map[string]string{"name": "saat"}}); a.Status != api.StatusOK || grants() != 0 {
			t.Errorf("%s: taking it back: %+v", mode, a)
		}
	}
}

func TestNoGrantAfterNo(t *testing.T) {
	b := newBench(t)
	p := b.wants(memo, wishing("a", "calendar"))
	if err := b.Refuse(p.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the refusal", func() bool { return b.event(p.ID).State == api.StateRefused })
	if all, err := b.world.Grants.All(worldtest.Deniz); err != nil || len(all) != 0 || len(b.Done()) != 0 {
		t.Errorf("%v %v %q", all, err, b.Done())
	}
}
