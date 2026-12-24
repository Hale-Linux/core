package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
)

// A lock counts although it cannot be written down. As long as that is so haled
// stays and tries again, and says that a restart would undo it.
func TestLockThatCannotBeSaved(t *testing.T) {
	for name, lock := range map[string]func(b *bench){
		"the emergency brake": func(b *bench) {
			if err := b.Lockdown(t.Context(), person); err != nil {
				t.Error(err)
			}
		},
		"the setting": func(b *bench) {
			if a := b.mode(person, "locked"); a.Status != api.StatusOK {
				t.Errorf("got %+v", a)
			}
		},
	} {
		b := newBench(t)
		etc := filepath.Join(t.TempDir(), "etc")
		b.local = filepath.Join(etc, "policy.json")
		b.start()
		b.Times.Save = 20 * time.Millisecond
		if err := os.WriteFile(etc, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		lock(b)
		if e := b.Events(person, 1, 0)[0]; b.Mode() != policy.Locked || e.State != api.StateDone || e.Title.TR != "Memo kilitlendi" || e.Detail != action.Unsaved {
			t.Errorf("%s: %s, %+v", name, b.Mode(), e)
		}
		if a := b.send(memo, restart); a.Status != api.StatusDenied {
			t.Errorf("%s: it is locked: %+v", name, a)
		}
		eventually(t, "nothing else is left to do", func() bool {
			b.Engine.mu.Lock()
			defer b.Engine.mu.Unlock()
			clear(b.jobs)
			return true
		})
		if !b.Busy() {
			t.Errorf("%s: haled may leave and forget it", name)
		}
		if err := os.Remove(etc); err != nil {
			t.Fatal(err)
		}
		eventually(t, "it is saved", func() bool { return !b.Busy() })
		b.start()
		if b.Mode() != policy.Locked {
			t.Errorf("%s: after a restart it is %s", name, b.Mode())
		}
	}
}

// Nothing becomes milder that would be stricter again after a restart: then nobody
// knows what holds.
func TestMilderModeThatCannotBeSaved(t *testing.T) {
	b := newBench(t)
	etc := filepath.Join(t.TempDir(), "etc")
	b.local = filepath.Join(etc, "policy.json")
	b.start()
	if err := os.WriteFile(etc, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	b.mode(person, "autonomous")
	p := b.Pending(person)[0]
	b.approve(p)
	eventually(t, "it has failed", func() bool { return b.event(p.ID).State == api.StateFailed })
	if e := b.event(p.ID); b.Mode() != policy.Hybrid || e.Detail.TR != "Ayar kaydedilemedi, eskisi geçerli." {
		t.Errorf("%s, %+v", b.Mode(), e)
	}
}
