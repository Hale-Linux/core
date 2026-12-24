package action

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/atomicfile"
	"github.com/Hale-Linux/core/internal/carry"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

var digestArg = Arg{Name: "digest", Required: true, Check: digest}

// The system itself is one image that is replaced as a whole.
var system = []*Def{
	{Tool: toolPackages, Name: "bootc_status", Tier: policy.Read, Plan: imageStatus},
	{Tool: toolPackages, Name: "bootc_check", Tier: policy.Read, Limit: 2 * time.Minute, Plan: imageCheck},
	{Tool: toolPackages, Name: "bootc_upgrade", Tier: policy.System, Lane: "image", Limit: 2 * time.Hour, Plan: imageUpgrade,
		Before: Titles{Doing: text.New("Yeni sürüm aranıyor", "Looking for a new version"), Done: text.New("Yeni sürüm arandı", "Looked for a new version"),
			Failed: text.New("Yeni sürüm aranamadı", "Could not look for a new version"), Refused: upgradeTitles.Refused}},
	{Tool: toolPackages, Name: "bootc_rollback", Tier: policy.System, Lane: "image", Limit: 5 * time.Minute, Plan: imageRollback},
	{Tool: toolPackages, Name: "bootc_undo_upgrade", Tier: policy.System, Internal: true, Lane: "image", Limit: 5 * time.Minute, Args: []Arg{digestArg}, Plan: imageUndoUpgrade},
	{Tool: toolPackages, Name: "bootc_undo_rollback", Tier: policy.System, Internal: true, Lane: "image", Limit: 5 * time.Minute, Args: []Arg{digestArg}, Plan: imageUndoRollback},
}

// image is one version of the system on this computer.
type image struct {
	Name    string `json:"image"`
	Version string `json:"version,omitempty"`
	Time    string `json:"time,omitempty"`
	Digest  string `json:"digest"`
	folder  string // how ostree calls its folder, where it is on the disk
}

// label is what a person sees of a version.
func (i *image) label() string {
	if i.Version != "" {
		return text.Clean(i.Version, 40)
	}
	if t, err := time.Parse(time.RFC3339, i.Time); err == nil {
		return t.Format("2006-01-02")
	}
	return strings.TrimPrefix(i.Digest, "sha256:")[:min(12, len(strings.TrimPrefix(i.Digest, "sha256:")))]
}

// images is what bootc knows about this computer.
type images struct {
	Running  *image `json:"running"`
	Next     *image `json:"next,omitempty"`      // starts after a restart
	Previous *image `json:"previous,omitempty"`  // can be gone back to
	Newer    *image `json:"available,omitempty"` // known, but not downloaded
	GoesBack bool   `json:"goes_back"`           // the previous one starts after a restart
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
	if s.Booted.image() == nil {
		return nil, problem("Bu bilgisayar Hale’nin güncelleme düzeniyle kurulmamış.", "This computer was not installed with Hale’s update system.", "bootc status has no booted image")
	}
	i := &images{Running: s.Booted.image(), Next: s.Staged.image(), Previous: s.Rollback.image(), GoesBack: s.RollbackQueued, Newer: s.Booted.CachedUpdate.image()}
	if i.Newer != nil && (i.Newer.Digest == i.Running.Digest || (i.Next != nil && i.Newer.Digest == i.Next.Digest)) {
		i.Newer = nil
	}
	return i, nil
}

// news is what there is to say about new versions.
func (i *images) news() text.T {
	switch {
	case i.Newer != nil:
		return text.New("Yeni bir sürüm var: %s.", "There is a new version: %s.").With(i.Newer.label())
	case i.Next != nil:
		return text.New("Sürüm %s hazır, bilgisayarı yeniden başlatınca geçer.", "Version %s is ready and starts with the next restart.").With(i.Next.label())
	}
	return text.New("Sistem güncel, sürüm %s.", "The system is up to date, version %s.").With(i.Running.label())
}

func (i *images) json() string {
	raw, err := json.Marshal(i)
	if err != nil {
		return ""
	}
	return string(raw)
}

func imageStatus(ctx context.Context, w *World, _ Call) (*Plan, error) {
	return &Plan{Titles: looking("Sistem sürümüne bakılacak", "Look at the system version"), Undo: undoNil,
		Do: func(ctx context.Context, _ Tell) (Result, error) {
			i, err := readImages(ctx, w)
			if err != nil {
				return Result{}, err
			}
			return Result{Output: i.json()}, nil
		}}, nil
}

// askServer looks for a new version. Only a description of it is downloaded.
func askServer(ctx context.Context, w *World) error {
	if _, err := w.Programs.Run(ctx, Program{Name: "bootc-check", Args: []string{"/usr/bin/bootc", "upgrade", "--check"}}); err != nil {
		return failure(err, "Güncelleme sunucusuna ulaşılamadı.", "The update server cannot be reached.")
	}
	return nil
}

func imageCheck(_ context.Context, w *World, _ Call) (*Plan, error) {
	return &Plan{Titles: looking("Yeni sürüm aranacak", "Look for a new version"), Undo: undoNil,
		Do: func(ctx context.Context, _ Tell) (Result, error) {
			if err := askServer(ctx, w); err != nil {
				return Result{}, err
			}
			i, err := readImages(ctx, w)
			if err != nil {
				return Result{}, err
			}
			return Result{Output: i.json(), Detail: i.news()}, nil
		}}, nil
}

var upgradeTitles = Titles{text.New("Sistem güncellenecek", "The system will be updated"), text.New("Sistem güncellemesi indiriliyor", "Downloading the system update"),
	text.New("Sistem güncellemesi hazır", "The system update is ready"), text.New("Sistem güncellenemedi", "The system could not be updated"), text.New("Sistem güncellenmedi", "The system was not updated")}

func imageUpgrade(ctx context.Context, w *World, c Call) (*Plan, error) {
	if !c.Again {
		if err := askServer(ctx, w); err != nil {
			return nil, err
		}
	}
	i, err := readImages(ctx, w)
	if err != nil {
		return nil, err
	}
	plan := &Plan{Titles: upgradeTitles, Undo: api.PendingUndo{Possible: true, Text: text.New("Evet, şimdiki sürüm bilgisayarda kalır.", "Yes, the current version stays on the computer.")}}
	if i.Newer == nil {
		plan.Nothing = i.news()
		return plan, nil
	}
	want := *i.Newer
	if c.UID == 0 && (i.GoesBack || i.Previous != nil && i.Previous.Digest == want.Digest || unwanted(w) == want.Digest) {
		// Somebody went back from this very version. Only a person brings it again.
		plan.Nothing = text.New("Sürüm %s istenmemişti, kendiliğinden kurulmaz.", "Version %s was not wanted and is not installed on its own.").With(want.label())
		return plan, nil
	}
	plan.Rows = []api.Row{
		{Label: labelChange, Text: text.New("Sürüm %s yerine %s gelir.", "Version %[2]s replaces %[1]s.").With(i.Running.label(), want.label()), Code: want.Name},
		row(labelHappens, "Arka planda indirilir, bilgisayarı yeniden başlatınca geçer. Dosyaların ve uygulamaların aynı kalır.",
			"It is downloaded in the background and starts with the next restart. Your files and apps stay as they are."),
	}
	plan.Do = func(ctx context.Context, tell Tell) (Result, error) {
		if _, err := w.Programs.Run(ctx, Program{Name: "bootc-upgrade", Limits: quietly(c.UID), Args: []string{"/usr/bin/bootc", "upgrade", "--quiet"},
			Progress: followImage(w.Now, tell, want.label()), ProgressOption: "--progress-fd"}); err != nil {
			return Result{}, failure(err, "Sistem güncellenemedi, şimdiki sürüm aynen duruyor.", "The system was not updated. The current version is untouched.")
		}
		now, err := readImages(ctx, w)
		if err != nil {
			return Result{}, err
		}
		dislike(w, "")
		if now.Next == nil {
			return Result{}, problem("Güncelleme hazırlanamadı, şimdiki sürüm aynen duruyor.", "The update could not be prepared. The current version is untouched.", now.json())
		}
		return Result{Output: now.json(), Detail: text.New("Bilgisayarı yeniden başlatınca sürüm %s geçer.", "Version %s starts with the next restart.").With(now.Next.label()),
			Back: back(toolPackages, "bootc_undo_upgrade", map[string]string{"digest": now.Next.Digest})}, nil
	}
	return plan, nil
}

// quietly keeps work that nobody asked for out of the way of everything else.
func quietly(uid uint32) []string {
	if uid != 0 {
		return nil
	}
	return []string{"CPUWeight=idle", "IOSchedulingClass=idle", "Nice=15"}
}

// unwantedFile holds the version somebody did not want.
const unwantedFile = "var/lib/hale/unwanted-version"

func unwanted(w *World) string {
	raw, err := os.ReadFile(filepath.Join(w.Root, unwantedFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// dislike remembers a version that shall not come back on its own. Failing to do so
// is not worth a word: it would only be offered again.
func dislike(w *World, digest string) {
	name := filepath.Join(w.Root, unwantedFile)
	if digest == "" {
		_ = os.Remove(name)
		return
	}
	_ = atomicfile.Write(name, []byte(digest+"\n"), 0o644)
}

var goBackTitles = Titles{text.New("Önceki sürüme dönülecek", "The computer will go back a version"), text.New("Önceki sürüm hazırlanıyor", "Preparing the previous version"),
	text.New("Önceki sürüm seçildi", "The previous version was chosen"), text.New("Önceki sürüme dönülemedi", "The computer could not go back a version"), text.New("Önceki sürüme dönülmedi", "The computer did not go back a version")}

func imageRollback(ctx context.Context, w *World, _ Call) (*Plan, error) {
	i, err := readImages(ctx, w)
	if err != nil {
		return nil, err
	}
	if i.Previous == nil {
		return nil, problem("Dönülecek bir önceki sürüm yok.", "There is no previous version to go back to.", i.json())
	}
	plan := &Plan{Titles: goBackTitles, Undo: undoYes}
	if i.GoesBack {
		plan.Nothing = text.New("Sürüm %s zaten seçili, bilgisayarı yeniden başlatınca geçer.", "Version %s is already chosen and starts with the next restart.").With(i.Previous.label())
		return plan, nil
	}
	plan.Rows = []api.Row{{Label: labelChange, Text: text.New("Sürüm %s yerine %s açılır.", "Version %[2]s starts instead of %[1]s.").With(i.Running.label(), i.Previous.label())},
		row(labelHappens, "Sistem programları eski sürümüne döner. Dosyaların, uygulamaların, parolan ve ayarların kalır. Bilgisayarı yeniden başlatınca geçer.",
			"The system’s programs go back to their older version. Your files, apps, password and settings stay. It starts with the next restart.")}
	if i.Next != nil {
		plan.Rows = append(plan.Rows, row(labelCare, "Hazır bekleyen güncelleme iptal olur.", "The update that is waiting is dropped."))
	}
	plan.Do = func(ctx context.Context, _ Tell) (Result, error) {
		if err := takeAlong(ctx, w, i.Previous); err != nil {
			return Result{}, err
		}
		return swapImages(ctx, w, true, text.New("Bilgisayarı yeniden başlatınca sürüm %s geçer.", "Version %s starts with the next restart.").With(i.Previous.label()),
			back(toolPackages, "bootc_undo_rollback", map[string]string{"digest": i.Running.Digest}))
	}
	return plan, nil
}

// takeAlong brings people, passwords and settings into the version that is about to
// be chosen. Its /etc is as it was when it ran last: without this an old password
// would count again, and people who were removed would be back.
func takeAlong(ctx context.Context, w *World, to *image) error {
	err := errors.New("bootc does not say where this version is")
	if to.folder != "" {
		_, err = w.Programs.Run(ctx, Program{Name: "carry", Args: []string{"/usr/libexec/hale/haled", "carry", to.folder}})
	}
	if err != nil {
		return failure(err, "Parolan ve ayarların o sürüme taşınamadı. Bu yüzden hiçbir şey değiştirilmedi.", "Your password and settings could not be taken to that version, so nothing was changed.")
	}
	return nil
}

// swapImages exchanges the current and the previous version and checks the result.
func swapImages(ctx context.Context, w *World, goesBack bool, detail text.T, undo *api.Request) (Result, error) {
	_, err := w.Programs.Run(ctx, Program{Name: "bootc-rollback", Args: []string{"/usr/bin/bootc", "rollback"}})
	var now *images
	if err == nil {
		now, err = readImages(ctx, w)
	}
	if err == nil && now.GoesBack != goesBack {
		err = errors.New("the order did not change: " + now.json())
	}
	if err != nil {
		return Result{}, failure(err, "Sürüm değiştirilemedi, şimdiki sürüm aynen duruyor.", "The version was not changed. The current one is untouched.")
	}
	return Result{Output: now.json(), Detail: detail, Back: undo}, nil
}

// imageUndoUpgrade drops an update that waits, or goes back when it already runs.
func imageUndoUpgrade(ctx context.Context, w *World, c Call) (*Plan, error) {
	i, err := readImages(ctx, w)
	if err != nil {
		return nil, err
	}
	switch want := c.Args["digest"]; {
	case i.Next != nil && i.Next.Digest == want:
		return &Plan{Undo: undoNo,
			Titles: Titles{text.New("Bekleyen güncelleme iptal edilecek", "The waiting update will be dropped"), text.New("Bekleyen güncelleme iptal ediliyor", "Dropping the waiting update"),
				text.New("Bekleyen güncelleme iptal edildi", "The waiting update was dropped"), text.New("Bekleyen güncelleme iptal edilemedi", "The waiting update could not be dropped"),
				text.New("Bekleyen güncelleme iptal edilmedi", "The waiting update was not dropped")},
			Rows: []api.Row{{Label: labelChange, Text: text.New("Sürüm %s açılmaz, bilgisayar %s ile devam eder.", "Version %s will not start, the computer stays with %s.").With(i.Next.label(), i.Running.label())}},
			Do: func(ctx context.Context, _ Tell) (Result, error) {
				_, err := w.Programs.Run(ctx, Program{Name: "drop-update", Args: []string{"/usr/bin/rpm-ostree", "cleanup", "--pending"}})
				var now *images
				if err == nil {
					now, err = readImages(ctx, w)
				}
				if err == nil && now.Next != nil {
					err = errors.New("the update is still there: " + now.json())
				}
				if err != nil {
					return Result{}, failure(err, "Bekleyen güncelleme iptal edilemedi.", "The waiting update could not be dropped.")
				}
				dislike(w, want)
				return Result{Output: now.json(), Detail: text.New("Bilgisayar sürüm %s ile devam ediyor.", "The computer stays with version %s.").With(now.Running.label())}, nil
			}}, nil
	case i.Running.Digest == want:
		return imageRollback(ctx, w, c)
	}
	return nil, problem("Bu sürüm artık kullanılmıyor, geri alınacak bir şey yok.", "This version is no longer in use, there is nothing to undo.", i.json())
}

func imageUndoRollback(ctx context.Context, w *World, c Call) (*Plan, error) {
	i, err := readImages(ctx, w)
	if err != nil {
		return nil, err
	}
	want := c.Args["digest"]
	stays := i.Running.Digest == want && i.GoesBack
	if !stays && (i.Previous == nil || i.Previous.Digest != want) {
		return nil, problem("Bu sürüm artık bilgisayarda yok.", "This version is no longer on the computer.", i.json())
	}
	if i.Running.Digest == want && !i.GoesBack || !stays && i.GoesBack {
		return &Plan{Titles: goBackTitles, Undo: undoNo, Nothing: text.New("Zaten öyle.", "It is already so.")}, nil
	}
	target := i.Running
	if !stays {
		target = i.Previous
	}
	return &Plan{Undo: undoNo,
		Titles: Titles{text.New("Sürüm %s kullanılacak", "Version %s will be used"), text.New("Sürüm %s hazırlanıyor", "Preparing version %s"),
			text.New("Sürüm %s seçildi", "Version %s was chosen"), text.New("Sürüm %s seçilemedi", "Version %s could not be chosen"), text.New("Sürüm %s seçilmedi", "Version %s was not chosen")}.of(text.Same(target.label())),
		Rows: []api.Row{row(labelHappens, "Bilgisayarı yeniden başlatınca geçer.", "It starts with the next restart.")},
		Do: func(ctx context.Context, _ Tell) (Result, error) {
			if !stays {
				if err := takeAlong(ctx, w, target); err != nil {
					return Result{}, err
				}
			}
			return swapImages(ctx, w, !stays, text.New("Bilgisayarı yeniden başlatınca sürüm %s açılır.", "Version %s starts with the next restart.").With(target.label()), nil)
		}}, nil
}
