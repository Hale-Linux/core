package action

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/atomicfile"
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

// serverWaits is how long the server has to answer. It ends before the actions do
// that ask, so that they can say what was missing.
var serverWaits = 90 * time.Second

// askServer looks for a new version. Only a description of it is downloaded.
func askServer(ctx context.Context, w *World) error {
	asking, cancel := context.WithTimeout(ctx, serverWaits)
	defer cancel()
	_, err := w.Programs.Run(asking, Program{Name: "bootc-check", Args: []string{"/usr/bin/bootc", "upgrade", "--check"}})
	if err != nil && ctx.Err() == nil && errors.Is(asking.Err(), context.DeadlineExceeded) {
		return &Problem{Text: text.New("Güncelleme sunucusundan yanıt gelmedi.", "No answer came from the update server."), Output: err.Error(), Remote: true}
	}
	if err != nil {
		return failure(err, "Yeni sürüm aranamadı.", "It was not possible to look for a new version.")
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
		plan.Nothing = text.New("Sürüm %s istenmemişti, kendiliğinden kurulmaz.", "Version %s was not wanted and is not installed on its own.").WithT(i.name(&want))
		return plan, nil
	}
	if c.UID == 0 && want.Older {
		// Whoever can put an old image in the place of the new one would bring back
		// the holes that were closed since. Nobody is here to ask.
		plan.Nothing = text.New("Sunucudaki sürüm %s şimdikinden yeni değil, kendiliğinden kurulmaz.", "Version %s on the server is not newer than the present one and is not installed on its own.").WithT(i.name(&want))
		return plan, nil
	}
	plan.Rows = []api.Row{
		{Label: labelChange, Text: text.New("Sürüm %s yerine %s gelir.", "Version %[2]s replaces %[1]s.").WithT(i.name(i.Running), i.name(&want)), Code: want.Name},
		row(labelHappens, "Arka planda indirilir, bilgisayarı yeniden başlatınca geçer. Dosyaların ve uygulamaların aynı kalır.",
			"It is downloaded in the background and starts with the next restart. Your files and apps stay as they are."),
	}
	if want.Older {
		plan.Tier = policy.Critical
		plan.Rows = append(plan.Rows, row(labelCare, "Bu daha eski bir sürüm. Sonradan kapatılan güvenlik açıkları geri gelebilir.", "This is an older version. Security holes that were closed since may be open again."))
	}
	plan.Do = func(ctx context.Context, tell Tell) (Result, error) {
		if err := download(ctx, w, tell, c.UID, i, &want); err != nil {
			return Result{}, err
		}
		now, err := readImages(ctx, w)
		if err != nil {
			return Result{}, err
		}
		if now.Next == nil || now.Next.Digest != want.Digest {
			return Result{}, problem("Güncelleme hazırlanamadı, şimdiki sürüm aynen duruyor.", "The update could not be prepared. The current version is untouched.", now.json())
		}
		dislike(w, "")
		return Result{Output: now.json(), Detail: text.New("Bilgisayarı yeniden başlatınca sürüm %s açılır.", "Version %s starts with the next restart.").WithT(now.name(now.Next)),
			Back: back(toolPackages, "bootc_undo_upgrade", map[string]string{"digest": now.Next.Digest})}, nil
	}
	return plan, nil
}

// download gets a version and lets it start with the next restart, but only if it
// is the one that was shown: the server decides what comes, and it can have
// changed its mind since. Until that is known, nothing would start it.
func download(ctx context.Context, w *World, tell Tell, uid uint32, i *images, want *image) error {
	const tr, en = "Sistem güncellenemedi, şimdiki sürüm aynen duruyor.", "The system was not updated. The current version is untouched."
	if _, err := w.Programs.Run(ctx, Program{Name: "bootc-upgrade", Limits: quietly(uid), Args: []string{"/usr/bin/bootc", "upgrade", "--quiet", "--download-only"},
		Progress: followImage(w.Now, tell, i.name(want)), ProgressOption: "--progress-fd"}); err != nil {
		return failure(err, tr, en)
	}
	got, err := readImages(ctx, w)
	if err != nil {
		return err
	}
	if got.Loaded == nil || got.Loaded.Digest != want.Digest {
		var err error
		if got.first == nil { // otherwise it stays: dropping it would change what starts next
			err = dropWaiting(ctx, w, got)
		}
		if got.Loaded == nil {
			return problem("Güncelleme hazırlanamadı, şimdiki sürüm aynen duruyor.", "The update could not be prepared. The current version is untouched.", got.json())
		}
		other := problem("Bu sırada sunucuya başka bir sürüm geldi, bu yüzden hiçbir şey kurulmadı.", "Another version has come to the server in the meantime, so nothing was installed.",
			errors.Join(errors.New(got.json()), err).Error())
		other.Again, other.Remote = true, true
		return other
	}
	if _, err := w.Programs.Run(ctx, Program{Name: "bootc-apply", Args: []string{"/usr/bin/bootc", "upgrade", "--from-downloaded"}}); err != nil {
		return failure(err, tr, en)
	}
	return nil
}

// dropWaiting forgets a version that was downloaded and has not started yet.
func dropWaiting(ctx context.Context, w *World, i *images) error {
	drop := []string{"/usr/bin/rpm-ostree", "cleanup", "--pending"}
	if i.first != nil {
		// That would delete every version before the running one, also the one that
		// is no update. This puts the running one first and drops only the update.
		drop = []string{"/usr/bin/bootc", "rollback"}
	}
	_, err := w.Programs.Run(ctx, Program{Name: "drop-update", Args: drop})
	return err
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

var dropsUpdate = row(labelCare, "Hazır bekleyen güncelleme iptal olur.", "The update that is waiting is dropped.")

func imageRollback(ctx context.Context, w *World, _ Call) (*Plan, error) {
	i, err := readImages(ctx, w)
	if err != nil {
		return nil, err
	}
	if i.fromMenu() {
		return stay(w, i), nil
	}
	if i.Previous == nil {
		return nil, noPrevious(i)
	}
	plan := &Plan{Titles: goBackTitles, Undo: undoYes}
	if i.GoesBack {
		plan.Nothing = text.New("Sürüm %s zaten seçili, bilgisayarı yeniden başlatınca geçer.", "Version %s is already chosen and starts with the next restart.").WithT(i.name(i.Previous))
		return plan, nil
	}
	happens := row(labelHappens, "Sistem programları eski sürümüne döner. Dosyaların, uygulamaların, parolan ve ayarların kalır. Bilgisayarı yeniden başlatınca geçer.",
		"The system’s programs go back to their older version. Your files, apps, password and settings stay. It starts with the next restart.")
	if i.Previous.after(i.Running) { // somebody went back before and wants the newer one again
		plan.Titles = useTitles.of(i.name(i.Previous))
		happens = row(labelHappens, "Dosyaların, uygulamaların, parolan ve ayarların kalır. Bilgisayarı yeniden başlatınca geçer.", "Your files, apps, password and settings stay. It starts with the next restart.")
	}
	plan.Rows = []api.Row{{Label: labelChange, Text: text.New("Sürüm %s yerine %s açılır.", "Version %[2]s starts instead of %[1]s.").WithT(i.name(i.Running), i.name(i.Previous))}, happens}
	if i.Next != nil {
		plan.Rows = append(plan.Rows, dropsUpdate)
	}
	plan.Do = func(ctx context.Context, _ Tell) (Result, error) {
		if err := takeAlong(ctx, w, i.Previous); err != nil {
			return Result{}, err
		}
		if i.first != nil { // it was chosen before the update: turning the order round alone would undo that
			if err := dropWaiting(ctx, w, i); err != nil {
				return Result{}, failure(err, "Bekleyen güncelleme iptal edilemedi.", "The waiting update could not be dropped.")
			}
		}
		return swapImages(ctx, w, true, i.drops(w), text.New("Bilgisayarı yeniden başlatınca sürüm %s açılır.", "Version %s starts with the next restart.").WithT(i.name(i.Previous)),
			back(toolPackages, "bootc_undo_rollback", map[string]string{"digest": i.Running.Digest}))
	}
	return plan, nil
}

func noPrevious(i *images) error {
	return problem("Dönülecek bir önceki sürüm yok.", "There is no previous version to go back to.", i.json())
}

// stay keeps the older version that runs after somebody started it from the boot
// menu. bootc would call that going back once more: it puts the running one first.
func stay(w *World, i *images) *Plan {
	plan := &Plan{Titles: useTitles.of(i.name(i.Running)), Undo: undoYes,
		Rows: []api.Row{{Label: labelChange, Text: text.New("Sürüm %s artık kendiliğinden açılmaz, bilgisayar %s ile devam eder.", "Version %s does not start by itself any more, the computer stays with %s.").WithT(i.name(i.first), i.name(i.Running))}}}
	if !i.Returns {
		plan.Rows = append(plan.Rows, dropsUpdate)
	}
	plan.Do = func(ctx context.Context, _ Tell) (Result, error) {
		return swapImages(ctx, w, false, i.drops(w), text.New("Bilgisayar sürüm %s ile devam ediyor.", "The computer stays with version %s.").WithT(i.name(i.Running)),
			back(toolPackages, "bootc_undo_rollback", map[string]string{"digest": i.first.Digest}))
	}
	return plan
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

// drops is what does not come back on its own when the order of the versions changes:
// an update that waits is dropped by that, and otherwise it is the same as before.
func (i *images) drops(w *World) string {
	if i.Next != nil && !i.Returns {
		return i.Next.Digest
	}
	return unwanted(w)
}

// swapImages exchanges the running and the other version and checks whether the other
// one stands first now.
func swapImages(ctx context.Context, w *World, other bool, drops string, detail text.T, undo *api.Request) (Result, error) {
	_, err := w.Programs.Run(ctx, Program{Name: "bootc-rollback", Args: []string{"/usr/bin/bootc", "rollback"}})
	var now *images
	if err == nil {
		now, err = readImages(ctx, w)
	}
	if err == nil && (now.first != nil) != other {
		err = errors.New("the order did not change: " + now.json())
	}
	if err != nil {
		return Result{}, failure(err, "Sürüm değiştirilemedi, şimdiki sürüm aynen duruyor.", "The version was not changed. The current one is untouched.")
	}
	dislike(w, drops)
	return Result{Output: now.json(), Detail: detail, Back: undo, Open: true}, nil
}

// imageUndoUpgrade drops an update that waits, or goes back when it already runs.
func imageUndoUpgrade(ctx context.Context, w *World, c Call) (*Plan, error) {
	i, err := readImages(ctx, w)
	if err != nil {
		return nil, err
	}
	switch want := c.Args["digest"]; {
	case i.Returns && i.Next.Digest == want:
		return stay(w, i), nil
	case i.Next != nil && i.Next.Digest == want:
		return &Plan{Undo: undoNo,
			Titles: Titles{text.New("Bekleyen güncelleme iptal edilecek", "The waiting update will be dropped"), text.New("Bekleyen güncelleme iptal ediliyor", "Dropping the waiting update"),
				text.New("Bekleyen güncelleme iptal edildi", "The waiting update was dropped"), text.New("Bekleyen güncelleme iptal edilemedi", "The waiting update could not be dropped"),
				text.New("Bekleyen güncelleme iptal edilmedi", "The waiting update was not dropped")},
			Rows: []api.Row{{Label: labelChange, Text: text.New("Sürüm %s açılmaz, bilgisayar %s ile devam eder.", "Version %s will not start, the computer stays with %s.").WithT(i.name(i.Next), i.name(i.Running))}},
			Do: func(ctx context.Context, _ Tell) (Result, error) {
				err := dropWaiting(ctx, w, i)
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
				return Result{Output: now.json(), Detail: text.New("Bilgisayar sürüm %s ile devam ediyor.", "The computer stays with version %s.").WithT(now.name(now.Running))}, nil
			}}, nil
	case i.Running.Digest == want && i.fromMenu():
		return nil, noPrevious(i)
	case i.Running.Digest == want:
		return imageRollback(ctx, w, c)
	}
	return nil, problem("Bu sürüm artık kullanılmıyor, geri alınacak bir şey yok.", "This version is no longer in use, there is nothing to undo.", i.json())
}

var useTitles = Titles{text.New("Sürüm %s kullanılacak", "Version %s will be used"), text.New("Sürüm %s hazırlanıyor", "Preparing version %s"),
	text.New("Sürüm %s seçildi", "Version %s was chosen"), text.New("Sürüm %s seçilemedi", "Version %s could not be chosen"), text.New("Sürüm %s seçilmedi", "Version %s was not chosen")}

func imageUndoRollback(ctx context.Context, w *World, c Call) (*Plan, error) {
	i, err := readImages(ctx, w)
	if err != nil {
		return nil, err
	}
	want := c.Args["digest"]
	stays, target := i.Running.Digest == want, i.Previous
	switch {
	case stays && i.first == nil, i.first != nil && i.first.Digest == want:
		return &Plan{Titles: goBackTitles, Undo: undoNo, Nothing: text.New("Zaten öyle.", "It is already so.")}, nil
	case stays:
		target = i.Running
	case target == nil || target.Digest != want:
		return nil, problem("Bu sürüm artık bilgisayarda yok.", "This version is no longer on the computer.", i.json())
	}
	plan := &Plan{Undo: undoNo, Titles: useTitles.of(i.name(target)),
		Rows: []api.Row{row(labelHappens, "Bilgisayarı yeniden başlatınca geçer.", "It starts with the next restart.")}}
	if i.Next != nil && !i.Returns {
		plan.Rows = append(plan.Rows, dropsUpdate)
	}
	plan.Do = func(ctx context.Context, _ Tell) (Result, error) {
		if !stays {
			if err := takeAlong(ctx, w, target); err != nil {
				return Result{}, err
			}
		}
		return swapImages(ctx, w, !stays, "", text.New("Bilgisayarı yeniden başlatınca sürüm %s açılır.", "Version %s starts with the next restart.").WithT(i.name(target)), nil)
	}
	return plan, nil
}
