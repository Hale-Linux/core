package action

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
)

// disk plays bootc 1.17 and ostree with everything that matters when versions come
// and go: which one stands first, and with which one bootc notes what the server has.
// That is the one it downloaded last, whether or not it can still be started.
type disk struct {
	f      *fake
	order  []string // versions, 1 to 9; the first one starts next
	runs   string
	staged string
	locked bool              // only downloaded
	server string            // what the server has
	last   string            // downloaded last
	notes  map[string]string // what came to the server after a version was downloaded
}

// newDisk is a computer with one version on it.
func newDisk(t *testing.T) *disk {
	t.Helper()
	d := &disk{f: newFake(t), order: []string{"1"}, runs: "1", server: "1", last: "1", notes: map[string]string{}}
	d.f.file("var/lib/hale/journal.jsonl", "")
	d.f.programs["bootc"], d.f.programs["rpm-ostree"] = d.bootc, d.drop
	d.write()
	return d
}

func (d *disk) image(v string) map[string]any {
	return map[string]any{"image": map[string]any{"image": "ghcr.io/hale-linux/hale:45", "transport": "registry"}, "version": "0.2." + v,
		"imageDigest": "sha256:" + strings.Repeat(v, 64), "timestamp": "2026-12-0" + v + "T10:00:00Z"}
}

func (d *disk) entry(v string) map[string]any {
	if v == "" {
		return nil
	}
	e := map[string]any{"image": d.image(v), "downloadOnly": v == d.staged && d.locked, "ostree": map[string]any{"checksum": strings.Repeat(v, 64), "deploySerial": 0}}
	if n := d.notes[v]; n != "" {
		e["cachedUpdate"] = d.image(n)
	}
	return e
}

func (d *disk) bootc(a []string) (string, error) {
	at := slices.Index(d.order, d.runs)
	other := "" // the first one that does not run
	if rest := slices.DeleteFunc(slices.Clone(d.order), func(v string) bool { return v == d.runs }); len(rest) > 0 {
		other = rest[0]
	}
	queued := other != "" && at > 0
	switch {
	case a[0] == "status":
		out, err := json.Marshal(map[string]any{"status": map[string]any{"booted": d.entry(d.runs), "staged": d.entry(d.staged), "rollback": d.entry(other), "rollbackQueued": queued}})
		return string(out), err
	case a[0] == "rollback" && other == "":
		return "", &ExitError{Code: 1, Text: "error: No rollback available"}
	case a[0] == "rollback":
		d.staged = ""
		if d.order = []string{other, d.runs}; queued {
			d.order = []string{d.runs, other}
		}
		return "", nil
	case slices.Contains(a, "--from-downloaded"):
		d.locked = false
		return "", nil
	}
	if d.server != d.last {
		d.notes[d.last] = d.server
	}
	if slices.Contains(a, "--download-only") {
		if d.last = d.server; d.server != d.runs {
			d.staged, d.locked = d.server, true
		}
	}
	d.write()
	return "", nil
}

// drop is rpm-ostree cleanup --pending: nothing stays that stands before the running
// version.
func (d *disk) drop([]string) (string, error) {
	d.staged, d.order = "", d.order[slices.Index(d.order, d.runs):]
	return "", nil
}

// restart starts what stands first, or another version from the boot menu.
func (d *disk) restart(menu string) {
	if d.staged != "" && !d.locked {
		d.order = []string{d.staged, d.runs}
	}
	d.staged, d.runs = "", d.order[0]
	if menu != "" {
		d.runs = menu
	}
}

// write leaves the files of ostree that belong to the version downloaded last.
func (d *disk) write() {
	entry := func(name, value string) string {
		name += "\x00"
		return name + strings.Repeat("\x00", -len(name)&7) + value + "\x00\x00s"
	}
	dict := func(names [2]string, v string) string {
		i := d.image(v)
		one := entry(names[0], i["imageDigest"].(string))
		config := fmt.Sprintf(`{"created":%q,"config":{"Labels":{"org.opencontainers.image.version":%q}}}`, i["timestamp"], i["version"])
		return one + strings.Repeat("\x00", -len(one)&7) + entry(names[1], config)
	}
	commit := strings.Repeat(d.last, 64)
	const repo = "sysroot/ostree/repo/"
	d.f.file(repo+"refs/heads/ostree/container/image/docker_3A__2F__2F_ghcr_2E_io/hale-linux/hale_3A_45", commit+"\n")
	object := repo + "objects/" + commit[:2] + "/" + commit[2:]
	d.f.file(object+".commit", dict([2]string{"ostree.manifest-digest", "ostree.container.image-config"}, d.last))
	if n := d.notes[d.last]; n != "" {
		d.f.file(object+".commitmeta", dict([2]string{"ostree-ext.cached.manifest-digest", "ostree-ext.cached.config"}, n))
	}
}

// ask makes a plan for somebody; undo is what takes something back.
func (d *disk) ask(uid uint32, action string, undo *api.Request) *Plan {
	d.f.t.Helper()
	req := api.Request{Tool: toolPackages, Action: action}
	if undo != nil {
		req = *undo
	}
	def, a, err := Resolve(req, undo != nil)
	if err != nil {
		d.f.t.Fatal(err)
	}
	p, err := planned(d.f.t, def, d.f.World, Call{UID: uid, Admin: true, Args: a})
	if err != nil {
		d.f.t.Fatalf("%s: %v", action, err)
	}
	if p.Nothing.Empty() {
		sentences(d.f.t, p)
	} else {
		sentence(d.f.t, p.Nothing)
	}
	return p
}

// done carries out what somebody asked for.
func (d *disk) done(uid uint32, action string, undo *api.Request) Result {
	d.f.t.Helper()
	p := d.ask(uid, action, undo)
	if !p.Nothing.Empty() {
		d.f.t.Fatalf("%s: nothing was done: %s", action, p.Nothing.TR)
	}
	res, err := do(d.f.t, p)
	if err != nil {
		d.f.t.Fatalf("%s: %v", action, err)
	}
	sentence(d.f.t, res.Detail)
	return res
}

func (d *disk) says(want string) {
	d.f.t.Helper()
	if got := fmt.Sprintf("%s runs of %s, staged %q", d.runs, strings.Join(d.order, " "), d.staged); got != want {
		d.f.t.Errorf("%s, want %s", got, want)
	}
}

// know returns what haled tells about the versions.
func (d *disk) know() (known struct {
	Running, Next, Previous, Available *struct{ Version string }
	GoesBack                           bool `json:"goes_back"`
	Returns                            bool
}) {
	d.f.t.Helper()
	if err := json.Unmarshal([]byte(d.done(1000, "bootc_check", nil).Output), &known); err != nil {
		d.f.t.Fatal(err)
	}
	return known
}
