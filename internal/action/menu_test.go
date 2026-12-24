package action

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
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
		"from the boot menu":   func(d *disk) { comes(d, "2"); d.restart("1") },
		"only downloaded":      func(d *disk) { d.server = "2"; _, _ = d.bootc([]string{"upgrade", "--download-only"}); d.restart("") },
		"while another waits":  func(d *disk) { comes(d, "2") },
		"went back from both": func(d *disk) {
			comes(d, "2")
			d.restart("")
			comes(d, "3")
			d.done(1000, "bootc_rollback", nil)
			d.restart("")
		},
		"stayed without both": func(d *disk) { comes(d, "2"); d.restart("1"); comes(d, "3"); d.done(1000, "bootc_rollback", nil) },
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

// Somebody started the version before from the boot menu. The newer one is still the
// first, so nobody chose to go back: it comes again with the next restart, unless the
// person stays.
func TestOlderVersionFromTheBootMenu(t *testing.T) {
	start := func() (*disk, *api.Request) {
		d := newDisk(t)
		d.server = "2"
		undo := d.done(1000, "bootc_upgrade", nil).Back
		d.restart("1")
		return d, undo
	}
	d, _ := start()
	k := d.know()
	if k.Running.Version != "0.2.1" || k.Next == nil || k.Next.Version != "0.2.2" || k.Previous != nil || k.Available != nil || k.GoesBack || !k.Returns {
		t.Errorf("got %+v", k)
	}
	const comesBack = "Önceki sürüm çalışıyor. Bilgisayarı yeniden başlatınca sürüm 0.2.2 yine açılır."
	if got := d.done(1000, "bootc_check", nil).Detail.TR; got != comesBack {
		t.Errorf("looking says %q", got)
	}
	for _, uid := range []uint32{0, 1000} {
		if got := d.ask(uid, "bootc_upgrade", nil).Nothing.TR; got != comesBack {
			t.Errorf("the update says %q", got)
		}
	}

	// Going back, cancelling and undoing the update all mean the same here.
	for name, stay := range map[string]func(d *disk, undo *api.Request) Result{
		"going back": func(d *disk, _ *api.Request) Result { return d.done(1000, "bootc_rollback", nil) },
		"undoing":    func(d *disk, undo *api.Request) Result { return d.done(1000, "", undo) },
	} {
		d, undo := start()
		res := stay(d, undo)
		if d.says(`1 runs of 1 2, staged ""`); res.Detail.TR != "Bilgisayar sürüm 0.2.1 ile devam ediyor." || len(d.f.carried) != 0 {
			t.Errorf("%s says %q, carried %v", name, res.Detail.TR, d.f.carried)
		}
		if k := d.know(); k.Next != nil || k.Previous == nil || k.Previous.Version != "0.2.2" || k.GoesBack || k.Returns {
			t.Errorf("after %s: %+v", name, k)
		}
		if d.ask(0, "bootc_upgrade", nil).Nothing.Empty() {
			t.Errorf("after %s the newer one comes back on its own", name)
		}
		// Whoever changes their mind gets the newer one with the settings of now.
		d.done(1000, "", res.Back)
		if d.says(`1 runs of 2 1, staged ""`); !slices.Equal(d.f.carried, []string{strings.Repeat("2", 64) + ".0"}) {
			t.Errorf("after changing one's mind: carried %v", d.f.carried)
		}
	}

	// Things to undo from before that are so already, or cannot be done from here.
	back := func(action, v string) *api.Request {
		return &api.Request{Tool: toolPackages, Action: action, Args: args{"digest": "sha256:" + strings.Repeat(v, 64)}}
	}
	if got := d.ask(1000, "", back("bootc_undo_rollback", "2")).Nothing.TR; got != "Zaten öyle." {
		t.Errorf("the newer one as the next one: %q", got)
	}
	if _, p, err := plan(t, d.f, *back("bootc_undo_upgrade", "1"), true); err == nil || !strings.Contains(err.Error(), "There is no previous version") {
		t.Errorf("undoing the update to the version that runs: %+v, %v", p, err)
	}
	d.done(1000, "", back("bootc_undo_rollback", "1"))
	d.says(`1 runs of 1 2, staged ""`)

	// An update that is made here and dropped again leaves the disk as good as it was.
	d, _ = start()
	d.server = "3"
	res := d.done(1000, "bootc_upgrade", nil)
	d.says(`1 runs of 2 1, staged "3"`)
	if k := d.know(); k.Next == nil || k.Next.Version != "0.2.3" || k.Previous != nil || k.GoesBack || k.Returns {
		t.Errorf("with an update that waits: %+v", k)
	}
	d.done(1000, "", res.Back)
	d.says(`1 runs of 1 2, staged ""`)
}

// Going back and taking that back leaves everything as it was, also the update that
// waited. Whoever went back and wants the newer one again does not go back once more.
func TestChangingOnesMind(t *testing.T) {
	d := newDisk(t)
	comes(d, "2")
	d.restart("")
	comes(d, "3")
	res := d.done(1000, "bootc_rollback", nil)
	d.says(`2 runs of 1 2, staged ""`)
	d.done(1000, "", res.Back)
	comes(d, "3")
	d.says(`2 runs of 2 1, staged "3"`)

	d = newDisk(t)
	wentBack(d)
	p := d.ask(1000, "bootc_rollback", nil)
	if got := p.Titles.Done.TR + " " + p.Rows[1].Text.TR; got != "Sürüm 0.2.2 seçildi Dosyaların, uygulamaların, parolan ve ayarların kalır. Bilgisayarı yeniden başlatınca geçer." {
		t.Errorf("the newer one again: %s", got)
	}
	d.done(1000, "bootc_rollback", nil)
	d.restart("")
	d.says(`2 runs of 2 1, staged ""`)
}

// Somebody goes back and then asks for an update after all. The update starts next, and
// nobody is told that the previous version does.
func TestAnUpdateOnTopOfGoingBack(t *testing.T) {
	start := func() (*disk, *api.Request) {
		d := newDisk(t)
		comes(d, "2")
		d.restart("")
		undo := d.done(1000, "bootc_rollback", nil).Back
		d.server = "3"
		d.done(1000, "bootc_upgrade", nil)
		d.says(`2 runs of 1 2, staged "3"`)
		return d, undo
	}
	drops := func(p *Plan) bool { return slices.Contains(p.Rows, dropsUpdate) }
	d, _ := start()
	if k := d.know(); k.GoesBack || k.Next == nil || k.Next.Version != "0.2.3" || k.Previous == nil || k.Previous.Version != "0.2.1" {
		t.Errorf("got %+v", k)
	}
	if p := d.ask(1000, "bootc_rollback", nil); !p.Nothing.Empty() || !drops(p) {
		t.Fatalf("going back once more: %q, %+v", p.Nothing.TR, p.Rows)
	}
	d.done(1000, "bootc_rollback", nil)
	d.says(`2 runs of 1 2, staged ""`)
	if k := d.know(); !k.GoesBack || k.Next != nil {
		t.Errorf("after going back once more: %+v", k)
	}
	if d.ask(0, "bootc_upgrade", nil).Nothing.Empty() {
		t.Error("the update that was dropped comes back on its own")
	}

	d, undo := start()
	if p := d.ask(1000, "", undo); !drops(p) {
		t.Errorf("nobody says that the update is dropped: %+v", p.Rows)
	}
	d.done(1000, "", undo)
	d.says(`2 runs of 2 1, staged ""`)
}

// A version that somebody chose for the next start stays on the disk when an update
// on top of it is dropped, and when the server hands out something else.
func TestDroppingKeepsTheOtherVersion(t *testing.T) {
	d := newDisk(t)
	d.server = "2"
	d.done(0, "bootc_upgrade", nil)
	d.restart("")
	d.done(1000, "bootc_rollback", nil)
	d.server = "3"
	res := d.done(1000, "bootc_upgrade", nil)
	d.done(1000, "", res.Back)
	d.says(`2 runs of 2 1, staged ""`)

	d.restart("1")
	d.done(1000, "bootc_rollback", nil)
	d.restart("2")
	p := d.ask(1000, "bootc_upgrade", nil)
	d.server = "4"
	if _, err := do(t, p); err == nil || !strings.Contains(err.Error(), "Another version has come") {
		t.Fatal(err)
	}
	if d.restart(""); d.runs != "1" {
		t.Errorf("%s started, although 1 was chosen and nothing was installed", d.runs)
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
