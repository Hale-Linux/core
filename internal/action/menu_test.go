package action

import (
	"os"
	"strings"
	"testing"
)

// wentBack is a computer on which the second version was not good.
func wentBack(d *disk) {
	d.server = "2"
	d.done(1000, "bootc_upgrade", nil)
	d.restart("")
	d.done(1000, "bootc_rollback", nil)
	d.restart("")
}

// comes is an update that nobody asked for.
func comes(d *disk, v string) {
	d.server = v
	d.done(0, "bootc_upgrade", nil)
}

// Whoever did not want a version gets the repaired one after it. bootc does not tell
// about that one together with the running version.
func TestTheVersionAfterTheUnwantedOne(t *testing.T) {
	cancelled := func(d *disk, v string) {
		d.server = v
		res := d.done(1000, "bootc_upgrade", nil)
		d.done(1000, "", res.Back)
	}
	for name, before := range map[string]func(*disk){
		"went back":            wentBack,
		"cancelled":            func(d *disk) { cancelled(d, "2") },
		"cancelled two":        func(d *disk) { cancelled(d, "2"); cancelled(d, "3") },
		"cancelled, restart":   func(d *disk) { cancelled(d, "2"); d.restart("") },
		"went back, cancelled": func(d *disk) { wentBack(d); cancelled(d, "3") },
		"only downloaded":      func(d *disk) { d.server = "2"; _, _ = d.bootc([]string{"upgrade", "--download-only"}); d.restart("") },
		"while another waits":  func(d *disk) { comes(d, "2") },
	} {
		t.Run(name, func(t *testing.T) {
			d := newDisk(t)
			before(d)
			if name != "only downloaded" {
				if p := d.ask(0, "bootc_upgrade", nil); p.Nothing.Empty() {
					t.Errorf("what nobody wanted comes back on its own: %+v", p.Rows)
				}
			}
			d.server = "4"
			if k := d.know(); k.Available == nil || k.Available.Version != "0.2.4" {
				t.Errorf("the new version was not found: %+v", k)
			}
			if p := d.ask(1000, "bootc_upgrade", nil); !p.Nothing.Empty() || !strings.Contains(p.Rows[0].Text.TR, "0.2.4") {
				t.Errorf("a person is asked about something else: %+v", p)
			}
			d.done(0, "bootc_upgrade", nil)
			runs := d.runs
			d.restart("")
			d.says("4 runs of 4 " + runs + `, staged ""`)
		})
	}
}

// The files that the real ostree leaves when an update was cancelled and the server
// has a later version: the running one does not know of it.
func TestWhatOstreeKeeps(t *testing.T) {
	f := newFake(t)
	if err := os.CopyFS(f.Root+"/sysroot/ostree/repo", os.DirFS("testdata/repo")); err != nil {
		t.Fatal(err)
	}
	f.image = "1///2"
	i, err := readImages(t.Context(), f.World)
	if err != nil {
		t.Fatal(err)
	}
	want := image{Name: "ghcr.io/hale-linux/hale:45", Version: "0.2.3", Time: "2026-12-26T01:00:00Z", Digest: "sha256:d442b68b07684673fc88038611ee40cde62dc66e542c47da52c4b2d4b24f866a"}
	if i.Newer == nil || *i.Newer != want {
		t.Errorf("got %+v, want %+v", i.Newer, want)
	}
}
