package action

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/carry"
	"github.com/Hale-Linux/core/internal/text"
)

// image is one version of the system on this computer.
type image struct {
	Name    string `json:"image"`
	Version string `json:"version,omitempty"`
	Time    string `json:"time,omitempty"`
	Digest  string `json:"digest"`
	// Older is set for a version on the server that was not made after the one that
	// runs and the one that waits, also when nobody can tell.
	Older  bool   `json:"older,omitempty"`
	folder string // how ostree calls its folder, where it is on the disk
}

// label is what a person sees of a version.
func (i *image) label() string {
	if i.Version != "" {
		return text.Clean(i.Version, 40)
	}
	if t, err := time.Parse(time.RFC3339, i.Time); err == nil {
		return t.Format("2006-01-02")
	}
	return i.short()
}

func (i *image) short() string {
	digest := strings.TrimPrefix(i.Digest, "sha256:")
	return digest[:min(12, len(digest))]
}

// after reports whether a version was made after another one. What nobody knows
// was not.
func (i *image) after(o *image) bool {
	mine, err1 := time.Parse(time.RFC3339, i.Time)
	theirs, err2 := time.Parse(time.RFC3339, o.Time)
	return err1 == nil && err2 == nil && mine.After(theirs)
}

// images is what bootc knows about this computer.
type images struct {
	Running  *image `json:"running"`
	Next     *image `json:"next,omitempty"`       // starts after a restart
	Previous *image `json:"previous,omitempty"`   // can be gone back to
	Newer    *image `json:"available,omitempty"`  // known, but not downloaded
	Loaded   *image `json:"downloaded,omitempty"` // downloaded, but nothing starts it yet
	GoesBack bool   `json:"goes_back"`            // the previous one starts after a restart
	// Returns is set when Next is no update: an older version was started from the
	// boot menu, and the newer one comes back with the next restart.
	Returns bool   `json:"returns,omitempty"`
	first   *image // stands before the running one on the disk, whoever put it there
	zone    *time.Location
}

// fromMenu reports whether an older version runs although the newer one still stands
// first. Nobody chose that for good: it was started from the boot menu.
func (i *images) fromMenu() bool { return i.first != nil && i.first.after(i.Running) }

// name is label for one of these versions. Those that carry the same name are told
// apart by the time when they were made.
func (i *images) name(x *image) text.T {
	var twins []*image
	for _, o := range []*image{i.Running, i.Next, i.Previous, i.Newer, i.Loaded} {
		if o != nil && o.Digest != x.Digest && o.label() == x.label() {
			twins = append(twins, o)
		}
	}
	if len(twins) == 0 {
		return text.Same(x.label())
	}
	made := func(o *image) text.T {
		t, err := time.Parse(time.RFC3339, o.Time)
		if err != nil {
			return text.Same(o.short())
		}
		return day(t.In(i.zone))
	}
	when := made(x)
	for _, o := range twins {
		if made(o) == when {
			when = text.Same(x.short())
		}
	}
	return text.New("%s (%s)", "%s (%s)").WithT(text.Same(x.label()), when)
}

type bootcImage struct {
	Image struct {
		Image string `json:"image"`
	} `json:"image"`
	Version     string `json:"version"`
	Timestamp   string `json:"timestamp"`
	ImageDigest string `json:"imageDigest"`
}

func (b *bootcImage) image() *image {
	if b == nil {
		return nil
	}
	return &image{Name: b.Image.Image, Version: b.Version, Time: b.Timestamp, Digest: b.ImageDigest}
}

type bootcEntry struct {
	Image        *bootcImage `json:"image"`
	CachedUpdate *bootcImage `json:"cachedUpdate"`
	Incompatible bool        `json:"incompatible"` // rpm-ostree has changed it: then bootc names no image
	DownloadOnly bool        `json:"downloadOnly"`
	Ostree       *struct {
		Checksum string `json:"checksum"`
		Serial   int    `json:"deploySerial"`
	} `json:"ostree"`
}

func (e *bootcEntry) image() *image {
	if e == nil {
		return nil
	}
	i := e.Image.image()
	if i != nil && e.Ostree != nil && e.Ostree.Checksum != "" {
		i.folder = carry.Name(e.Ostree.Checksum, e.Ostree.Serial)
	}
	return i
}

func (e *bootcEntry) commit() string {
	if e == nil || e.Ostree == nil {
		return ""
	}
	return e.Ostree.Checksum
}

func readImages(ctx context.Context, w *World) (*images, error) {
	out, err := w.Programs.Run(ctx, Program{Name: "bootc-status", Args: []string{"/usr/bin/bootc", "status", "--format=json", "--format-version=1"}})
	if err != nil {
		return nil, problem("Sistem sürümü okunamadı.", "The system version cannot be read.", err.Error())
	}
	var host struct {
		Status struct {
			Staged         *bootcEntry `json:"staged"`
			Booted         *bootcEntry `json:"booted"`
			Rollback       *bootcEntry `json:"rollback"`
			RollbackQueued bool        `json:"rollbackQueued"`
		} `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &host); err != nil {
		return nil, problem("Sistem sürümü okunamadı.", "The system version cannot be read.", err.Error())
	}
	s := host.Status
	if s.Booted != nil && s.Booted.Incompatible {
		return nil, &Problem{Text: layered, Output: "bootc status says that the booted image is incompatible"}
	}
	if s.Booted.image() == nil {
		return nil, problem("Bu bilgisayar Hale’nin güncelleme düzeniyle kurulmamış.", "This computer was not installed with Hale’s update system.", "bootc status has no booted image")
	}
	i := &images{Running: s.Booted.image(), Next: s.Staged.image(), Previous: s.Rollback.image(), Newer: offered(w, s.Booted, s.Staged, s.Rollback), zone: w.Now().Location()}
	if s.Staged != nil && s.Staged.DownloadOnly {
		i.Next, i.Loaded = nil, i.Next
	}
	if s.RollbackQueued && i.Previous != nil {
		i.first = i.Previous
		// An update that somebody asked for after that starts instead of it.
		i.GoesBack = !i.fromMenu() && i.Next == nil
	}
	if i.fromMenu() {
		i.Previous = nil
		if i.Next == nil {
			i.Next, i.Returns = i.first, true
		}
	}
	if i.Newer != nil && (i.Newer.Digest == i.Running.Digest || (i.Next != nil && i.Newer.Digest == i.Next.Digest)) {
		i.Newer = nil
	}
	if i.Newer != nil {
		i.Newer.Older = !i.Newer.after(i.Running) || i.Next != nil && !i.Newer.after(i.Next)
	}
	return i, nil
}

// news is what there is to say about new versions.
func (i *images) news() text.T {
	switch {
	case i.Newer != nil && !i.Newer.Older:
		return text.New("Yeni bir sürüm var: %s.", "There is a new version: %s.").WithT(i.name(i.Newer))
	case i.Returns:
		return text.New("Önceki sürüm çalışıyor. Bilgisayarı yeniden başlatınca sürüm %s yine açılır.", "The previous version is running. Version %s starts again with the next restart.").WithT(i.name(i.Next))
	case i.Next != nil:
		return text.New("Sürüm %s hazır, bilgisayarı yeniden başlatınca geçer.", "Version %s is ready and starts with the next restart.").WithT(i.name(i.Next))
	case i.Newer != nil:
		return text.New("Sunucuda yalnızca daha eski bir sürüm var: %s.", "The server only has an older version: %s.").WithT(i.name(i.Newer))
	}
	return text.New("Sistem güncel, sürüm %s.", "The system is up to date, version %s.").WithT(i.name(i.Running))
}

func (i *images) json() string {
	raw, err := json.Marshal(i)
	if err != nil {
		return ""
	}
	return string(raw)
}
